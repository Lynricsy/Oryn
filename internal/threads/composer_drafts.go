package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 输入框草稿的跨设备同步：首页和每个线程各一份主草稿（正文 + 前端 JSON 编码的占位表与附件 state），rev 只增不减。
// 保存须带上基于的 rev：一致才写入；不一致但内容与主草稿相同时视同已保存；其余（过期的、迟到的保存）不覆盖
// 主草稿，存成冲突副本，由主人在输入框上方决定放在哪里；接着同一份写又被拒时顶替它自己的上一份（replaces），别的一概不动。服务端从不自动合并两份内容；state 只用来取不可发送标记（withheld.go）。
//
// 消息随帧带上 `orynDraft {rev, device, edited, kept?}` 时，受理前在同一事务里认领这一版：未改动（edited = false）的
// 同一版本已发出过 → 拒绝（并发发送去重）；主草稿仍是这一版 → 清空（rev + 1；没有随消息发出的附件 kept 留下）并记下 sent_rev / sent_device /
// cleared_rev；主草稿已被别的设备改过 → 不清空（别人的新输入留着），只记 sent_rev / sent_device。发出的设备重开页面时据此知道那一版送到了没有。命令没能受理（同步出错或 failCmd）时，
// 只有 rev 仍是本次清空后的值才还原，期间又有新输入的不动。
//
// 消息的幂等键与正文同认领一起落库（outbox.go）：控制面重启后，网页用同一个键重发没等到应答的消息，不当成另一台设备又发了一次。

const (
	// HomeComposerID 是新建线程输入框的同步键，使用独立的首页草稿表，不对应真实线程。
	HomeComposerID = "home"

	// CodeDraftAlreadySent 表示这一版输入框草稿已随另一条消息发出（409）。
	CodeDraftAlreadySent = "draft_already_sent"
	// CodeInvalidComposerDraft 表示输入框草稿的保存请求不合格（400）。
	CodeInvalidComposerDraft = "invalid_composer_draft"
	// CodeComposerConflictNotFound 表示冲突副本不存在（404）。
	CodeComposerConflictNotFound = "composer_conflict_not_found"
	// CodeRecallNotFound 表示没有这条有结果的撤回（404）。
	CodeRecallNotFound = "recall_not_found"

	// maxComposerText 是输入框草稿正文的字节数上限（256 KiB）。
	maxComposerText = 256 << 10
	// maxComposerState 是 state（占位表与附件的 JSON）的字节数上限（1 MiB；折叠的长粘贴原文在占位表里）。
	maxComposerState = 1 << 20
	// maxComposerConflicts 是每个输入框保留的冲突副本数（超出时删最旧的）。
	maxComposerConflicts = 20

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

// ComposerDraftSink 是 Sink 的可选扩展：输入框草稿或冲突副本变了，通知对应线程或首页的订阅者重取。
type ComposerDraftSink interface {
	ComposerDraft(threadID string, rev int64, device, cause string)
}

// ComposerDraft 是输入框草稿与冲突副本。没有保存过时 Rev 为 0、正文与 State 为空。
type ComposerDraft struct {
	Rev       int64
	Text      string
	State     string
	Device    string
	UpdatedAt int64
	// SentRev / SentDevice 是最近一次随消息发出的版本与发出的设备；没有发出过时 SentDevice 为空。
	SentRev    int64
	SentDevice string
	Conflicts  []ComposerConflict
	// Withheld 是这个输入框的不可发送附件记录（withheld.go），与草稿内容、Rev 无关。
	Withheld apigen.WithheldAttachments
}

// ComposerConflict 是一份被拒的过期保存。
type ComposerConflict struct {
	ID        string
	Device    string
	Text      string
	State     string
	BaseRev   int64
	CreatedAt int64
}

// Auto 报告这份是没有送达的自动消息，不是主人写的：来源记在 thread_sends.origin，还给主人时写进设备 id（unsentMessage）。
func (c ComposerConflict) Auto() bool {
	return strings.HasPrefix(c.Device, unsentDevice) && strings.HasSuffix(c.Device, autoCopy) || strings.HasPrefix(c.Device, returnedDevice) && strings.HasSuffix(c.Device, "-"+returnedMain+autoCopy)
}

// ComposerDraftInput 是一次保存：基于的 rev 与这台设备眼下的全部内容。
type ComposerDraftInput struct {
	BaseRev int64
	Text    string
	State   string
	Device  string
	// Replaces 是接着同一份写时顶替的那份冲突副本（上一次应答的 ConflictID），可以为空。
	Replaces string
}

// ComposerSaveResult 是一次保存的结果。
type ComposerSaveResult struct {
	// Saved 为真：主草稿已是这份内容；为假：基于的 rev 已过期且内容不同，主草稿不变。
	Saved bool
	// ConflictID 是这次存成的冲突副本；Saved 为真、或内容是空的时为空。
	ConflictID string
	Draft      ComposerDraft
}

// composerClaim 是消息帧的 orynDraft 和创建请求的 homeDraft 共用的草稿版本、设备与未保存改动标记。
type composerClaim apigen.ComposerDraftClaim

func (c composerClaim) valid() bool {
	return c.Rev >= 0 && composerDeviceRE.MatchString(c.Device) && validComposerContent("", derefStr(c.Kept)) == nil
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

func (s *Service) checkComposerTarget(ctx context.Context, threadID string) error {
	if threadID == HomeComposerID {
		return nil
	}
	_, err := s.get(ctx, threadID)
	return err
}

// getComposerRow 读主草稿；没有时返回 rev 0 的空行。两套表的行同形，统一用线程草稿行处理版本。
func getComposerRow(ctx context.Context, q *db.Queries, threadID string) (db.ThreadComposerDraft, error) {
	var r db.ThreadComposerDraft
	var err error
	if threadID == HomeComposerID {
		var home db.HomeComposerDraft
		home, err = q.GetHomeComposerDraft(ctx, threadID)
		r = db.ThreadComposerDraft(home)
	} else {
		r, err = q.GetThreadComposerDraft(ctx, threadID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return db.ThreadComposerDraft{ThreadID: threadID}, nil
	}
	return r, err
}

func upsertComposerRow(ctx context.Context, q *db.Queries, r db.ThreadComposerDraft) error {
	if r.ThreadID == HomeComposerID {
		return q.UpsertHomeComposerDraft(ctx, db.UpsertHomeComposerDraftParams(r))
	}
	return q.UpsertThreadComposerDraft(ctx, db.UpsertThreadComposerDraftParams(r))
}

func composerConflictFrom(c db.ThreadComposerConflict) ComposerConflict {
	return ComposerConflict{ID: c.ID, Device: c.Device, Text: c.Text, State: c.State, BaseRev: c.BaseRev, CreatedAt: c.CreatedAt}
}

func composerDraftFrom(ctx context.Context, q *db.Queries, r db.ThreadComposerDraft) (ComposerDraft, error) {
	d := ComposerDraft{Rev: r.Rev, Text: r.Text, State: r.State, Device: r.Device, UpdatedAt: r.UpdatedAt, SentRev: r.SentRev, SentDevice: r.SentDevice}
	var err error
	if d.Withheld, err = getWithheld(ctx, q, r.ThreadID); err != nil {
		return ComposerDraft{}, err
	}
	if r.ThreadID == HomeComposerID {
		cs, err := q.ListHomeComposerConflicts(ctx, r.ThreadID)
		if err != nil {
			return ComposerDraft{}, err
		}
		d.Conflicts = make([]ComposerConflict, len(cs))
		for i, c := range cs {
			d.Conflicts[i] = composerConflictFrom(db.ThreadComposerConflict(c))
		}
	} else {
		cs, err := q.ListThreadComposerConflicts(ctx, r.ThreadID)
		if err != nil {
			return ComposerDraft{}, err
		}
		d.Conflicts = make([]ComposerConflict, len(cs))
		for i, c := range cs {
			d.Conflicts[i] = composerConflictFrom(c)
		}
	}
	return d, nil
}

// GetComposerDraft 返回首页或线程的输入框草稿与冲突副本（冲突副本按时间升序）。
func (s *Service) GetComposerDraft(ctx context.Context, threadID string) (ComposerDraft, error) {
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return ComposerDraft{}, err
	}
	var out ComposerDraft
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		r, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		out, err = composerDraftFrom(ctx, q, r)
		return err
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

// saveComposerRow 写入新主草稿，与它相同的冲突副本随之解决。
func saveComposerRow(ctx context.Context, q *db.Queries, r db.ThreadComposerDraft) error {
	if err := upsertComposerRow(ctx, q, r); err != nil {
		return err
	}
	match := db.DeleteThreadComposerConflictsMatchingParams{ThreadID: r.ThreadID, Text: r.Text, State: r.State}
	if r.ThreadID == HomeComposerID {
		return q.DeleteHomeComposerConflictsMatching(ctx, db.DeleteHomeComposerConflictsMatchingParams(match))
	}
	return q.DeleteThreadComposerConflictsMatching(ctx, match)
}

// saveComposerConflict 另存一份冲突副本；`replaces` 点名的、与同一设备内容相同的由它顶替。
func saveComposerConflict(ctx context.Context, q *db.Queries, c db.InsertThreadComposerConflictParams, replaces string) error {
	old := db.DeleteSupersededThreadComposerConflictParams{ThreadID: c.ThreadID, Device: c.Device, Replaces: replaces, Text: c.Text, State: c.State}
	if c.ThreadID == HomeComposerID {
		if err := q.DeleteSupersededHomeComposerConflict(ctx, db.DeleteSupersededHomeComposerConflictParams(old)); err != nil {
			return err
		}
		if err := q.InsertHomeComposerConflict(ctx, db.InsertHomeComposerConflictParams(c)); err != nil {
			return err
		}
		return q.TrimHomeComposerConflicts(ctx, maxComposerConflicts)
	}
	if err := q.DeleteSupersededThreadComposerConflict(ctx, old); err != nil {
		return err
	}
	if err := q.InsertThreadComposerConflict(ctx, c); err != nil {
		return err
	}
	return q.TrimThreadComposerConflicts(ctx, db.TrimThreadComposerConflictsParams{ThreadID: c.ThreadID, Keep: maxComposerConflicts})
}

// PutComposerDraft 保存输入框草稿，返回保存后的草稿与冲突副本。基于的 rev 已过期且内容不同时不写主草稿，存成冲突副本；
// 空内容没有要保护的，不留副本。
//
// 发出设备的接续：最近一次发送清空了主草稿、之后没有别的改动（rev 仍是 cleared_rev）时，同一设备基于 sent_rev 的
// 保存照常写入（发送失败放回的草稿、刚发完接着打的字，在它收到清空推送之前就能保存）。
func (s *Service) PutComposerDraft(ctx context.Context, threadID string, in ComposerDraftInput) (ComposerSaveResult, error) {
	var res ComposerSaveResult
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return res, err
	}
	if !composerDeviceRE.MatchString(in.Device) {
		return res, errf(CodeInvalidComposerDraft, "device must be 1-64 characters of [A-Za-z0-9_-]")
	}
	if in.BaseRev < 0 {
		return res, errf(CodeInvalidComposerDraft, "baseRev must not be negative")
	}
	if err := validComposerContent(in.Text, in.State); err != nil {
		return res, err
	}
	cause := ""
	w := withheldWriter{scope: threadID, now: s.now()}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := getComposerRow(ctx, q, threadID)
		if err != nil {
			return err
		}
		// 只改了文字：附件的来源与标记上次保存时已经登记过
		known := in.State == cur.State
		same := in.Text == cur.Text && in.State == cur.State
		continues := cur.ClearedRev != 0 && cur.Rev == cur.ClearedRev && in.BaseRev == cur.SentRev && in.Device == cur.SentDevice
		switch {
		case same:
			res.Saved = true
		case in.BaseRev == cur.Rev || continues:
			res.Saved, cause = true, ComposerDraftSaved
			cur.Rev++
			cur.Text, cur.State, cur.Device = in.Text, in.State, in.Device
			cur.UpdatedAt = s.now()
			if err := saveComposerRow(ctx, q, cur); err != nil {
				return err
			}
		case in.Text != "" || in.State != "":
			cause = ComposerDraftConflict
			res.ConflictID = ids.New("tcc")
			if err := saveComposerConflict(ctx, q, db.InsertThreadComposerConflictParams{
				ThreadID: threadID, ID: res.ConflictID, Device: in.Device, Text: in.Text, State: in.State, BaseRev: in.BaseRev, CreatedAt: s.now(),
			}, in.Replaces); err != nil {
				return err
			}
		}
		if w.q = q; !known {
			if err := w.absorbDraft(ctx, in.State); err != nil {
				return err
			}
		}
		res.Draft, err = composerDraftFrom(ctx, q, cur)
		return err
	})
	if err != nil {
		return ComposerSaveResult{}, err
	}
	if cause != "" {
		s.composerSink(threadID, res.Draft.Rev, in.Device, cause)
	}
	s.notifyWithheld(ctx, &w, in.Device)
	if len(w.touched) > 0 {
		res.Draft.Withheld.Recalls = s.awaitRecall(ctx, threadID)
	}
	return res, nil
}

// DeleteComposerConflict 删除一份冲突副本（主人已处理：插入、替换或丢弃）。
func (s *Service) DeleteComposerConflict(ctx context.Context, threadID, id string) error {
	if err := s.checkComposerTarget(ctx, threadID); err != nil {
		return err
	}
	var n int64
	var err error
	if threadID == HomeComposerID {
		n, err = s.st.Q.DeleteHomeComposerConflict(ctx, id)
	} else {
		n, err = s.st.Q.DeleteThreadComposerConflict(ctx, db.DeleteThreadComposerConflictParams{ThreadID: threadID, ID: id})
	}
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
	if err := json.Unmarshal(raw, &c); err != nil || !c.valid() {
		return nil, frame, errf(RouteInvalidFrame, orynDraftKey+" must be {rev, device, edited, kept?}")
	}
	return &c, out, nil
}

// claimComposerDraft 认领随消息发出的那一版草稿（见文件头）并记下幂等键；c 为 nil 表示没有草稿可认领，只记键。返回的标记交给 restoreComposerDraft 在命令没能受理时还原。
func (s *Service) claimComposerDraft(ctx context.Context, threadID string, c *composerClaim, m newSend) (*composerMark, error) {
	var mark *composerMark
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		if c == nil {
			return s.recordSendTx(ctx, q, threadID, m, 0)
		}
		mark, err = s.claimComposerDraftTx(ctx, q, threadID, *c, m)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.notifyComposerClaim(threadID, mark)
	return mark, nil
}

// claimHomeDraftTx 与新建线程共用事务，创建失败时由事务回滚，提交成功后再调用 notifyHomeDraft。
func (s *Service) claimHomeDraftTx(ctx context.Context, q *db.Queries, c *apigen.ComposerDraftClaim) (*composerMark, error) {
	if c == nil {
		return nil, nil
	}
	claim := composerClaim(*c)
	if !claim.valid() {
		return nil, errf(CodeInvalidComposerDraft, "homeDraft must be {rev, device, edited, kept?}")
	}
	return s.claimComposerDraftTx(ctx, q, HomeComposerID, claim, newSend{})
}

func (s *Service) notifyHomeDraft(m *composerMark) {
	s.notifyComposerClaim(HomeComposerID, m)
}

func (s *Service) notifyComposerClaim(threadID string, m *composerMark) {
	if m != nil && m.cleared {
		s.composerSink(threadID, m.newRev, m.claim.Device, ComposerDraftSent)
	}
}

func (s *Service) claimComposerDraftTx(ctx context.Context, q *db.Queries, threadID string, c composerClaim, m newSend) (*composerMark, error) {
	cur, err := getComposerRow(ctx, q, threadID)
	if err != nil {
		return nil, err
	}
	// 未来版本不能写入 sent_rev，否则之后的真实输入都会被误判为已发送。
	if c.Rev > cur.Rev {
		return nil, errf(CodeInvalidComposerDraft, "draft rev is newer than the current draft")
	}
	mark := &composerMark{claim: c, prev: cur}
	if !c.Edited && c.Rev > 0 && c.Rev <= cur.SentRev {
		others := false
		if threadID != HomeComposerID {
			if others, err = sentBefore(ctx, q, threadID, m.key, c.Rev); err != nil {
				return nil, err
			}
		}
		// 首页随建线程的事务认领，发出过就一定建成了；线程里要有别的命令的记录，或记着是别的设备，才能说另有一条已发出
		if threadID == HomeComposerID || others || (c.Rev == cur.SentRev && cur.SentDevice != c.Device) {
			return nil, errf(CodeDraftAlreadySent, "this draft has already been sent from another device")
		}
		return nil, errSendUnconfirmed()
	}
	if err := s.recordSendTx(ctx, q, threadID, m, c.Rev); err != nil {
		return nil, err
	}
	next := cur
	// 上一条留下的附件紧接着又发：发出的设备还没收到上一次清空的推送，仍基于上一次发出的版本（同 PutComposerDraft 的接续）
	continues := cur.State != "" && cur.ClearedRev != 0 && cur.Rev == cur.ClearedRev && c.Rev == cur.SentRev && c.Device == cur.SentDevice
	if cur.Rev == c.Rev || continues {
		next.Rev++
		next.Text, next.State, next.Device = "", derefStr(c.Kept), c.Device
		next.UpdatedAt = s.now()
		next.SentRev, next.SentDevice, next.ClearedRev = c.Rev, c.Device, next.Rev
		mark.cleared, mark.newRev = true, next.Rev
	} else if c.Rev > cur.SentRev {
		next.SentRev, next.SentDevice = c.Rev, c.Device
	} else {
		return mark, nil
	}
	if err := upsertComposerRow(ctx, q, next); err != nil {
		return nil, err
	}
	return mark, nil
}

// restoreComposerDraft 撤销 claimComposerDraft：清空过的只在 rev 仍是清空后的值时还原内容（rev 再 + 1），
// 期间有新输入的不动；sent_rev 只在仍是本次认领的值时回到原值。失败只记日志。
func (s *Service) restoreComposerDraft(ctx context.Context, threadID string, m *composerMark) (restored bool) {
	if m == nil {
		return false
	}
	var rev int64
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
		return upsertComposerRow(ctx, q, next)
	})
	if err != nil {
		slog.Warn("threads: 还原输入框草稿失败", "thread", threadID, "err", err)
		return false
	}
	if restored {
		s.composerSink(threadID, rev, m.prev.Device, ComposerDraftRestored)
	}
	return restored
}
