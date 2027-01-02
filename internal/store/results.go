package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 只认已记好的结论。收集中的行既不能展示，也不能当成没有记录而回退。
const publicResult = `r.changes_state IN ('ready','none','pending')`

const listThreadResultsSQL = `SELECT r.thread_id, r.outcome, r.finished_at, r.excerpt, r.changes_state='pending', r.changes
FROM threads t INDEXED BY threads_result_inbox CROSS JOIN thread_results r ON r.thread_id=t.id
WHERE t.kind='work' AND t.hidden=0 AND t.bot_only=0 AND t.archived_at IS NULL
  AND t.state='idle' AND t.unread=1 AND r.active_from IS NULL AND ` + publicResult + `
  AND NOT EXISTS (SELECT 1 FROM entry_cursors c WHERE c.thread_id=t.id AND c.state=2 AND instr(c.file,'/')=0)
ORDER BY r.finished_at DESC, r.thread_id LIMIT 500`

// ResultSummary 是列表用的结论摘要，不含文件和会话正文。
type ResultSummary struct {
	ThreadID, Outcome string
	FinishedAt        int64
	Excerpt           string
	ChangesPending    bool
	Changes           []byte
}

// ListThreadResults 一次读出未读工作线程最近做完的事。
func (s *Store) ListThreadResults(ctx context.Context) ([]ResultSummary, error) {
	rows, err := s.ReadDB.QueryContext(ctx, listThreadResultsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ResultSummary
	for rows.Next() {
		var r ResultSummary
		if err := rows.Scan(&r.ThreadID, &r.Outcome, &r.FinishedAt, &r.Excerpt, &r.ChangesPending, &r.Changes); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResultDetail 是一次活动的结论和改动；现取的答复没有结束时间。
type ResultDetail struct {
	Outcome          string
	FinishedAt       *int64
	Replies          []transcript.Answer
	ChangesPending   bool
	Changes, Files   []byte
	FromTurn, ToTurn *string
}

// GetThreadResult 在同一个读快照里取记录、叶子和正文，避免切换分支后串到别的答复。
func (s *Store) GetThreadResult(ctx context.Context, id string) (ResultDetail, error) {
	tx, err := s.ReadDB.BeginTx(ctx, nil)
	if err != nil {
		return ResultDetail{}, err
	}
	defer tx.Rollback()
	var r ResultDetail
	var leaf *string
	var from, end int64
	err = tx.QueryRowContext(ctx, `SELECT t.leaf_entry_id, coalesce(r.outcome,'completed'), r.finished_at,
		coalesce(r.from_seq,0), coalesce(r.end_seq,0), r.from_turn, r.to_turn,
		r.changes_state IS 'pending', r.changes, r.files
		FROM threads t LEFT JOIN thread_results r ON t.id=r.thread_id
		WHERE t.id=? AND t.kind='work' AND t.hidden=0 AND
		NOT EXISTS (SELECT 1 FROM entry_cursors c WHERE c.thread_id=t.id AND c.state=2 AND instr(c.file,'/')=0) AND
		(`+publicResult+` OR (r.thread_id IS NULL AND t.state='idle'))`, id).Scan(
		&leaf, &r.Outcome, &r.FinishedAt, &from, &end, &r.FromTurn, &r.ToTurn, &r.ChangesPending, &r.Changes, &r.Files)
	if err != nil {
		return ResultDetail{}, err
	}
	q := db.New(tx)
	if r.FinishedAt != nil {
		a, err := ReadActivity(ctx, q, id, from, end, leaf)
		if err != nil {
			return ResultDetail{}, err
		}
		r.Replies = a.Replies
	} else {
		// 与 LastAnswers 一样，只取末轮；这里不能离开当前读事务。
		links, err := MainBranchLinks(ctx, q, id, math.MaxInt64)
		if err != nil {
			return ResultDetail{}, err
		}
		r.Replies, err = LastAnswersOn(ctx, q, id, transcript.ActiveBranch(links, leaf), transcript.LastTurn{ThisTurn: true})
		if err != nil {
			return ResultDetail{}, err
		}
	}
	r.Replies = slices.DeleteFunc(r.Replies, func(a transcript.Answer) bool { return transcript.Silent(a.Text) })
	if r.FinishedAt == nil && len(r.Replies) == 0 {
		return ResultDetail{}, sql.ErrNoRows
	}
	return r, nil
}

// Activity 保留静默原文供重启判断。LastUserSeq 指末轮首条 user，LastUserID 指末条 user。
type Activity struct {
	Replies           []transcript.Answer
	FromTurn, ToTurn  string
	Aborted           bool
	LastUserSeq       int64
	LastUserID        string
	LastAssistantID   string
	LastAssistantText string
	LastFinished      bool // 最后一条消息是说完的答复，而非报错、过程消息或新的输入
}

// ReadActivity 在当前分支上只读 (fromSeq, endSeq] 的答复。叶子可能在 endSeq 之后，必须先选分支再截范围。
func ReadActivity(ctx context.Context, q *db.Queries, threadID string, fromSeq, endSeq int64, leaf *string) (Activity, error) {
	if fromSeq >= endSeq {
		return Activity{}, nil
	}
	seqs, err := activitySeqs(ctx, q, threadID, fromSeq, endSeq, leaf)
	if err != nil {
		return Activity{}, err
	}
	var a activityReader
	for batch := range slices.Chunk(seqs, 64) {
		rows, err := q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: batch})
		if err != nil {
			return Activity{}, err
		}
		// 只有多个会话文件拼接后顺序错开时，才需要恢复分支顺序。
		if !slices.IsSorted(batch) {
			order := make(map[int64]int, len(batch))
			for i, seq := range batch {
				order[seq] = i
			}
			slices.SortFunc(rows, func(x, y db.Entry) int { return order[x.Seq] - order[y.Seq] })
		}
		for i := range rows {
			r := &rows[i]
			a.add(transcript.Entry{Seq: r.Seq, EntryID: r.EntryID, Type: r.Type, Payload: r.Payload})
		}
	}
	a.flush()
	if a.uncertain {
		a.FromTurn, a.ToTurn = "", ""
	}
	return a.Activity, nil
}

func activitySeqs(ctx context.Context, q *db.Queries, threadID string, from, end int64, leaf *string) ([]int64, error) {
	keep := func(e *transcript.Entry) bool {
		return e.Seq > from && e.Seq <= end && (e.Type == "message" || e.Type == "custom_message" || e.Type == "reset_boundary")
	}
	full := func() ([]int64, error) {
		links, err := MainBranchLinks(ctx, q, threadID, math.MaxInt64)
		if err != nil {
			return nil, err
		}
		return transcript.BranchSeqs(links, leaf, keep), nil
	}
	if from <= 0 || leaf == nil || *leaf == "" {
		return full()
	}
	// 常见的追加只查起点以后的链路，不能在 end 截断：明确的叶子可能更晚才出现。
	rows, err := q.ListOwnerMemoryEntryHeads(ctx, db.ListOwnerMemoryEntryHeadsParams{ThreadID: threadID, AfterSeq: from, Lim: -1})
	if err != nil {
		return nil, err
	}
	links := make([]transcript.Entry, 0, len(rows))
	candidates := 0
	found := false
	for _, r := range rows {
		if found && r.Seq > end {
			break
		}
		if !transcript.IsMainFile(r.File) || strings.HasPrefix(r.EntryID, "__") {
			continue
		}
		if len(links) > 0 && r.File != links[0].File {
			// 多文件的拼接顺序由各自的首条决定，不能以窗口内首次出现为准。
			return full()
		}
		e := transcript.Entry{Seq: r.Seq, File: r.File, EntryID: r.EntryID, ParentID: r.ParentID, Type: r.Type}
		links = append(links, e)
		if keep(&e) {
			candidates++
		}
		found = found || r.EntryID == *leaf
	}
	if candidates == 0 {
		return nil, nil
	}
	if found {
		// 窗口内所有候选都已沿叶子找到，继续向前即使绕回窗口也不会再增加消息。
		// 否则不能假定父条目一定先入库；范围外的旧条目可能指回其中一条。
		if seqs := transcript.BranchSeqs(links, leaf, keep); len(seqs) == candidates {
			return seqs, nil
		}
	}
	return full()
}

type activityReader struct {
	Activity
	tracker                      transcript.AnswerTracker
	consecutive, uncertain, said bool
}

func (a *activityReader) flush() {
	// AnswerTracker 在没有说完的答复时会回退到过程消息，这里不能拿它作结论。
	if a.said {
		a.Replies = append(a.Replies, a.tracker.Answers()...)
	}
	a.tracker.NextTurn()
	a.said = false
}

func (a *activityReader) add(e transcript.Entry) {
	// 只读消息头，避免把工具返回的大段内容解成文本。
	var h struct {
		Message struct {
			Role string `json:"role"`
		} `json:"message"`
		CustomType  string `json:"customType"`
		Attribution string `json:"attribution"`
	}
	if e.Type != "reset_boundary" && json.Unmarshal(e.Payload, &h) != nil {
		a.uncertain, a.LastFinished = true, false
		return
	}
	// 顾问的状态提示不唤醒模型，不能盖掉之前的答复。
	if e.Type != "custom_message" || h.CustomType != transcript.AdvisorStatusCustomType || h.Attribution == "user" {
		a.LastFinished = false
	}
	if e.Type == "reset_boundary" || e.Type == "custom_message" && h.CustomType == "skill-prompt" {
		a.flush()
		a.uncertain = a.uncertain || a.FromTurn != ""
		a.consecutive, a.LastUserSeq = false, 0
		return
	}
	if e.Type == "custom_message" {
		if h.Attribution == "user" {
			a.flush()
		}
		a.tracker.AddEntry(e)
		return
	}
	// 与 oryn-orb.ts 的 snapshotTurn 一致：只有助手与工具结果隔开连续的 user。
	switch h.Message.Role {
	case "user":
		a.LastUserID = e.EntryID
		if !a.consecutive {
			a.flush()
			if a.FromTurn == "" {
				a.FromTurn = e.EntryID
			}
			a.ToTurn, a.LastUserSeq, a.consecutive = e.EntryID, e.Seq, true
		}
		return
	case "assistant", "toolResult":
		a.consecutive = false
		if a.LastUserSeq == 0 {
			a.uncertain = true
		}
		if h.Message.Role == "toolResult" {
			return
		}
		m, _ := transcript.ParseMessage(e)
		a.LastAssistantID, a.LastAssistantText, a.Aborted = e.EntryID, m.Text, m.StopReason == "aborted"
		answer := transcript.IsAnswer(m)
		a.said = a.said || answer
		a.LastFinished = answer && m.StopReason != "error" && !m.IsError && len(m.ToolCalls) == 0
	}
	a.tracker.AddEntry(e)
}
