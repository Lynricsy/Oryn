package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 控制面重启后，内存里「标签 → 回合」的对应没有了，带标签投递的结局从会话记录里找。只认落盘的记录，不按先后猜：
//
//   - 哪条消息是它的：写给 agent 之前按标签记下写出时的位置与正文摘要，确定没有执行的再记上原因（tagged_inputs）。会话条目里没有
//     投递的标识，所以正文相同的几次投递只在位置能唯一确定归属时才认（claimInput），确定不了就是未确认。
//   - 回合到哪里为止：omp 给插话的 user 条目写 steering、给自己注入的写 synthetic（oryn-core 的 oryn-turn.ts 按同样的字段换回合）。
//     不带这两个字段的 user 消息、主人运行的技能（attribution 为 user 的 custom_message，插话的带 details.steering）开始下一个回合。
//     空闲时到达的插话也带 steering，却是新回合，所以只有回合还没结束、中间没有换过进程时才算并进来；已经结束的，结局就是那时的。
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
	if p == nil || p.inputKey() == "" {
		return nil
	}
	now := s.now()
	p.taggedSha = textSha(strings.TrimSpace(frameText(frame)))
	return s.st.Tx(context.Background(), func(q *db.Queries) error {
		if err := q.PruneTaggedInputs(context.Background(), db.PruneTaggedInputsParams{ThreadID: t.id, Before: now - taggedKeep.Milliseconds()}); err != nil {
			return err
		}
		return q.InsertTaggedInput(context.Background(), db.InsertTaggedInputParams{ThreadID: t.id, Tag: p.inputKey(), Anchor: t.lastSeq, Sha: p.taggedSha, WrittenAt: now})
	})
}

// inputKey 是这次投递在 tagged_inputs 里的标签：AutoMessage 的 Tag，没有 Tag 的按 Key 去重的投递用它的 Key；空 = 不记。
func (p *pendingCmd) inputKey() string {
	if p.tag == "" && p.send != nil {
		return p.send.inputKey()
	}
	return p.tag
}

func (r *outSend) inputKey() string {
	if r.tag == "" && r.bySender() {
		return r.key
	}
	return r.tag
}

// failTaggedInput 记下带标签的投递确定没有执行：它不会出现在会话里，不与正文相同的别的投递争同一条消息。记不下来只会让那一次认不出来。
func (s *Service) failTaggedInput(threadID, tag, sha, reason string) {
	if tag == "" || sha == "" {
		return
	}
	if err := s.st.Q.FailTaggedInput(context.Background(), db.FailTaggedInputParams{Failed: &reason, ThreadID: threadID, Tag: tag, Sha: sha}); err != nil {
		slog.Warn("threads: 记录投递没有执行失败", "thread", threadID, "tag", tag, "err", err)
	}
}

// claimInput 在正文相同的几次投递 rows 与会话里正文相同的消息 seqs 之间找出标签 tag 的那条。每条消息都属于某次在它之前写出的投递，
// 只剩一次投递可能时才认定，再排除它继续推；推不出来返回 false。
func claimInput(rows []db.TaggedInput, tag string, seqs []int64) (int64, bool) {
	rows, seqs = slices.Clone(rows), slices.Clone(seqs)
	for {
		found := false
		for i, seq := range seqs {
			owner := -1
			for j, r := range rows {
				if r.Anchor < seq {
					if owner >= 0 {
						owner = -1
						break
					}
					owner = j
				}
			}
			if owner < 0 {
				continue
			}
			if rows[owner].Tag == tag {
				return seq, true
			}
			rows, seqs, found = slices.Delete(rows, owner, owner+1), slices.Delete(seqs, i, i+1), true
			break
		}
		if !found {
			return 0, false
		}
	}
}

// turnScan 从投递的那条消息往后逐条读，得出它所在回合的结局。
type turnScan struct {
	end     *yieldInfo // 回合最近一次结束；之后又接着跑时清掉
	endID   string     // end 对应的 assistant 条目
	said    transcript.AnswerTracker
	text    string // 最近一段有正文的，一段说完的也没有时用它
	hasText bool
	// crashed：回合中途崩溃过，还没看到续跑；restarted：之后换过进程，新来的插话不可能属于它。
	crashed, restarted bool
}

// custom 读一条 custom / custom_message 条目；返回真表示它已经属于下一个回合。
func (c *turnScan) custom(e db.ListEntryCustomsRow) (next bool) {
	switch {
	case e.FromUser != 0:
		return e.Steering == 0 || c.end != nil || c.restarted
	case e.CustomType == transcript.AgentCrashCustomType:
		c.crashed = true
	case e.CustomType == sessionExitType, e.CustomType == sessionActivationType:
		c.restarted = true
	}
	return false
}

// message 读一条 message 条目；返回真表示它已经属于下一个回合。
func (c *turnScan) message(e transcript.Entry) (next bool) {
	m, ok := transcript.ParseMessage(e)
	switch {
	case !ok:
	case m.Role == "user" && c.crashed && (strings.HasPrefix(m.Text, crashResumeHead) || strings.HasPrefix(m.Text, RecoveryHead)):
		c.end, c.crashed, c.restarted = nil, false, false
	case m.Role == "user" && !m.Synthetic:
		return !m.Steering || c.end != nil || c.restarted
	case m.Role == "assistant":
		if strings.TrimSpace(m.Text) != "" {
			c.text, c.hasText = m.Text, true
		}
		c.said.AddEntry(e)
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
		if answers := c.said.Answers(); len(answers) > 0 {
			y.setAnswers(answers)
		} else if c.hasText {
			y.text = truncText(c.text, MaxTurnTextRunes)
		}
		c.end, c.endID = &y, e.EntryID
	}
	return false
}

// branchEntries 是活动分支上的一段条目：message 与 custom，正文按页读。
type branchEntries struct {
	threadID string
	q        *db.Queries
	seqs     []int64
	customs  map[int64]db.ListEntryCustomsRow
}

func (s *Service) branchAfter(ctx context.Context, row db.Thread, after int64, failure *db.ThreadRecovery) (*branchEntries, error) {
	links, err := s.st.MainBranchLinks(ctx, row.ID, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	b := &branchEntries{threadID: row.ID, q: s.st.Reader(), customs: map[int64]db.ListEntryCustomsRow{}}
	var customs []int64
	if failure != nil {
		// 主人接手后可能已经换了分支；沿失败条目在原文件里的父链找投递。
		row.LeafEntryID = &failure.EntryID
	}
	b.seqs = transcript.BranchSeqs(links, row.LeafEntryID, func(e *transcript.Entry) bool {
		if e.Seq <= after || failure != nil && e.File != failure.File {
			return false
		}
		if e.Type == "custom" || e.Type == "custom_message" {
			customs = append(customs, e.Seq)
			return true
		}
		return e.Type == "message"
	})
	for part := range slices.Chunk(customs, recoverPage) {
		list, err := b.q.ListEntryCustoms(ctx, db.ListEntryCustomsParams{ThreadID: row.ID, Seqs: part})
		if err != nil {
			return nil, err
		}
		for _, r := range list {
			b.customs[r.Seq] = r
		}
	}
	return b, nil
}

// each 从 seqs 的第 from 项起按顺序交出条目（custom 不为空时是 custom 条目），fn 返回真即停。
func (b *branchEntries) each(ctx context.Context, from int, fn func(e transcript.Entry, custom *db.ListEntryCustomsRow) (stop bool)) error {
	for part := range slices.Chunk(b.seqs[from:], recoverPage) {
		var msgs []int64
		for _, seq := range part {
			if _, custom := b.customs[seq]; !custom {
				msgs = append(msgs, seq)
			}
		}
		bySeq := make(map[int64]transcript.Entry, len(msgs))
		if len(msgs) > 0 {
			list, err := b.q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: b.threadID, Seqs: msgs})
			if err != nil {
				return err
			}
			for _, e := range list {
				bySeq[e.Seq] = transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, ParentID: e.ParentID, Type: e.Type, TS: e.Ts, Payload: e.Payload}
			}
		}
		for _, seq := range part {
			if c, custom := b.customs[seq]; custom {
				if fn(transcript.Entry{Seq: seq}, &c) {
					return nil
				}
			} else if e, ok := bySeq[seq]; ok && fn(e, nil) {
				return nil
			}
		}
	}
	return nil
}

// RecoveredOutcomeMatch 从会话记录里找带标签 tag 的投递所在回合的结局（控制面重启过，或没看到它怎么结束的）。tag 没有写出记录时
// （升级之前写出的）改按正文认：match 为真、时间不早于 since（毫秒）的 user 消息恰有一条才算，有几条就分不清是哪一条。
//
// ok 为真时 ev 是定论：回合结束的状态与正文；确定没有执行的是 TurnError；下一个回合已经开始却没有结束记录的是 TurnUnknown（中途崩溃
// 又没有续跑的是 TurnError / agent_crashed）。ok 为假表示还没有定论（消息还没出现、分不清是哪一条、回合没结束、条目还没入库），ev 是此后
// 一直没有新条目时该给出的结局。两种情况都不带别的回合的正文与状态。HasText 恒为真：没有正文就是没有，调用方不必再去读库。
// err 不为空表示没查成，不说明那个回合怎么了：调用方要留着以后再查。
func (s *Service) RecoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(text string) bool, since int64) (ev TurnEvent, ok bool, err error) {
	return s.recoveredOutcomeMatch(ctx, threadID, tag, match, since, nil)
}

// RecoveryFailureMatches 只认能由写出记录唯一定位到本次失败回合的标签，不按收件方或时间推断。
func (s *Service) RecoveryFailureMatches(ctx context.Context, rec *db.ThreadRecovery, tag string) (bool, error) {
	ev, ok, err := s.recoveredOutcomeMatch(ctx, rec.ThreadID, tag, nil, 0, rec)
	return ok && !ev.NotRun && ev.Status == TurnError, err
}

func (s *Service) recoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(text string) bool, since int64, failure *db.ThreadRecovery) (ev TurnEvent, ok bool, err error) {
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
		after = rows[0].Anchor
		if own := rows[slices.IndexFunc(rows, func(r db.TaggedInput) bool { return r.Tag == tag })]; own.Failed != nil {
			return TurnEvent{ThreadID: threadID, Status: TurnError, Error: *own.Failed, HasText: true, NotRun: true}, true, nil
		}
	} else if failure != nil {
		return unknown, false, nil
	} else if n, err := rq.CountWaitingTaggedSends(ctx, db.CountWaitingTaggedSendsParams{ThreadID: threadID, Tag: tag}); err != nil {
		return TurnEvent{}, false, err
	} else if n > 0 {
		return unknown, false, nil // 还排着，没写给 agent
	}
	branch, err := s.branchAfter(ctx, row, after, failure)
	if err != nil {
		return TurnEvent{}, false, err
	}

	var found []int64
	err = branch.each(ctx, 0, func(e transcript.Entry, custom *db.ListEntryCustomsRow) bool {
		if custom != nil {
			return false
		}
		if len(rows) > 0 {
			if slices.Contains(userTextShas(e.Payload), rows[0].Sha) {
				found = append(found, e.Seq)
			}
			return len(rows) == 1 && len(found) > 0
		}
		if m, ok := transcript.ParseMessage(e); ok && m.Role == "user" && entryTime(e) >= since && match(m.Text) {
			found = append(found, e.Seq)
		}
		return len(found) > 1
	})
	if err != nil {
		return TurnEvent{}, false, err
	}
	var at int64
	switch {
	case len(rows) > 0:
		if at, ok = claimInput(rows, tag, found); !ok {
			return unknown, false, nil
		}
	case len(found) != 1:
		return unknown, len(found) > 1, nil
	default:
		at = found[0]
	}

	var scan turnScan
	next := false // 下一个回合已经开始
	err = branch.each(ctx, slices.Index(branch.seqs, at)+1, func(e transcript.Entry, custom *db.ListEntryCustomsRow) bool {
		if custom != nil {
			next = scan.custom(*custom)
		} else {
			next = scan.message(e)
		}
		return next
	})
	switch {
	case err != nil:
		return TurnEvent{}, false, err
	case failure != nil && (scan.end == nil || scan.end.status != TurnError || scan.endID != failure.EntryID):
		return unknown, false, nil
	case scan.end != nil && !(scan.crashed && scan.end.status == TurnAborted):
		return TurnEvent{ThreadID: threadID, Status: scan.end.status, Error: scan.end.err, Text: scan.end.text, Replies: scan.end.replies, HasText: true}, true, nil
	case scan.crashed: // 续跑可能还没投出来
		return TurnEvent{ThreadID: threadID, Status: TurnError, Error: crashErrorReason, HasText: true}, next, nil
	}
	return unknown, next, nil
}
