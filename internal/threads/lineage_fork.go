package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// inheritImages 在建 fork 的事务里登记它能用原线程的哪几个附件：分叉点 entry 为止（whole 时整份会话都拷过去）的用户消息里列着、
// 原线程自己也能用的。分叉点已经入库，它的祖先都先于它入库；查不到时一个也不登记，图片放回输入框时按来源不明处理。
func inheritImages(ctx context.Context, q *db.Queries, source, fork, entry string, whole bool) error {
	p := db.ListForkAttachmentMessagesParams{ThreadID: source, EntryID: entry}
	if whole {
		p.Whole = 1
	}
	rows, err := q.ListForkAttachmentMessages(ctx, p)
	if err != nil {
		return err
	}
	w := withheldWriter{q: q, scope: source}
	seen := map[string]bool{}
	for _, payload := range rows {
		for _, id := range userMessageFiles(payload) {
			if seen[id] || !isAttachmentRef(id) {
				continue
			}
			seen[id] = true
			a, err := q.GetAttachment(ctx, id)
			if err != nil || a.ThreadID == nil {
				continue // 已删除
			}
			if ok, err := w.access(ctx, id); err != nil {
				return err
			} else if ok != refUsable {
				continue
			}
			if err := q.GrantAttachment(ctx, db.GrantAttachmentParams{ThreadID: fork, AttachmentID: id}); err != nil {
				return err
			}
		}
	}
	return nil
}

// userMessageFiles 是一条用户消息末尾的附件块里列出的附件与文件库文件；不是用户消息时为空。
func userMessageFiles(payload []byte) []string {
	var e struct {
		Message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(payload, &e) != nil || e.Message.Role != "user" {
		return nil
	}
	var text string
	if json.Unmarshal(e.Message.Content, &text) == nil {
		return blockFiles(text)
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(e.Message.Content, &blocks)
	var out []string
	for _, b := range blocks {
		out = append(out, blockFiles(b.Text)...)
	}
	return out
}

func blockFiles(text string) []string {
	_, block, ok := cutAttachmentBlock(text)
	if !ok {
		return nil
	}
	var out []string
	for _, m := range blockFileRE.FindAllStringSubmatch(block, -1) {
		out = append(out, m[1])
	}
	return out
}

// dropCopiedAttachments 在复制环境的 fork 的 agent 启动之前，删掉随快照带过来、这个 fork 不能用的附件文件，以及没有遮住的图：源环境里
// 打码时可能正断着、冻结着，还没来得及删。
func (s *Service) dropCopiedAttachments(ctx context.Context, t *thread, sourceID, sourceOrb, orbID string) {
	if s.attach == nil {
		return
	}
	forkID := t.id
	if err := s.st.Q.AddCopiedOrbCopies(ctx, db.AddCopiedOrbCopiesParams{ForkID: forkID, OrbID: orbID, SourceOrb: sourceOrb, SourceID: sourceID, DeliveredAt: time.Now().UnixNano()}); err != nil {
		slog.Error("threads: 登记随环境复制过来的附件失败", "thread", forkID, "err", err)
	}
	s.clearCopiesFirst(ctx, t, true)
	rows, err := s.st.Q.ListUngrantedOnOrb(ctx, db.ListUngrantedOnOrbParams{OrbID: sourceOrb, SourceID: sourceID, ForkID: forkID})
	if err != nil {
		slog.Warn("threads: 列出 fork 环境里多出的附件失败", "thread", forkID, "err", err)
		return
	}
	for len(rows) > 0 {
		owner := rows[0].ThreadID
		n := slices.IndexFunc(rows, func(r db.ListUngrantedOnOrbRow) bool { return r.ThreadID != owner })
		if n < 0 {
			n = len(rows)
		}
		ids := make([]string, n)
		for i, r := range rows[:n] {
			ids[i] = r.ID
		}
		if err := s.attach.Revoke(ctx, orbID, owner, ids); err != nil {
			slog.Warn("threads: 删除 fork 环境里多出的附件失败", "thread", forkID, "err", err)
		}
		rows = rows[n:]
	}
}
