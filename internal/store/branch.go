package store

import (
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// offBranchNowhere 是末条带 activeLeafId 但不指向任何条目（null 或非字符串）时交给 ActiveBranch 的最小 payload。
var offBranchNowhere = json.RawMessage(`{"activeLeafId":null}`)

// MainBranchLinks 返回线程 seq ≤ until 的主会话条目链路（Seq / File / EntryID / ParentID / Type，按 seq 升序），
// 供 transcript.ActiveBranch 定活动分支。不读任何正文进内存：各主会话文件末条的 activeLeafId 由 SQLite 就地取出，
// 写在活动分支之外的末条（迟到的 model_usage）带上只含 activeLeafId 的最小 payload，ActiveBranch 据此定该文件的叶子，
// 与 Web 的 branchPath 一致。
func (s *Store) MainBranchLinks(ctx context.Context, threadID string, until int64) ([]transcript.Entry, error) {
	return MainBranchLinks(ctx, s.Reader(), threadID, until)
}

// MainBranchLinks 同 Store.MainBranchLinks，经 q 读：在写事务里要看到本事务刚写的条目时用它。
func MainBranchLinks(ctx context.Context, q *db.Queries, threadID string, until int64) ([]transcript.Entry, error) {
	rows, err := q.ListMainEntryLinks(ctx, db.ListMainEntryLinksParams{ThreadID: threadID, UntilSeq: until})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	// 末条查询以分组结果驱动 CROSS JOIN，按 (thread_id, seq) 点查正文。普通 JOIN 可能被
	// SQLite 反向规划为逐条重算文件末尾，单个长会话也会退化成平方级扫描。
	tails, err := q.ListMainFileTailLeaves(ctx, db.ListMainFileTailLeavesParams{ThreadID: threadID, UntilSeq: until})
	if err != nil {
		return nil, err
	}
	off := map[int64]json.RawMessage{}
	for _, t := range tails {
		switch t.LeafKind {
		case "":
		case "text":
			p, err := json.Marshal(struct {
				ActiveLeafID string `json:"activeLeafId"`
			}{t.LeafID})
			if err != nil {
				return nil, err
			}
			off[t.Seq] = p
		default:
			off[t.Seq] = offBranchNowhere
		}
	}
	links := make([]transcript.Entry, len(rows))
	for i, r := range rows {
		links[i] = transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type, Payload: off[r.Seq]}
	}
	return links, nil
}
