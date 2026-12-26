package memory_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// opsFake 是只有任务、整理设置与统计的假 Hindsight。
type opsFake struct {
	mu      sync.Mutex
	ops     []map[string]any // 含 id、task_type、status、task_payload、mental_model_id、next_retry_at
	auto    bool
	pending int
	broken  bool // 任务列表读不到
	noPatch bool // 设置改不了
	noDrop  bool // 任务删不掉
	refused int  // 因此没删成的次数
	log     []string
	// onDelete 在删 document 时调用。
	onDelete func()
	// onWrite 处理同步写入，返回应答的状态码。
	onWrite func(item map[string]any) int
}

func (f *opsFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.HasSuffix(r.URL.Path, "/memories") {
		w.WriteHeader(f.onWrite(body["items"].([]any)[0].(map[string]any)))
		_, _ = w.Write([]byte("{}"))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	rel, _ := strings.CutPrefix(r.URL.Path, "/v1/default/banks/oryn")
	id := strings.TrimSuffix(strings.TrimPrefix(rel, "/operations/"), "/delete")
	switch {
	case rel == "/operations":
		if f.broken {
			http.Error(w, "{}", http.StatusInternalServerError)
			return
		}
		out := []any{}
		for _, o := range f.ops {
			if o["status"] == r.URL.Query().Get("status") {
				out = append(out, o)
			}
		}
		writeJSONTo(w, 200, map[string]any{"total": len(out), "operations": out})
	case strings.HasPrefix(rel, "/operations/"):
		for i, o := range f.ops {
			if o["id"] != id {
				continue
			}
			if r.Method == http.MethodDelete {
				if f.noDrop {
					f.refused++
					http.Error(w, "{}", http.StatusInternalServerError)
					return
				}
				f.log = append(f.log, "drop "+id)
				if strings.HasSuffix(rel, "/delete") {
					f.ops = append(f.ops[:i:i], f.ops[i+1:]...)
				} else {
					o["status"] = "cancelled"
				}
			}
			writeJSONTo(w, 200, o)
			return
		}
		http.NotFound(w, r)
	case rel == "/config":
		if r.Method == http.MethodPatch {
			if f.noPatch {
				http.Error(w, "{}", http.StatusInternalServerError)
				return
			}
			f.auto, _ = body["updates"].(map[string]any)["enable_auto_consolidation"].(bool)
		}
		writeJSONTo(w, 200, map[string]any{"config": map[string]any{"enable_auto_consolidation": f.auto}})
	case rel == "/stats":
		writeJSONTo(w, 200, map[string]any{"pending_consolidation": f.pending})
	case rel == "/consolidate":
		b, _ := json.Marshal(body["observation_scopes"])
		f.log = append(f.log, "consolidate "+string(b))
		writeJSONTo(w, 200, map[string]any{"operation_id": "x"})
	case rel == "/mental-models":
		writeJSONTo(w, 200, map[string]any{"items": []any{}})
	case strings.HasPrefix(rel, "/mental-models/project-"):
		f.log = append(f.log, r.Method+" "+rel)
		if f.broken {
			http.Error(w, "{}", http.StatusInternalServerError)
			return
		}
		writeJSONTo(w, 200, map[string]any{"tags": []string{"project:prj_gone"}})
	case strings.HasPrefix(rel, "/mental-models/m-"):
		writeJSONTo(w, 200, map[string]any{"id": "m", "tags": []string{"project:prj_" + strings.TrimPrefix(rel, "/mental-models/m-")}})
	case strings.HasPrefix(rel, "/documents/"):
		if f.onDelete != nil {
			f.onDelete()
		}
		f.log = append(f.log, r.Method+" "+rel)
		writeJSONTo(w, 200, map[string]any{})
	default:
		http.NotFound(w, r)
	}
}

func (f *opsFake) set(ops ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = ops
}

func (f *opsFake) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.log
	f.log = nil
	return out
}

func op(id, typ, status string, payload map[string]any) map[string]any {
	return map[string]any{"id": id, "task_type": typ, "status": status, "task_payload": payload,
		"next_retry_at": "2100-01-01T00:00:00+00:00"}
}

func retainOp(id, project, status string, docs ...string) map[string]any {
	items := []any{}
	for _, d := range docs {
		items = append(items, map[string]any{"document_id": d, "tags": []string{"project:" + project}, "content": "写入 " + d + "，你好。",
			"context": "omp", "metadata": map[string]any{"session_id": "S"}})
	}
	return op(id, "retain", status, map[string]any{"contents": items})
}

// newProjectEnv 建三个项目：prj_on 开着，prj_off 关着，prj_arch 开着但已归档。
func newProjectEnv(t *testing.T) (*relayEnv, *opsFake) {
	t.Helper()
	e, f := newRelayEnv(t), &opsFake{auto: true}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	_, err := e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: true, HindsightURL: &srv.URL})
	require.NoError(t, err)
	for _, id := range []string{"prj_on", "prj_off", "prj_arch"} {
		require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: id, Name: id, CreatedAt: 1, UpdatedAt: 1}))
	}
	_, err = e.st.DB.Exec(`UPDATE projects SET archived_at = 1 WHERE id = 'prj_arch'`)
	require.NoError(t, err)
	_, err = e.svc.PutProject(ctx, "prj_off", false)
	require.NoError(t, err)
	return e, f
}

// extractHead 是 Hindsight 抽取请求里原文之前的部分，来自 retainOp 那样的任务（会话 S、上下文 omp）。
var extractHead = extractFrom("omp", "session_id: S")

// extractFrom 照 Hindsight 1.3.2 的 `_build_user_message` 拼原文之前的部分；meta 为空表示写入没带 metadata。
func extractFrom(context, meta string) string {
	if meta != "" {
		meta = "\nMetadata:\n  " + meta
	}
	return "Extract facts from the following chunk.\n\nChunk: 1/1\nEvent Date: Unknown\nContext: " + context + meta + "\n\nContent:\n"
}

// 出口按正在跑的任务判断：带着关闭、已删除项目内容的，或认不出的都推迟；别的照常。
func TestRelayHoldsClosedProjects(t *testing.T) {
	e, f := newProjectEnv(t)
	const retain, merge, model, embed = "retain/chat/completions", "consolidation/chat/completions", "mental_model/chat/completions", "embed/embeddings"
	send := func(path string) int {
		text := "你好"
		if path == retain {
			text = extractHead + text
		}
		body := map[string]any{"model": "x", "messages": []any{map[string]any{"role": "user", "content": text}}}
		if path == embed {
			body = map[string]any{"model": "x", "input": []string{"你好"}}
		}
		return e.post(t, path, "", e.token, body).Code
	}
	const ok, held = http.StatusOK, http.StatusTooManyRequests
	require.NoError(t, e.svc.SyncProjects(context.Background())) // 确认没有旧的多条任务
	scoped := func(tags ...string) map[string]any {
		s := []any{}
		for _, x := range tags {
			s = append(s, []string{x})
		}
		return op("c-"+strings.Join(tags, "-"), "consolidation", "processing", map[string]any{"observation_scopes": s})
	}
	refresh := func(p string) map[string]any {
		o := op("r-"+p, "refresh_mental_model", "processing", nil)
		o["mental_model_id"] = "m-" + p
		return o
	}
	for _, c := range []struct {
		name string
		ops  []map[string]any
		path string
		want int
	}{
		{"没有任务在跑", nil, embed, ok},
		{"开着的项目写入", []map[string]any{retainOp("1", "prj_on", "processing", "a")}, retain, ok},
		{"归档但开着", []map[string]any{retainOp("2", "prj_arch", "processing", "a")}, retain, ok},
		{"关闭的项目写入", []map[string]any{retainOp("3", "prj_off", "processing", "a")}, retain, held},
		{"关闭的项目写入时的嵌入", []map[string]any{retainOp("3", "prj_off", "processing", "a")}, embed, held},
		{"关闭的项目在写入，不牵连别的用途", []map[string]any{retainOp("3", "prj_off", "processing", "a")}, merge, ok},
		{"同时在跑，分不清", []map[string]any{retainOp("1", "prj_on", "processing", "a"), retainOp("3", "prj_off", "processing", "b")}, retain, held},
		{"已删除的项目", []map[string]any{retainOp("4", "prj_gone", "processing", "a")}, retain, held},
		{"没有标签", []map[string]any{op("5", "retain", "processing", map[string]any{"contents": []any{map[string]any{"document_id": "a"}}})}, retain, held},
		{"没有载荷", []map[string]any{op("6", "retain", "processing", nil)}, retain, held},
		{"整个 bank 的整理", []map[string]any{op("7", "consolidation", "processing", map[string]any{})}, merge, held},
		{"只含开着项目的整理", []map[string]any{scoped("oryn:global", "project:prj_on")}, merge, ok},
		{"含关闭项目的整理", []map[string]any{scoped("oryn:global", "project:prj_off")}, merge, held},
		{"开着项目的心智模型", []map[string]any{refresh("on")}, model, ok},
		{"关闭项目的心智模型", []map[string]any{refresh("off")}, model, held},
		{"不认识的任务", []map[string]any{op("8", "import_bank", "processing", nil)}, embed, held},
		{"不发模型请求的任务", []map[string]any{op("9", "graph_maintenance", "processing", nil)}, embed, ok},
	} {
		f.set(c.ops...)
		assert.Equal(t, c.want, send(c.path), c.name)
	}

	f.set()
	f.broken = true
	assert.Equal(t, held, send(retain), "读不到任务")
	_, err := e.svc.PutProject(context.Background(), "prj_off", true)
	require.NoError(t, err)
	assert.Equal(t, ok, send(retain), "没有项目关着时不依赖任务列表")
	_, err = e.st.DB.Exec(`DROP TABLE memory_projects`)
	require.NoError(t, err)
	assert.Equal(t, held, send(retain), "读不到项目开关")
}

// 升级前留下的多条任务从第一个请求起就拦住；它同批的请求晚到、任务已改回排队时，靠原文认出来，不牵连开着的项目。
func TestRelayHoldsOldBatches(t *testing.T) {
	e, f := newProjectEnv(t)
	ctx := context.Background()
	_, err := e.svc.PutProject(ctx, "prj_off", true) // 没有项目关着也一样拦
	require.NoError(t, err)
	with := func(id, status string, texts ...string) map[string]any {
		items := []any{}
		for i, x := range texts {
			items = append(items, map[string]any{"document_id": fmt.Sprint(id, i), "content": x, "tags": []string{"project:prj_on"},
				"context": "omp", "metadata": map[string]any{"session_id": "S"}})
		}
		return op(id, "retain", status, map[string]any{"contents": items})
	}
	send := func(text string) *httptest.ResponseRecorder {
		return e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "x", "messages": []any{
			map[string]any{"role": "user", "content": extractHead + text}}})
	}
	f.set(with("batch", "processing", "甲说的话", "乙说的话"), with("one", "processing", "开着的项目说的话"))
	e.svc = memory.New(e.cfg) // 刚启动：还没数过有没有旧的多条任务
	e.h = e.svc.RelayHandler()
	f.broken = true
	assert.Equal(t, http.StatusTooManyRequests, send("开着的项目说的话").Code, "问不到就不放行")
	f.broken = false
	assert.Equal(t, http.StatusTooManyRequests, send("乙说的话").Code, "数之前也认得出")
	require.NoError(t, e.svc.SyncProjects(ctx))
	w := send("甲说的话")
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "31536000", w.Header().Get("Retry-After"), "旧的多条任务长期推迟")
	assert.Equal(t, http.StatusOK, send("开着的项目说的话").Code)

	f.set(with("batch", "pending", "甲说的话", "乙说的话"), with("one", "processing", "开着的项目说的话，好的"))
	assert.Equal(t, http.StatusTooManyRequests, send("乙说的话").Code, "任务已改回排队，同批的请求才到")
	assert.Equal(t, http.StatusTooManyRequests, send("好的，乙说的话").Code)
	assert.Equal(t, http.StatusOK, send("好的").Code, "常见短句不会一直被拒")

	f.set(with("one", "processing", "别的"))
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.Equal(t, http.StatusOK, send("乙说的话").Code, "没有旧的多条任务之后不再比对原文")

	// 数的时候漏掉的，见到就重新拦
	_, err = e.svc.PutProject(ctx, "prj_off", false)
	require.NoError(t, err)
	f.set(with("late", "processing", "甲说的话", "乙说的话"))
	assert.Equal(t, http.StatusTooManyRequests, send("甲说的话").Code)
}

// 整理接管：有项目关着时关掉自动整理、只整理开着的；连着开关以最后为准；重新打开先补一次整体整理再恢复。
func TestSyncProjects(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	sync := func() { t.Helper(); require.NoError(t, e.svc.SyncProjects(ctx)) }
	const open = `consolidate [["oryn:global"],["project:prj_arch"],["project:prj_on"]]`

	f.noPatch, f.pending = true, 2
	require.Error(t, e.svc.SyncProjects(ctx))
	assert.Empty(t, f.take(), "设置没改成时不往下做")
	f.noPatch = false

	f.set(op("whole", "consolidation", "pending", map[string]any{}), op("due", "consolidation", "pending", map[string]any{}))
	f.ops[1]["next_retry_at"] = nil
	sync()
	assert.False(t, f.auto)
	assert.Equal(t, []string{"drop whole", open}, f.take(), "推迟着的整体整理取消，随时会被领走的不动")
	sync()
	assert.Empty(t, f.take(), "没有新内容不再提交")
	f.pending = 3
	f.set(op("mine", "consolidation", "processing", map[string]any{"observation_scopes": [][]string{{"project:prj_on"}}}))
	sync()
	assert.Empty(t, f.take(), "上一次还没做完")
	f.set()
	sync()
	assert.Equal(t, []string{open}, f.take())

	// 重启后设置被改回：自己纠正
	f.auto = true
	e.svc = memory.New(e.cfg)
	sync()
	assert.False(t, f.auto)
	f.take()

	for _, on := range []bool{true, false, true} {
		_, err := e.svc.PutProject(ctx, "prj_off", on)
		require.NoError(t, err)
	}
	f.noPatch = true
	require.Error(t, e.svc.SyncProjects(ctx))
	assert.False(t, f.auto)
	f.noPatch = false
	sync()
	assert.True(t, f.auto)
	assert.Equal(t, []string{"consolidate null", "consolidate null"}, f.take(), "没恢复成的那次下回重做")
	sync()
	assert.Empty(t, f.take())
}

// 删除时清掉排队的写入：推迟着的取消，正在跑的等它停下，已放弃的删掉；同一批里还有要留的 document 时不动。
func TestDeleteDropsQueuedWrites(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	for _, d := range []string{"a", "b", "c", "keep"} {
		p := "prj_on"
		require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: d, ProjectID: &p, Now: 1}))
	}
	tombs := func() (out []string) {
		rows, err := e.st.Q.ListMemoryTombstones(ctx, "oryn")
		require.NoError(t, err)
		for _, r := range rows {
			out = append(out, r.DocumentID)
		}
		return out
	}
	f.set(retainOp("wait", "prj_on", "pending", "a"), retainOp("dead", "prj_on", "failed", "a"),
		retainOp("run", "prj_on", "processing", "b"), retainOp("mixed", "prj_on", "failed", "a", "keep"))
	require.NoError(t, e.svc.DeleteDocument(ctx, "a"))
	log := f.take()
	assert.Subset(t, log, []string{"drop wait", "drop dead", "DELETE /documents/a"})
	assert.NotContains(t, log, "drop mixed", "同一批里还有要留的")
	assert.Equal(t, []string{"a"}, tombs(), "它还在扣住的旧任务里：如实留在列表")
	rows, err := e.st.Q.ListMemoryTombstones(ctx, memory.BankID)
	require.NoError(t, err)
	assert.Contains(t, *rows[0].LastError, "旧版本留下的任务")
	require.NoError(t, e.svc.DeleteDocument(ctx, "keep"))
	assert.Contains(t, f.take(), "drop mixed", "全都要删时整个删掉")
	_, err = e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	assert.Empty(t, tombs())
	f.take()

	var during []string
	f.onDelete = func() { during = tombs() }
	require.NoError(t, e.svc.DeleteDocument(ctx, "b"))
	assert.Equal(t, []string{"b"}, during, "先登记再删")
	f.onDelete = nil
	assert.NotContains(t, f.take(), "drop run", "正在跑的不能取消：取消后出口认不出它")
	assert.Equal(t, []string{"b"}, tombs(), "留在重试队列里")
	assert.Equal(t, http.StatusTooManyRequests, e.post(t, "retain/chat/completions", "", e.token,
		map[string]any{"model": "x", "messages": []any{}}).Code, "正在删除的内容不外发")

	_, err = e.svc.PutProject(ctx, "prj_off", true)
	require.NoError(t, err)
	f.set(op("odd", "retain", "processing", nil))
	assert.Equal(t, http.StatusTooManyRequests, e.post(t, "retain/chat/completions", "", e.token,
		map[string]any{"model": "x", "messages": []any{}}).Code, "没有项目关着、只有内容在删时，查不到的任务同样推迟")

	f.set(retainOp("run", "prj_on", "pending", "b"))
	_, err = e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
	require.NoError(t, err)
	n, err := e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Contains(t, f.take(), "drop run")
	assert.Empty(t, tombs())
}

// 旧的多条任务自动清掉：停着的和已放弃的删，还可能在跑的等它停下，别的任务不动；清不掉不影响别的，下一轮再试。
// 等着它们的删除随后做完，页面不再显示。
func TestSyncDropsOldBatches(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	_, err := e.svc.PutProject(ctx, "prj_off", true)
	require.NoError(t, err)
	p := "prj_on"
	require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: "a", ProjectID: &p, Now: 1}))
	left := func() (out []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, o := range f.ops {
			out = append(out, o["id"].(string))
		}
		return out
	}
	due := retainOp("due", "prj_on", "pending", "c", "d")
	due["next_retry_at"] = nil
	f.set(retainOp("held", "prj_on", "pending", "a", "keep"), retainOp("dead", "prj_on", "failed", "e", "f"),
		retainOp("stopped", "prj_on", "cancelled", "g", "h"), due, retainOp("run", "prj_on", "processing", "i", "j"),
		retainOp("one", "prj_on", "pending", "k"), retainOp("one-failed", "prj_on", "failed", "l"))
	require.NoError(t, e.svc.DeleteDocument(ctx, "a"))
	_, err = e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	tombs, err := e.st.Q.ListMemoryTombstones(ctx, memory.BankID)
	require.NoError(t, err)
	require.Len(t, tombs, 1, "还在旧任务里，删除被推迟")

	restart := func() { e.svc = memory.New(e.cfg); e.h = e.svc.RelayHandler() }
	send := func(text string) int {
		return e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "x", "messages": []any{
			map[string]any{"role": "user", "content": extractHead + text}}}).Code
	}
	restart()
	all := left()
	f.noDrop, f.auto = true, false
	require.NoError(t, e.svc.SyncProjects(ctx), "清不掉不算失败")
	assert.True(t, f.auto, "后面的照常做")
	assert.Positive(t, f.refused, "确实试过")
	assert.Equal(t, all, left())
	f.noDrop = false

	restart() // 重启之后接着清
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.Equal(t, []string{"due", "run", "one", "one-failed"}, left())
	n, err := e.svc.RetryTombstones(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "推迟着的删除接着做完")

	f.ops[0]["next_retry_at"], f.ops[1]["status"] = "2100-01-01T00:00:00+00:00", "pending"
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.Equal(t, []string{"one", "one-failed"}, left(), "停下之后再清")
	assert.Equal(t, http.StatusTooManyRequests, send("写入 i，你好。"), "刚清掉，同一批里晚到的请求照样拦着")
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.Equal(t, http.StatusOK, send("对不上任何任务的内容"), "确认没有旧任务之后不再比对原文")
}

// 删掉没有 document 的项目、还没开始清理就重启：后台接着删它的心智模型，清完之前刷新不外发，清完恢复自动整理。
func TestDeletedProjectModels(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	_, err := e.svc.PutProject(ctx, "prj_off", true)
	require.NoError(t, err)
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "prj_gone", Name: "g", CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, e.st.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.DeleteProject(ctx, "prj_gone"); err != nil {
			return err
		}
		return e.svc.MarkProjectDeleted(ctx, q, "prj_gone")
	}))
	e.svc = memory.New(e.cfg)
	e.h = e.svc.RelayHandler()
	o := op("r", "refresh_mental_model", "processing", nil)
	o["mental_model_id"] = "project-conventions-prj_gone"
	f.set(o)
	send := func() int {
		return e.post(t, "mental_model/chat/completions", "", e.token, map[string]any{"model": "x", "messages": []any{}}).Code
	}
	assert.Equal(t, http.StatusTooManyRequests, send())

	f.broken = true
	require.Error(t, e.svc.SyncProjects(ctx))
	assert.Equal(t, http.StatusTooManyRequests, send(), "没删成时接着拦")
	f.broken = false
	f.take()
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.Subset(t, f.take(), []string{"DELETE /mental-models/project-conventions-prj_gone", "DELETE /mental-models/project-decisions-prj_gone"})
	rows, err := e.st.Q.ListMemoryTombstones(ctx, "oryn")
	require.NoError(t, err)
	assert.Empty(t, rows)
	f.set()
	require.NoError(t, e.svc.SyncProjects(ctx))
	assert.True(t, f.auto)
}

// 按线程忘掉时还有正在跑的写入：留在重试队列里；重试时它仍在跑就接着等，停下之后才了结。
func TestForgetWaitsForRunningWrites(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	p, th := "prj_on", "T-1"
	require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: "run", ProjectID: &p, ThreadID: &th, Now: 1}))
	f.set(retainOp("r", "prj_on", "processing", "run"))
	out, err := e.svc.ForgetThread(ctx, th)
	require.NoError(t, err)
	assert.Equal(t, 1, out.Pending)
	retry := func() int {
		_, err := e.st.DB.Exec(`UPDATE memory_tombstones SET next_attempt_at = 0`)
		require.NoError(t, err)
		n, err := e.svc.RetryTombstones(ctx)
		require.NoError(t, err)
		return n
	}
	assert.Zero(t, retry(), "仍在跑")
	f.set()
	assert.Equal(t, 1, retry())
}

// 单条删除失败：这次新加的登记撤掉，之前忘掉线程时答应会删的留着。
func TestDeleteFailureKeepsEarlierTombstone(t *testing.T) {
	ctx := context.Background()
	e, f := newProjectEnv(t)
	p := "prj_on"
	left := func() int {
		rows, err := e.st.Q.ListMemoryTombstones(ctx, memory.BankID)
		require.NoError(t, err)
		return len(rows)
	}
	require.NoError(t, e.st.Q.UpsertMemoryDocument(ctx, db.UpsertMemoryDocumentParams{DocumentID: "d", ProjectID: &p, Now: 1}))
	f.broken = true
	require.Error(t, e.svc.DeleteDocument(ctx, "d"))
	assert.Zero(t, left())
	require.NoError(t, e.st.Q.InsertMemoryTombstone(ctx, db.InsertMemoryTombstoneParams{DocumentID: "d", ProjectID: &p, NextAttemptAt: 1, CreatedAt: 1, Bank: memory.BankID}))
	require.Error(t, e.svc.DeleteDocument(ctx, "d"))
	assert.Equal(t, 1, left())
}

// 管理页检索关闭的项目时不带它的标签：命中的内容会发给重排模型。
func TestSearchSkipsClosedProject(t *testing.T) {
	g := newGWEnv(t)
	ctx := context.Background()
	tags := func() []string {
		g.f.take()
		_, err := g.svc.Search(ctx, "部署", new(prjA))
		require.NoError(t, err)
		return tagsOf(g.f.take()[0].body["tags"])
	}
	assert.Contains(t, tags(), memory.ProjectTag(prjA))
	_, err := g.svc.PutProject(ctx, prjA, false)
	require.NoError(t, err)
	assert.Equal(t, []string{memory.GlobalTag}, tags())
}
