package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 控制面重启后，内存里「标签 → 回合」的对应没有了，带标签投递的结局从会话记录里找。只认落盘的记录，不按先后猜：
//
//   - 哪条消息是它的：写给 agent 之前按标签记下写出时的位置与正文摘要（tagged_inputs）。
//   - 回合到哪里为止：omp 给插话的 user 条目写 steering、给自己注入的写 synthetic（oryn-core 的 oryn-turn.ts 按同样的字段换回合）。
//     不带这两个字段的 user 消息开始下一个回合。空闲时到达的插话也带 steering，却是新回合，所以只有回合还没结束、中间没有换过进程时
//     才算并进来；已经结束的，结局就是那时的。
//   - 自动续跑：orbd 在被打断的会话里写崩溃提示，控制面随后投递的续跑消息接着同一个回合。

// recoverPage 是 RecoveredOutcomeMatch 读条目的分页大小。
const recoverPage = 500

// taggedKeep 是 tagged_inputs 的保留时长；还有回报登记在等的不删。
const taggedKeep = 7 * 24 * time.Hour

// 会话里标明「写它的进程换了」的 custom 条目（omp 的 exit-diagnostics.ts）。
const (
	sessionExitType       = "session_exit"
	sessionActivationType = "session_activation"
)

// markTaggedLocked 在带标签的投递写给 agent 之前记下它的位置与正文。记不下来就不写出，否则重启后找不到它。调用方持有 t.mu。
func (s *Service) markTaggedLocked(t *thread, frame []byte, p *pendingCmd) error {
	if p == nil || p.tag == "" {
		return nil
	}
	now := s.now()
	return s.st.Tx(context.Background(), func(q *db.Queries) error {
		if err := q.PruneTaggedInputs(context.Background(), db.PruneTaggedInputsParams{ThreadID: t.id, Before: now - taggedKeep.Milliseconds()}); err != nil {
			return err
		}
		return q.InsertTaggedInput(context.Background(), db.InsertTaggedInputParams{ThreadID: t.id, Tag: p.tag, Anchor: t.lastSeq,
			Sha: textSha(strings.TrimSpace(frameText(frame))), WrittenAt: now})
	})
}

// taggedAnchor 按 tagged_inputs 认出标签 tag 的那条消息。正文相同的几次投递按写出的先后各认一条。
type taggedAnchor struct {
	tag  string
	rows []db.TaggedInput
}

func (a *taggedAnchor) match(e transcript.Entry) bool {
	shas := userTextShas(e.Payload)
	for i, r := range a.rows {
		if e.Seq > r.Anchor && slices.Contains(shas, r.Sha) {
			a.rows = slices.Delete(a.rows, i, i+1)
			return r.Tag == a.tag
		}
	}
	return false
}

// turnScan 从投递的那条消息往后逐条读，得出它所在回合的结局。
type turnScan struct {
	end     *yieldInfo // 回合最近一次结束；之后又接着跑时清掉
	text    string
	hasText bool
	// crashed：回合中途崩溃过，还没看到续跑；restarted：之后换过进程，新来的插话不可能属于它。
	crashed, restarted bool
}

// custom 读一条 custom / custom_message 条目。
func (c *turnScan) custom(kind string) {
	switch kind {
	case transcript.AgentCrashCustomType:
		c.crashed = true
	case sessionExitType, sessionActivationType:
		c.restarted = true
	}
}

// message 读一条 message 条目；返回真表示它已经属于下一个回合。
func (c *turnScan) message(e transcript.Entry) (next bool) {
	m, ok := transcript.ParseMessage(e)
	switch {
	case !ok:
	case m.Role == "user" && c.crashed && strings.HasPrefix(m.Text, crashResumeHead):
		c.end, c.crashed, c.restarted = nil, false, false
	case m.Role == "user" && !m.Synthetic:
		return !m.Steering || c.end != nil || c.restarted
	case m.Role == "assistant":
		if strings.TrimSpace(m.Text) != "" {
			c.text, c.hasText = m.Text, true
		}
		var p struct {
			Message assistantHead `json:"message"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.Message.StopReason == "" || p.Message.StopReason == "toolUse" {
			c.end = nil
			break
		}
		y := assistantOutcome(p.Message)
		if y.status == TurnAborted {
			y.err = p.Message.ErrorMessage
		}
		if c.hasText {
			y.text = truncText(c.text, MaxTurnTextRunes)
		}
		c.end = &y
	}
	return false
}

// RecoveredOutcomeMatch 从会话记录里找带标签 tag 的投递所在回合的结局（控制面重启过，或没看到它怎么结束的）。tag 没有写出记录时
// （升级之前写出的）改按正文认：match 为真、时间不早于 since（毫秒）的 user 消息恰有一条才算，有几条就分不清是哪一条。
//
// ok 为真时 ev 是定论：回合结束的状态与正文；下一个回合已经开始却没有结束记录的是 TurnUnknown（中途崩溃又没有续跑的是
// TurnError / agent_crashed）。ok 为假表示还没有定论（消息还没出现、回合没结束、条目还没入库），ev 是此后一直没有新条目时该给出的
// 结局。两种情况都不带别的回合的正文与状态。HasText 恒为真：没有正文就是没有，调用方不必再去读库。
func (s *Service) RecoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(text string) bool, since int64) (ev TurnEvent, ok bool, err error) {
	unknown := TurnEvent{ThreadID: threadID, Status: TurnUnknown, HasText: true}
	rq := s.st.Reader()
	row, err := rq.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return TurnEvent{}, false, ErrNotFound
	}
	if err != nil {
		return TurnEvent{}, false, err
	}
	rows, err := rq.ListTaggedInputs(ctx, db.ListTaggedInputsParams{ThreadID: threadID, Tag: tag})
	if err != nil {
		return TurnEvent{}, false, err
	}
	after := int64(0)
	if len(rows) > 0 {
		after = slices.MinFunc(rows, func(a, b db.TaggedInput) int { return int(a.Anchor - b.Anchor) }).Anchor
	} else if n, err := rq.CountWaitingTaggedSends(ctx, db.CountWaitingTaggedSendsParams{ThreadID: threadID, Tag: tag}); err != nil || n > 0 {
		return unknown, false, err // 还排着，没写给 agent
	}

	links, err := s.st.MainBranchLinks(ctx, threadID, math.MaxInt64)
	if err != nil {
		return TurnEvent{}, false, err
	}
	var customs []int64
	seqs := transcript.BranchSeqs(links, row.LeafEntryID, func(e *transcript.Entry) bool {
		if e.Seq <= after {
			return false
		}
		if e.Type == "custom" || e.Type == "custom_message" {
			customs = append(customs, e.Seq)
			return true
		}
		return e.Type == "message"
	})
	kinds := map[int64]string{}
	for part := range slices.Chunk(customs, recoverPage) {
		list, err := rq.ListEntryCustomTypes(ctx, db.ListEntryCustomTypesParams{ThreadID: threadID, Seqs: part})
		if err != nil {
			return TurnEvent{}, false, err
		}
		for _, r := range list {
			kinds[r.Seq] = r.CustomType
		}
	}

	anchor := &taggedAnchor{tag: tag, rows: rows}
	var scan *turnScan
	next := false // 下一个回合已经开始
read:
	for part := range slices.Chunk(seqs, recoverPage) {
		bySeq := make(map[int64]transcript.Entry, len(part))
		msgs := slices.DeleteFunc(slices.Clone(part), func(seq int64) bool { _, custom := kinds[seq]; return custom })
		if len(msgs) > 0 {
			list, err := rq.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: msgs})
			if err != nil {
				return TurnEvent{}, false, err
			}
			for _, e := range list {
				bySeq[e.Seq] = transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload}
			}
		}
		for _, seq := range part {
			if kind, custom := kinds[seq]; custom {
				if scan != nil && !next {
					scan.custom(kind)
				}
				continue
			}
			e, ok := bySeq[seq]
			if !ok {
				continue
			}
			if len(rows) > 0 {
				if scan == nil {
					if anchor.match(e) {
						scan = &turnScan{}
					}
				} else if scan.message(e) {
					next = true
					break read
				}
				continue
			}
			if m, ok := transcript.ParseMessage(e); ok && m.Role == "user" && entryTime(e) >= since && match(m.Text) {
				if scan != nil {
					return unknown, true, nil
				}
				scan = &turnScan{}
				continue
			}
			if scan != nil && !next {
				next = scan.message(e)
			}
		}
	}
	switch {
	case scan == nil:
		return unknown, false, nil
	case scan.end != nil && !(scan.crashed && scan.end.status == TurnAborted):
		return TurnEvent{ThreadID: threadID, Status: scan.end.status, Error: scan.end.err, Text: scan.end.text, HasText: true}, true, nil
	case scan.crashed: // 续跑可能还没投出来
		return TurnEvent{ThreadID: threadID, Status: TurnError, Error: crashErrorReason, HasText: true}, next, nil
	}
	return unknown, next, nil
}
