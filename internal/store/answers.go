package store

import (
	"context"
	"math"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// LastAnswers 返回线程活动分支上最后一轮说完的全部答复，按时间顺序。agent 回应了却没有正文时为空，不拿上一轮的顶替；还没回应时
// 是上一轮的。
func (s *Store) LastAnswers(ctx context.Context, threadID string) ([]transcript.Answer, error) {
	th, err := s.Reader().GetThread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	links, err := s.MainBranchLinks(ctx, threadID, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	return LastAnswersOn(ctx, s.Reader(), threadID, transcript.ActiveBranch(links, th.LeafEntryID), transcript.LastTurn{ThisTurn: true})
}

// LastAnswersOn 从活动分支的链路 links 末尾往回读，由 turn 决定读到哪里。
func LastAnswersOn(ctx context.Context, q *db.Queries, threadID string, links []transcript.Entry, turn transcript.LastTurn) ([]transcript.Answer, error) {
	const maxBatch = 64
	batch := 4
	seqs := make([]int64, 0, maxBatch)
	for len(links) > 0 {
		seqs = seqs[:0]
		for len(links) > 0 && len(seqs) < batch {
			n := len(links) - 1
			if t := links[n].Type; t == "message" || t == "custom_message" {
				seqs = append(seqs, links[n].Seq)
			}
			links = links[:n]
		}
		if len(seqs) == 0 {
			break
		}
		// 多个会话文件拼成的分支里 seq 不一定单调：按请求的顺序交出，不按 SQL 返回的顺序
		rows, err := q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: seqs})
		if err != nil {
			return nil, err
		}
		bySeq := make(map[int64]*db.Entry, len(rows))
		for i := range rows {
			bySeq[rows[i].Seq] = &rows[i]
		}
		done := slices.ContainsFunc(seqs, func(seq int64) bool {
			r := bySeq[seq]
			return r != nil && !turn.Back(transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, Type: r.Type, TS: r.Ts, Payload: r.Payload})
		})
		if done {
			break
		}
		batch = min(batch*4, maxBatch)
	}
	return turn.Answers(), nil
}

// RevisedAnswers 找出活动分支 links 上 agent 修订过的答复（transcript.ToolReviseAnswer）。没成立的修订不算。
func RevisedAnswers(ctx context.Context, q *db.Queries, threadID string, links []transcript.Entry) (transcript.Revised, error) {
	var until int64
	for _, e := range links {
		until = max(until, e.Seq)
	}
	seqs, err := q.ListEntrySeqsContaining(ctx, db.ListEntrySeqsContainingParams{
		ThreadID: threadID, UntilSeq: until, Needle: []byte(`"toolName":"` + transcript.ToolReviseAnswer + `"`),
	})
	if err != nil || len(seqs) == 0 {
		return nil, err
	}
	out := transcript.Revised{}
	for i, e := range links {
		if e.Type != "message" || !slices.Contains(seqs, e.Seq) {
			continue
		}
		answers, err := LastAnswersOn(ctx, q, threadID, links[:i+1], transcript.LastTurn{ThisTurn: true})
		if err != nil {
			return nil, err
		}
		for _, a := range answers {
			if a.Version < 2 {
				continue
			}
			out[a.Seq] = a.Text
			for _, seq := range a.Merged {
				out[seq] = ""
			}
		}
	}
	return out, nil
}
