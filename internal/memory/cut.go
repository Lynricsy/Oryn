package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 忘掉线程的分界。Core 每次自动写入都发整段会话，忘掉之后只要再说一句，旧对话就会整段写回来；所以忘掉时记下分界，之后只写新内容。
//
// 分界不比较时钟（agent 环境与控制面的时钟可能不一致），只看次序：分界之后才受理、并且控制面亲眼看到 agent 读到的第一条消息，
// 它之前会话里的全部内容都是旧的，不管有没有同步过来。认不出来时一律不写：只会少写，不会写回旧内容。
//   - 整段会话：从那条消息起裁剪，写进新名字的 document；旧 document 不动（升级时统一设的分界不能连累已有的记忆）。
//   - `retain` 写的单条事实：id 由工具调用的 id 派生，据此找到是哪次调用、在不在那条消息之后。

// 分界的范围。
const (
	CutAgent = "agent" // 项目记忆（经网关写入）
	CutOwner = "owner" // 助手记忆（orynd 自己扫描会话）
)

const (
	// factPrefix 是 Core 给 `retain` 事实的 document id 前缀。
	factPrefix  = "omp-retain-"
	cutSyncStep = 250 * time.Millisecond
	// maxCommandIndex、maxFactIndex 是对应事实时试的范围：一次 bash 里的第几条命令、一次调用里的第几条事实。
	maxCommandIndex = 32
	maxFactIndex    = 16
)

// cutSyncWait 是等会话条目同步过来的上限：条目与写入请求走不同的连接，可能晚到片刻。变量只为测试缩短。
var cutSyncWait = 5 * time.Second

// errCutPending 表示新消息已经受理，但还没确认被读到：请求稍后重试。
var errCutPending = errors.New("新消息还没确认被读到")

// threadLocks 让写入与忘掉互斥：忘掉时已经通过检查的写入先转发完，随后的删除才看得到它。
type threadLocks struct{ m sync.Map }

func (l *threadLocks) of(threadID string) *sync.RWMutex {
	v, _ := l.m.LoadOrStore(threadID, new(sync.RWMutex))
	return v.(*sync.RWMutex)
}

// Cut 给线程设分界（已有的往后移）。之后的写入只含新内容，见包内说明。
func Cut(ctx context.Context, q *db.Queries, threadID, scope, by string, now time.Time) error {
	if err := q.DeleteMemoryCut(ctx, db.DeleteMemoryCutParams{ThreadID: threadID, Scope: scope}); err != nil {
		return err
	}
	return q.InsertMemoryCut(ctx, db.InsertMemoryCutParams{
		ID: ids.New("mct"), ThreadID: threadID, Scope: scope, By: by, CreatedAt: now.Unix(),
	})
}

// cut 设项目记忆的分界，并在同一事务里做 extra；与该线程正在转发的写入互斥。
func (s *Service) cut(ctx context.Context, threadID string, extra func(q *db.Queries) error) error {
	lock := s.threads.of(threadID)
	lock.Lock()
	defer lock.Unlock()
	return s.cfg.Tx(ctx, func(q *db.Queries) error {
		if err := Cut(ctx, q, threadID, CutAgent, "owner", s.cfg.Now()); err != nil {
			return err
		}
		if extra == nil {
			return nil
		}
		return extra(q)
	})
}

// CutOwner 设助手记忆的分界；助手记忆自己的写入与忘掉由它自己互斥。
func (s *Service) CutOwner(ctx context.Context, threadID string) error {
	return s.cfg.Tx(ctx, func(q *db.Queries) error { return Cut(ctx, q, threadID, CutOwner, "owner", s.cfg.Now()) })
}

// cutThread 记下忘掉线程这件事，返回要删的 document。它们同时进重试队列：删到一半重启也会接着删，删完之前出口不放行。
// 它提议的、还没批准的全局候选一并删掉。复制出去、还没有自己记忆的线程带着同样的旧内容，一起设分界。
func (s *Service) cutThread(ctx context.Context, threadID string) (docs []db.MemoryDocument, err error) {
	err = s.cut(ctx, threadID, func(q *db.Queries) error {
		if docs, err = q.ListMemoryDocumentsByThread(ctx, &threadID); err != nil {
			return err
		}
		now, msg := s.cfg.Now(), errToDelete.Error()
		for _, d := range docs {
			if err := q.InsertMemoryTombstone(ctx, db.InsertMemoryTombstoneParams{
				DocumentID: d.DocumentID, ProjectID: d.ProjectID, NextAttemptAt: now.Add(tombstoneInterval).Unix(),
				LastError: &msg, CreatedAt: now.Unix(), Bank: BankID,
			}); err != nil {
				return err
			}
		}
		if err := q.DeleteMemoryCandidatesByThread(ctx, &threadID); err != nil {
			return err
		}
		forks, err := q.ListMemoryForks(ctx, &threadID)
		if err != nil {
			return err
		}
		for _, f := range forks {
			if f.Docs > 0 {
				continue
			}
			if err := Cut(ctx, q, f.ID, CutAgent, "fork", now); err != nil {
				return err
			}
		}
		return nil
	})
	return docs, err
}

// CopyCut 让复制出来的线程沿用原线程的分界：它的会话里带着同样的旧内容。
func CopyCut(ctx context.Context, q *db.Queries, source, fork string) error {
	id := ids.New("mct")
	if err := q.CopyMemoryCut(ctx, db.CopyMemoryCutParams{ID: id, Fork: fork, Source: source}); err != nil {
		return err
	}
	return q.CopyMemoryCutOpens(ctx, db.CopyMemoryCutOpensParams{ID: id, Source: source})
}

// CutState 是线程的分界现在到哪一步。
type CutState struct {
	cut   db.MemoryCut
	opens []db.MemoryCutOpen // 已认出会话条目的，按次序
	// waiting 表示有读到了、但条目还没同步过来的消息。
	waiting bool
}

// CutOf 读线程的分界；没有分界时返回 nil。
func CutOf(ctx context.Context, q *db.Queries, threadID, scope string) (*CutState, error) {
	cut, err := q.GetMemoryCut(ctx, db.GetMemoryCutParams{ThreadID: threadID, Scope: scope})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st := &CutState{cut: cut}
	rows, err := q.ListMemoryCutOpens(ctx, cut.ID)
	if err != nil {
		return nil, err
	}
	for _, o := range rows {
		if o.Seq == 0 {
			e, err := q.FindMemoryCutEntry(ctx, db.FindMemoryCutEntryParams{ThreadID: threadID, Anchor: o.Anchor, MsgAt: o.MsgAt})
			if errors.Is(err, sql.ErrNoRows) {
				st.waiting = true
				continue
			}
			if err != nil {
				return nil, err
			}
			o.Seq, o.At = e.Seq, e.Ts
			if err := q.ResolveMemoryCutOpen(ctx, db.ResolveMemoryCutOpenParams{CutID: cut.ID, MsgAt: o.MsgAt, Seq: o.Seq, At: o.At}); err != nil {
				return nil, err
			}
		}
		st.opens = append(st.opens, o)
	}
	return st, nil
}

// OpenSeq 是分界之后第一条消息的条目序号；还没有时为 0。
func (c *CutState) OpenSeq() int64 {
	var seq int64
	for _, o := range c.opens {
		if seq == 0 || o.Seq < seq {
			seq = o.Seq
		}
	}
	return seq
}

// trim 裁掉整段会话里分界之前的部分；ok 为假表示会话里没有分界之后的消息。
func (c *CutState) trim(transcript string) (string, bool) {
	const head = "[role: user]\n[timestamp: "
	at := map[int64]int{} // 主人消息的时间 → 它在文本里的位置；时间相同时取靠后的
	for i := 0; ; {
		j := strings.Index(transcript[i:], head)
		if j < 0 {
			break
		}
		j += i
		i = j + len(head)
		if j > 0 && transcript[j-1] != '\n' {
			continue
		}
		end := strings.IndexByte(transcript[i:], ']')
		if end < 0 {
			break
		}
		if t, err := time.Parse(time.RFC3339, transcript[i:i+end]); err == nil {
			at[t.UnixMilli()] = j
		}
	}
	from := -1
	for _, o := range c.opens {
		if j, ok := at[o.At]; ok && (from < 0 || j < from) {
			from = j
		}
	}
	if from < 0 {
		return "", false
	}
	return transcript[from:], true
}

// calls 列出分界之后的会话里可能写事实的工具调用：id → 各次的参数文字（有的供应商会重复使用 id）。
func (c *CutState) calls(ctx context.Context, q *db.Queries) (map[string]string, error) {
	var first db.MemoryCutOpen
	for _, o := range c.opens {
		if first.Seq == 0 || o.Seq < first.Seq {
			first = o
		}
	}
	if first.Seq == 0 {
		return nil, nil
	}
	rows, err := q.ListMemoryToolCalls(ctx, db.ListMemoryToolCallsParams{ThreadID: c.cut.ThreadID, Seq: first.Seq, At: &first.At})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, raw := range rows {
		var e struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		var blocks []struct {
			Type string          `json:"type"`
			ID   string          `json:"id"`
			Args json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(raw, &e) != nil || json.Unmarshal(e.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b.Type == "toolCall" && b.ID != "" {
				out[b.ID] += plainLetters(string(b.Args)) + "\n"
			}
		}
	}
	return out, nil
}

// escapes 去掉 JSON 与命令行里常见的转义，这样嵌在命令里的 JSON 也能与原文比对。
var escapes = regexp.MustCompile(`\\+(u[0-9a-fA-F]{4}|[nrtbf])?`)

func plainLetters(s string) string { return letters(escapes.ReplaceAllString(s, " ")) }

// isNew 报告事实 it（id 为 docID）是不是分界之后的工具调用写的。
func (c *CutState) isNew(ctx context.Context, q *db.Queries, calls map[string]string, docID string, it map[string]json.RawMessage) (bool, error) {
	call := factFrom(calls, docID, it)
	if call == "" {
		return false, nil
	}
	id, _ := json.Marshal(call)
	before, err := q.MemoryToolCallBefore(ctx, db.MemoryToolCallBeforeParams{ThreadID: c.cut.ThreadID, Seq: c.OpenSeq(), Call: string(id)})
	if err != nil || !before {
		return err == nil && !before, err
	}
	// 分界之前也用过这个 id：光凭 id 分不出是哪次，还要原文就在新的那次参数里
	var content string
	_ = json.Unmarshal(it["content"], &content)
	return strings.Contains(calls[call], letters(content)), nil
}

// factFrom 找出事实 it（id 为 docID）是 calls 里哪次调用写的，返回它的 id；都不是时为空。算法见 Core 的 hindsight/outbox.ts。
func factFrom(calls map[string]string, docID string, it map[string]json.RawMessage) string {
	var meta struct {
		SessionID string `json:"session_id"`
	}
	var content, cctx string
	if json.Unmarshal(it["metadata"], &meta) != nil || json.Unmarshal(it["content"], &content) != nil {
		return ""
	}
	if raw := it["context"]; len(raw) > 0 && json.Unmarshal(raw, &cctx) != nil {
		return ""
	}
	session := jsString(meta.SessionID)
	var tails [][]byte
	for i := range maxFactIndex {
		for _, scope := range []string{"project", "global"} {
			tails = append(tails, bytes.Join([][]byte{jsString(i), jsString(scope), jsString(cctx), jsString(content)}, []byte(",")))
		}
	}
	match := func(call string) bool {
		head := bytes.Join([][]byte{[]byte("[" + string(session)), jsString(call), nil}, []byte(","))
		for _, tail := range tails {
			h := sha256.New()
			h.Write(head)
			h.Write(tail)
			h.Write([]byte("]"))
			if factPrefix+hex.EncodeToString(h.Sum(nil))[:32] == docID {
				return true
			}
		}
		return false
	}
	for call := range calls {
		if match(call) { // 直接调用工具
			return call
		}
		for i := range maxCommandIndex { // 在 bash 里当命令调用
			if match(call + ":cmd:" + string(jsString(i))) {
				return call
			}
		}
	}
	return ""
}

// jsString 按 JSON.stringify 的写法编码。
func jsString(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	out := bytes.TrimSpace(b.Bytes())
	out = bytes.ReplaceAll(out, []byte(`\u2028`), []byte("\u2028"))
	return bytes.ReplaceAll(out, []byte(`\u2029`), []byte("\u2029"))
}

// applyCut 按线程的分界处理一批写入，返回可以写的；没有分界时原样返回。返回 errCutPending 时整批稍后重试。
func (s *Service) applyCut(ctx context.Context, threadID string, items []map[string]json.RawMessage) ([]map[string]json.RawMessage, error) {
	deadline := time.Now().Add(cutSyncWait)
	for {
		out, retry, err := s.cutItems(ctx, threadID, items)
		if err != nil || !retry {
			return out, err
		}
		if time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(cutSyncStep):
		}
	}
	// 条目一直没到：新消息已受理或读到、会话里却还认不出，要重试；此外对应不上的事实丢掉，不连累同一批里的其他内容
	c, err := CutOf(ctx, s.cfg.Q, threadID, CutAgent)
	if err != nil {
		return nil, err
	}
	if c != nil && len(c.opens) == 0 {
		pending, err := s.cfg.Q.MemoryCutPending(ctx, c.cut.ID)
		if err != nil {
			return nil, err
		}
		if pending || c.waiting {
			return nil, errCutPending
		}
	}
	out, _, err := s.cutItems(ctx, threadID, items)
	return out, err
}

// cutItems 是 applyCut 的一次尝试；retry 表示有内容要等会话条目同步过来才能判断。
func (s *Service) cutItems(ctx context.Context, threadID string, items []map[string]json.RawMessage) (out []map[string]json.RawMessage, retry bool, err error) {
	kept := items[:0:0]
	for _, it := range items { // 主人单独删掉的不写回来
		docID, _ := optString(it["document_id"])
		gone := false
		if strings.HasPrefix(docID, factPrefix) {
			if gone, err = s.cfg.Q.IsMemoryFactDeleted(ctx, docID); err != nil {
				return nil, false, err
			}
		}
		if !gone {
			kept = append(kept, it)
		}
	}
	items = kept
	c, err := CutOf(ctx, s.cfg.Q, threadID, CutAgent)
	if err != nil || c == nil {
		return items, false, err
	}
	calls, err := c.calls(ctx, s.cfg.Q)
	if err != nil {
		return nil, false, err
	}
	for _, it := range items {
		docID, _ := optString(it["document_id"])
		if strings.HasPrefix(docID, factPrefix) {
			fresh, err := c.isNew(ctx, s.cfg.Q, calls, docID, it)
			if err != nil {
				return nil, false, err
			}
			if fresh {
				out = append(out, it)
			} else {
				retry = retry || len(c.opens) > 0 || c.waiting
			}
			continue
		}
		var content string
		if json.Unmarshal(it["content"], &content) != nil {
			continue
		}
		text, ok := c.trim(content)
		if !ok {
			pending, err := s.cfg.Q.MemoryCutPending(ctx, c.cut.ID)
			if err != nil {
				return nil, false, err
			}
			retry = retry || pending || c.waiting
			continue
		}
		next := make(map[string]json.RawMessage, len(it))
		for k, v := range it {
			next[k] = v
		}
		next["content"] = rawJSON(text)
		next["document_id"] = rawJSON(docID + "~" + c.cut.ID)
		out = append(out, next)
	}
	if dropped := len(items) - len(out); dropped > 0 && !retry {
		slog.Info("记忆网关：分界之前的内容不写", "thread", threadID, "items", dropped)
	}
	return out, retry, nil
}
