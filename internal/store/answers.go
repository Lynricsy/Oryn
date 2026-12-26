package store

import (
	"context"
	"math"
	"slices"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// LastAnswers 返回线程活动分支上最后有正文的一轮里说完的全部答复，按时间顺序；没有则为空。
func (s *Store) LastAnswers(ctx context.Context, threadID string) ([]transcript.Answer, error) {
	th, err := s.Reader().GetThread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	links, err := s.MainBranchLinks(ctx, threadID, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	return s.LastAnswersOn(ctx, threadID, transcript.ActiveBranch(links, th.LeafEntryID))
}

// LastAnswersOn 同 LastAnswers，活动分支的链路 links 由调用方给出。
func (s *Store) LastAnswersOn(ctx context.Context, threadID string, links []transcript.Entry) ([]transcript.Answer, error) {
	const maxBatch = 64
	var turn transcript.LastTurn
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
		rows, err := s.Reader().ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: seqs})
		if err != nil {
			return nil, err
		}
		bySeq := make(map[int64]*db.Entry, len(rows))
		for i := range rows {
			bySeq[rows[i].Seq] = &rows[i]
		}
		done := slices.ContainsFunc(seqs, func(seq int64) bool {
			r := bySeq[seq]
			return r != nil && !turn.Back(transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, Type: r.Type, Payload: r.Payload})
		})
		if done {
			break
		}
		batch = min(batch*4, maxBatch)
	}
	return turn.Answers(), nil
}
