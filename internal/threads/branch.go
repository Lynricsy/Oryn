package threads

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MessageBranch 保留完整的活动链（包括非消息游标），按需分批读取 message 正文。
// 链路来自不同会话文件，顺序不一定是 seq 顺序。
type MessageBranch struct {
	q             *db.Queries
	threadID      string
	links         []transcript.Entry
	includeCustom bool
}

// WithCustomMessages 让本次遍历也读取独立落盘的 custom_message，调用方仍须筛选可见类型。
func (b MessageBranch) WithCustomMessages() MessageBranch {
	b.includeCustom = true
	return b
}

// MessageBranch 取线程最新叶子的活动链，线程不存在时返回 ErrNotFound。
func (s *Service) MessageBranch(ctx context.Context, id string) (MessageBranch, error) {
	return ReadBranch(ctx, s.st, id)
}

// ReadBranch 同 Service.MessageBranch，只需要库。
func ReadBranch(ctx context.Context, st *store.Store, id string) (MessageBranch, error) {
	head, err := st.Reader().GetThreadEntryCursor(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return MessageBranch{}, ErrNotFound
	}
	if err != nil {
		return MessageBranch{}, err
	}
	links, err := st.MainBranchLinks(ctx, id, math.MaxInt64)
	if err != nil {
		return MessageBranch{}, err
	}
	return MessageBranch{q: st.Reader(), threadID: id, links: transcript.ActiveBranch(links, head.LeafEntryID)}, nil
}

// Seqs 返回分支上全部条目的 seq。
func (b MessageBranch) Seqs() map[int64]struct{} {
	out := make(map[int64]struct{}, len(b.links))
	for _, e := range b.links {
		out[e.Seq] = struct{}{}
	}
	return out
}

// After 返回指定条目之后的分支。游标不在活动链上时 ok 为假。
func (b MessageBranch) After(file, entryID string) (rest MessageBranch, ok bool) {
	for i, e := range b.links {
		if e.File == file && e.EntryID == entryID {
			b.links = b.links[i+1:]
			return b, true
		}
	}
	return MessageBranch{}, false
}

// SplitAt 找到分支上第一条达到指定 seq 的可见消息，返回它之前、之后的两段（均不含该消息）。
// 只读可能成为锚点的正文；没有可见锚点时全部归入 before。
func (b MessageBranch) SplitAt(ctx context.Context, seq int64, visible func(transcript.Entry) bool) (before, after MessageBranch, err error) {
	cut := len(b.links)
	err = b.walk(ctx, false, seq, 1, func(e transcript.Entry) bool {
		if !visible(e) {
			return true
		}
		cut = slices.IndexFunc(b.links, func(link transcript.Entry) bool { return link.Seq == e.Seq })
		return false
	})
	before, after = b, b
	before.links, after.links = b.links[:cut], b.links[min(cut+1, len(b.links)):]
	return before, after, err
}

// At 取出分支上 seq 对应的消息条目；不在分支上或不是消息时 ok 为假。
func (b MessageBranch) At(ctx context.Context, seq int64) (e transcript.Entry, ok bool, err error) {
	i := slices.IndexFunc(b.links, func(link transcript.Entry) bool { return link.Seq == seq })
	if i < 0 {
		return transcript.Entry{}, false, nil
	}
	b.links = b.links[i : i+1]
	err = b.Forward(ctx, func(got transcript.Entry) bool {
		e, ok = got, true
		return false
	})
	return e, ok, err
}

// Forward 按分支顺序读消息，yield 返回假时停止。
func (b MessageBranch) Forward(ctx context.Context, yield func(transcript.Entry) bool) error {
	return b.walk(ctx, false, 0, 16, yield)
}

// Backward 从末尾回读消息，yield 返回假时停止。常用的最后一条回复只需取一条正文。
func (b MessageBranch) Backward(ctx context.Context, yield func(transcript.Entry) bool) error {
	return b.walk(ctx, true, 0, 1, yield)
}

func (b MessageBranch) walk(ctx context.Context, reverse bool, minSeq int64, batch int, yield func(transcript.Entry) bool) error {
	const maxBatch = 64
	seqs := make([]int64, 0, maxBatch)
	for len(b.links) > 0 {
		seqs = seqs[:0]
		for len(b.links) > 0 && len(seqs) < batch {
			var link transcript.Entry
			if reverse {
				n := len(b.links) - 1
				link, b.links = b.links[n], b.links[:n]
			} else {
				link, b.links = b.links[0], b.links[1:]
			}
			if link.Seq >= minSeq && (link.Type == "message" || b.includeCustom && link.Type == "custom_message") {
				seqs = append(seqs, link.Seq)
			}
		}
		rows, err := b.load(ctx, seqs)
		if err != nil {
			return err
		}
		for _, r := range rows {
			e := transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type, TS: r.Ts, Payload: r.Payload}
			if !yield(e) {
				return nil
			}
		}
		batch = min(batch*4, maxBatch)
	}
	return nil
}

// load 将 SQL 按 seq 升序返回的行还原为请求顺序。两次查询之间被删除的行跳过。
func (b MessageBranch) load(ctx context.Context, seqs []int64) ([]db.Entry, error) {
	if len(seqs) == 0 {
		return nil, nil
	}
	rows, err := b.q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: b.threadID, Seqs: seqs})
	if err != nil || len(rows) < 2 || slices.IsSorted(seqs) {
		return rows, err
	}
	if slices.IsSortedFunc(seqs, func(a, b int64) int { return cmp.Compare(b, a) }) {
		slices.Reverse(rows)
		return rows, nil
	}
	bySeq := make(map[int64]int, len(rows))
	for i := range rows {
		bySeq[rows[i].Seq] = i
	}
	out := make([]db.Entry, 0, len(rows))
	for _, seq := range seqs {
		if i, ok := bySeq[seq]; ok {
			out = append(out, rows[i])
		}
	}
	return out, nil
}

// RecentBranchMessages 取指定叶子所在分支的末 n 条消息，旧在前，含工具结果及无文本的消息。
func (s *Service) RecentBranchMessages(ctx context.Context, th db.Thread, n int) ([]db.Entry, error) {
	links, err := s.st.MainBranchLinks(ctx, th.ID, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	seqs := transcript.BranchSeqs(links, th.LeafEntryID, func(e *transcript.Entry) bool { return e.Type == "message" })
	if len(seqs) > n {
		seqs = seqs[len(seqs)-n:]
	}
	b := MessageBranch{q: s.st.Reader(), threadID: th.ID}
	return b.load(ctx, seqs)
}

// LastAnswers 返回最后一轮说完的全部答复，按时间顺序；由 turn 决定没有正文时往不往上看。
func (b MessageBranch) LastAnswers(ctx context.Context, turn transcript.LastTurn) ([]transcript.Answer, error) {
	return store.LastAnswersOn(ctx, b.q, b.threadID, b.links, turn)
}

// LastRole 返回最后一条 user / assistant / toolResult 消息的角色。
func (b MessageBranch) LastRole(ctx context.Context) (role string, err error) {
	err = b.Backward(ctx, func(e transcript.Entry) bool {
		m, ok := transcript.ParseMessage(e)
		if !ok {
			return true
		}
		if m.Role == "user" || m.Role == "assistant" || m.Role == "toolResult" {
			role = m.Role
		}
		return role == ""
	})
	return role, err
}

// BranchModels 返回活动分支上助手消息实际用过的模型 id（去重，按首次出现）。不含子 agent 用的。
func (s *Service) BranchModels(ctx context.Context, id string) ([]string, error) {
	b, err := s.MessageBranch(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []string
	err = b.Forward(ctx, func(e transcript.Entry) bool {
		var p struct {
			Message struct {
				Role  string `json:"role"`
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(e.Payload, &p) == nil && p.Message.Role == "assistant" && p.Message.Model != "" && !slices.Contains(out, p.Message.Model) {
			out = append(out, p.Message.Model)
		}
		return true
	})
	return out, err
}
