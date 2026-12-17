package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 输入框草稿的跨设备同步：每线程一份主草稿（正文 + 前端 JSON 编码的占位表与附件 state），rev 只增不减。
// 保存须带上基于的 rev：一致才写入；不一致但内容与主草稿相同时视同已保存；其余（过期的、迟到的保存）不覆盖
// 主草稿，按设备存成冲突副本，由主人在输入框上方决定放在哪里。服务端不解析 state，也从不自动合并两份内容。
//
// 消息随帧带上 `orynDraft {rev, device, edited}` 时，受理前在同一事务里认领这一版：未改动（edited = false）的
// 同一版本已发出过 → 拒绝（并发发送去重）；主草稿仍是这一版 → 清空（rev + 1）并记下 sent_rev / sent_device /
// cleared_rev；主草稿已被别的设备改过 → 不清空（别人的新输入留着）。命令没能受理（同步出错或 failCmd）时，
// 只有 rev 仍是本次清空后的值才还原，期间又有新输入的不动。

const (
	// CodeDraftAlreadySent 表示这一版输入框草稿已随另一条消息发出（409）。
	CodeDraftAlreadySent = "draft_already_sent"
	// CodeInvalidComposerDraft 表示输入框草稿的保存请求不合格（400）。
	CodeInvalidComposerDraft = "invalid_composer_draft"
	// CodeComposerConflictNotFound 表示冲突副本不存在（404）。
	CodeComposerConflictNotFound = "composer_conflict_not_found"

	// maxComposerText 是输入框草稿正文的字节数上限（256 KiB）。
	maxComposerText = 256 << 10
	// maxComposerState 是 state（占位表与附件的 JSON）的字节数上限（1 MiB；折叠的长粘贴原文在占位表里）。
	maxComposerState = 1 << 20
	// maxComposerConflicts 是每个线程保留的冲突副本数（每设备一份，超出时删最旧的）。
	maxComposerConflicts = 5

	// orynDraftKey 是消息帧上的草稿认领字段（取出后删除，不交给 agent）。
	orynDraftKey = "orynDraft"
)

// composerDeviceRE 校验前端生成的设备 id。
var composerDeviceRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// 推送原因（ComposerDraftSink.ComposerDraft 的 cause）。
const (
	ComposerDraftSaved     = "saved"
	ComposerDraftConflict  = "conflict"
	ComposerDraftSent      = "sent"
	ComposerDraftRestored  = "restored"
	ComposerDraftDismissed = "dismissed"
)

// ComposerDraftSink 是 Sink 的可选扩展：输入框草稿或冲突副本变了，推给该线程的订阅者（客户端据此重取）。
type ComposerDraftSink interface {
	ComposerDraft(threadID string, rev int64, device, cause string)
}

// ComposerDraft 是线程的输入框草稿与冲突副本。没有保存过时 Rev 为 0、正文与 State 为空。
type ComposerDraft struct {
	Rev       int64
	Text      string
	State     string
	Device    string
	UpdatedAt int64
	Conflicts []ComposerConflict
}

// ComposerConflict 是一份被拒的过期保存（每设备最新一份）。
type ComposerConflict struct {
	ID        string
	Device    string
	Text      string
	State     string
	BaseRev   int64
	CreatedAt int64
}

// ComposerDraftInput 是一次保存：基于的 rev 与这台设备眼下的全部内容。
type ComposerDraftInput struct {
	BaseRev int64
	Text    string
	State   string
	Device  string
}

// composerClaim 是消息帧上的 `orynDraft`：发出的是哪一版草稿、哪台设备、发出前有没有未保存的改动。
type composerClaim struct {
	Rev    int64  `json:"rev"`
	Device string `json:"device"`
	Edited bool   `json:"edited"`
}

// composerMark 记录一次认领，命令没能受理时据此还原。
type composerMark struct {
	claim   composerClaim
	prev    db.ThreadComposerDraft
	cleared bool
	// newRev 是清空后的 rev（cleared 时有效）。
	newRev int64
}

func (s *Service) composerSink(threadID string, rev int64, device, cause string) {
	if cs, ok := s.out().(ComposerDraftSink); ok {
		cs.ComposerDraft(threadID, rev, device, cause)
	}
}

// getComposerRow 读主草稿；没有时返回 rev 0 的空行。
func getComposerRow(ctx context.Context, q *db.Queries, threadID string) (db.ThreadComposerDraft, error) {
	r, err := q.GetThreadComposerDraft(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.ThreadComposerDraft{ThreadID: threadID}, nil
	}
	return r, err
}

func composerDraftFrom(r db.ThreadComposerDraft, cs []db.ThreadComposerConflict) ComposerDraft {
	d := ComposerDraft{Rev: r.Rev, Text: r.Text, State: r.State, Device: r.Device, UpdatedAt: r.UpdatedAt, Conflicts: make([]ComposerConflict, len(cs))}
	for i, c := range cs {
		d.Conflicts[i] = ComposerConflict{ID: c.ID, Device: c.Device, Text: c.Text, State: c.State, BaseRev: c.BaseRev, CreatedAt: c.CreatedAt}
	}
	return d
}

// GetComposerDraft 返回线程的输入框草稿与冲突副本（冲突副本按时间升序）。
func (s *Service) GetComposerDraft(ctx context.Context, threadID string) (ComposerDraft, error) {
	if _, err := s.get(ctx, threadID); err != nil {
		return ComposerDraft{}, err
	}
	var out ComposerDraft
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		r, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		cs, err := q.ListThreadComposerConflicts(ctx, threadID)
		if err != nil {
			return err
		}
		out = composerDraftFrom(r, cs)
		return nil
	})
	return out, err
}

func validComposerContent(text, state string) error {
	switch {
	case len(text) > maxComposerText:
		return errf(CodeInvalidComposerDraft, fmt.Sprintf("text is larger than %d bytes", maxComposerText))
	case len(state) > maxComposerState:
		return errf(CodeInvalidComposerDraft, fmt.Sprintf("state is larger than %d bytes", maxComposerState))
	case state != "" && !json.Valid([]byte(state)):
		return errf(CodeInvalidComposerDraft, "state must be empty or JSON")
	}
	return nil
}

// PutComposerDraft 保存输入框草稿。saved 为真：主草稿已是这份内容（写入了，或本来就相同）；为假：基于的 rev 已过期且
// 内容不同，这份内容存成了该设备的冲突副本，主草稿不变。两种情况都返回保存后的草稿与冲突副本。
//
// 发出设备的接续：最近一次发送清空了主草稿、之后没有别的改动（rev 仍是 cleared_rev）时，同一设备基于 sent_rev 的
// 保存照常写入（发送失败放回的草稿、刚发完接着打的字，在它收到清空推送之前就能保存）。
func (s *Service) PutComposerDraft(ctx context.Context, threadID string, in ComposerDraftInput) (saved bool, out ComposerDraft, err error) {
	if _, err := s.get(ctx, threadID); err != nil {
		return false, ComposerDraft{}, err
	}
	if !composerDeviceRE.MatchString(in.Device) {
		return false, ComposerDraft{}, errf(CodeInvalidComposerDraft, "device must be 1-64 characters of [A-Za-z0-9_-]")
	}
	if in.BaseRev < 0 {
		return false, ComposerDraft{}, errf(CodeInvalidComposerDraft, "baseRev must not be negative")
	}
	if err := validComposerContent(in.Text, in.State); err != nil {
		return false, ComposerDraft{}, err
	}
	cause := ""
	var rev int64
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		same := in.Text == cur.Text && in.State == cur.State
		continues := cur.ClearedRev != 0 && cur.Rev == cur.ClearedRev && in.BaseRev == cur.SentRev && in.Device == cur.SentDevice
		switch {
		case same:
			saved = true
		case in.BaseRev == cur.Rev || continues:
			saved, cause = true, ComposerDraftSaved
			cur.Rev++
			cur.Text, cur.State, cur.Device = in.Text, in.State, in.Device
			cur.UpdatedAt = s.now()
			if err := q.UpsertThreadComposerDraft(ctx, db.UpsertThreadComposerDraftParams(cur)); err != nil {
				return err
			}
			// 与新主草稿相同的冲突副本随之解决
			if err := q.DeleteThreadComposerConflictsMatching(ctx, db.DeleteThreadComposerConflictsMatchingParams{ThreadID: threadID, Text: cur.Text, State: cur.State}); err != nil {
				return err
			}
		default:
			cause = ComposerDraftConflict
			if err := q.UpsertThreadComposerConflict(ctx, db.UpsertThreadComposerConflictParams{
				ThreadID: threadID, ID: ids.New("tcc"), Device: in.Device, Text: in.Text, State: in.State, BaseRev: in.BaseRev, CreatedAt: s.now(),
			}); err != nil {
				return err
			}
			if err := q.TrimThreadComposerConflicts(ctx, db.TrimThreadComposerConflictsParams{ThreadID: threadID, Keep: maxComposerConflicts}); err != nil {
				return err
			}
		}
		rev = cur.Rev
		cs, err := q.ListThreadComposerConflicts(ctx, threadID)
		if err != nil {
			return err
		}
		out = composerDraftFrom(cur, cs)
		return nil
	})
	if err != nil {
		return false, ComposerDraft{}, err
	}
	if cause != "" {
		s.composerSink(threadID, rev, in.Device, cause)
	}
	return saved, out, nil
}

// DeleteComposerConflict 删除一份冲突副本（主人已处理：插入、替换或丢弃）。
func (s *Service) DeleteComposerConflict(ctx context.Context, threadID, id string) error {
	if _, err := s.get(ctx, threadID); err != nil {
		return err
	}
	n, err := s.st.Q.DeleteThreadComposerConflict(ctx, db.DeleteThreadComposerConflictParams{ThreadID: threadID, ID: id})
	if err != nil {
		return err
	}
	if n == 0 {
		return errf(CodeComposerConflictNotFound, "conflict copy not found")
	}
	rev := int64(0)
	if r, err := getComposerRow(ctx, s.st.Q, threadID); err == nil {
		rev = r.Rev
	}
	s.composerSink(threadID, rev, "", ComposerDraftDismissed)
	return nil
}

// takeComposerClaim 取出并删除帧上的 orynDraft，返回认领与去掉该字段后的帧；没有该字段时原样返回 nil。
func takeComposerClaim(frame json.RawMessage) (*composerClaim, json.RawMessage, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return nil, frame, nil
	}
	raw, has := m[orynDraftKey]
	if !has {
		return nil, frame, nil
	}
	delete(m, orynDraftKey)
	out, err := json.Marshal(m)
	if err != nil {
		return nil, frame, nil
	}
	var c composerClaim
	if err := json.Unmarshal(raw, &c); err != nil || c.Rev < 0 || !composerDeviceRE.MatchString(c.Device) {
		return nil, frame, errf(RouteInvalidFrame, orynDraftKey+" must be {rev, device, edited}")
	}
	return &c, out, nil
}

// claimComposerDraft 认领随消息发出的那一版草稿（见文件头）。返回的标记交给 restoreComposerDraft 在命令没能受理时还原。
func (s *Service) claimComposerDraft(ctx context.Context, threadID string, c composerClaim) (*composerMark, error) {
	var mark *composerMark
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		if !c.Edited && c.Rev > 0 && c.Rev <= cur.SentRev {
			return errf(CodeDraftAlreadySent, "this draft has already been sent from another device")
		}
		mark = &composerMark{claim: c, prev: cur}
		next := cur
		if cur.Rev == c.Rev {
			next.Rev = cur.Rev + 1
			next.Text, next.State, next.Device = "", "", c.Device
			next.UpdatedAt = s.now()
			next.SentRev, next.SentDevice, next.ClearedRev = c.Rev, c.Device, next.Rev
			mark.cleared, mark.newRev = true, next.Rev
		} else if c.Rev > cur.SentRev {
			next.SentRev = c.Rev
		} else {
			return nil
		}
		return q.UpsertThreadComposerDraft(ctx, db.UpsertThreadComposerDraftParams(next))
	})
	if err != nil {
		return nil, err
	}
	if mark.cleared {
		s.composerSink(threadID, mark.newRev, c.Device, ComposerDraftSent)
	}
	return mark, nil
}

// restoreComposerDraft 撤销 claimComposerDraft：清空过的只在 rev 仍是清空后的值时还原内容（rev 再 + 1），
// 期间有新输入的不动；sent_rev 只在仍是本次认领的值时回到原值。失败只记日志。
func (s *Service) restoreComposerDraft(ctx context.Context, threadID string, m *composerMark) {
	if m == nil {
		return
	}
	var rev int64
	restored := false
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		next := cur
		switch {
		case m.cleared && cur.Rev == m.newRev:
			// 清空之后没有别的改动：内容与发送记录都回到认领之前
			next = m.prev
			next.Rev = cur.Rev + 1
			next.UpdatedAt = s.now()
			rev, restored = next.Rev, true
		case cur.SentRev == m.claim.Rev && cur.SentRev != m.prev.SentRev:
			// 已有新输入：内容不动，只撤销这次的发送记录（这一版其实没有发出）
			next.SentRev, next.SentDevice, next.ClearedRev = m.prev.SentRev, m.prev.SentDevice, m.prev.ClearedRev
		default:
			return nil
		}
		return q.UpsertThreadComposerDraft(ctx, db.UpsertThreadComposerDraftParams(next))
	})
	if err != nil {
		slog.Warn("threads: 还原输入框草稿失败", "thread", threadID, "err", err)
		return
	}
	if restored {
		s.composerSink(threadID, rev, m.prev.Device, ComposerDraftRestored)
	}
}
