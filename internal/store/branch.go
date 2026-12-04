package store

import (
	"context"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MainBranchLinks 返回线程 seq ≤ until 的主会话条目链路（Seq / File / EntryID / ParentID / Type，按 seq 升序），
// 供 transcript.ActiveBranch 定活动分支。正文只读各主会话文件的末条：末条写在活动分支之外（迟到的 model_usage）时，
// ActiveBranch 按它的 activeLeafId 定该文件的叶子，与 Web 的 branchPath 一致。
func (s *Store) MainBranchLinks(ctx context.Context, threadID string, until int64) ([]transcript.Entry, error) {
	rows, err := s.Q.ListMainEntryLinks(ctx, db.ListMainEntryLinksParams{ThreadID: threadID, UntilSeq: until})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	links := make([]transcript.Entry, len(rows))
	for i, r := range rows {
		links[i] = transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type}
	}
	tailSeqs := transcript.FileTailSeqs(links)
	if len(tailSeqs) == 0 {
		return links, nil
	}
	tails, err := s.Q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: tailSeqs})
	if err != nil {
		return nil, err
	}
	payloads := make(map[int64][]byte, len(tails))
	for _, t := range tails {
		payloads[t.Seq] = t.Payload
	}
	for i := range links {
		if p, ok := payloads[links[i].Seq]; ok {
			links[i].Payload = p
		}
	}
	return links, nil
}
