package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// project 建一个项目并返回它的记忆网关：等于出站代理核对过线程归属之后交过来的请求。
func (e *realEnv) project(t *testing.T, id string) *httptest.Server {
	t.Helper()
	require.NoError(t, e.st.Q.CreateProject(context.Background(), db.CreateProjectParams{ID: id, Name: id, CreatedAt: 1, UpdatedAt: 1}))
	return e.thread(t, "T-"+id, id)
}

// thread 返回项目里某个线程的记忆网关。
func (e *realEnv) thread(t *testing.T, thread, id string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		memory.NewGateway(e.svc).ServeHTTP(w, r.WithContext(memory.WithCaller(r.Context(), memory.Caller{OrbID: "o", ThreadID: thread, ProjectID: &id})))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ask 向网关发一个请求，返回应答体。
func ask(t *testing.T, srv *httptest.Server, path string, in any) string {
	t.Helper()
	b, _ := json.Marshal(in)
	resp, err := http.Post(srv.URL+"/v1/default/banks/oryn"+path, "application/json", bytes.NewReader(b))
	require.NoError(t, err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(out))
	return string(out)
}

// chatModel 是 agent 自己的假模型：第一次应答用 retain 写入 fact（omp 把它放在 bash 里当命令），之后用文字收尾。
func chatModel(t *testing.T, fact string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		delta, finish := map[string]any{"role": "assistant", "content": "记下了，PLAINREPLY 服务跑在 web-02。"}, "stop"
		if bytes.Contains(body, []byte(`"name":"bash"`)) && bytes.LastIndex(body, []byte(`"role":"tool"`)) <= bytes.LastIndex(body, []byte(`"role":"user"`)) {
			items, _ := json.Marshal(map[string]any{"items": []any{map[string]any{"content": fact}}})
			args, _ := json.Marshal(map[string]any{"command": "retain -j - <<'E_O_F'\n" + string(items) + "\nE_O_F", "i": "记下"})
			delta, finish = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
				"function": map[string]any{"name": "bash", "arguments": string(args)}}}}, "tool_calls"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range []any{map[string]any{"index": 0, "delta": delta}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
			b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "fake", "choices": []any{c}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// runOmp 用真实 omp 跑一个回合，记忆的设置与 orbd 注入的一致（orbdrt/memory.go）；进程退出前会自动写入这段对话。
func runOmp(t *testing.T, gw *httptest.Server, project, fact, prompt string) {
	t.Helper()
	runOmpIn(t, t.TempDir(), t.TempDir(), gw, project, fact, prompt)
}

// runOmpIn 同 runOmp，用给定的家目录与工作目录；more 是另外的命令行参数（例如 --continue 接着上一个会话）。
func runOmpIn(t *testing.T, home, dir string, gw *httptest.Server, project, fact, prompt string, more ...string) {
	t.Helper()
	omp := os.Getenv("ORYN_REAL_OMP")
	if omp == "" {
		t.Fatal("要用真实 omp：由 scripts/real-hindsight-tests.sh 设 ORYN_REAL_OMP")
	}
	agent := filepath.Join(home, ".omp", "agent")
	require.NoError(t, os.MkdirAll(agent, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(agent, "models.yml"), fmt.Appendf(nil, `providers:
  fake:
    baseUrl: %s/v1
    apiKey: x
    api: openai-completions
    models: [{id: fake, name: Fake, reasoning: false, input: [text], contextWindow: 200000, maxTokens: 1000}]
`, chatModel(t, fact).URL), 0o600))
	overlay := filepath.Join(home, "memory.yml")
	require.NoError(t, os.WriteFile(overlay, []byte("memory: {backend: hindsight}\nhindsight: {globalScope: true}\n"), 0o600))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, omp, append(append([]string{"--config", overlay, "--model", "fake/fake"}, more...), "-p", prompt)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "PI_NATIVES_DIR=" + filepath.Join(os.TempDir(), "oryn-real-natives"),
		"HINDSIGHT_API_URL=" + gw.URL, "HINDSIGHT_BANK_ID=oryn", "HINDSIGHT_SCOPING=per-project-tagged",
		"ORYN_HINDSIGHT_PROJECT=" + memory.ProjectLabel(project)}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	require.Contains(t, string(out), "PLAINREPLY", "假模型的回合没有走完")
}

// 新写入走完整条：真实 omp 的自动写入与 retain 工具、助手记忆的三种写入，经真实 Hindsight 到假下游。下游收不到一处明文，
// 而普通内容确实写进去了、召回得到。
func TestRealNewWrites(t *testing.T) {
	e := newRealEnv(t, "HINDSIGHT_API_LLM_SEND_BANK_AS_USER=true", "HINDSIGHT_API_RERANKER_SEND_BANK_AS_HEADER=true")
	r := e.rig
	ctx := context.Background()
	_, err := e.svc.Status(ctx) // 状态页会建好 bank
	require.NoError(t, err)

	gw := e.project(t, "prj_a")
	runOmp(t, gw, "prj_a", "PLAINTOOL 数据库在三号机。"+fakeText, "PLAINAUTO 部署在 web-02。"+fakeText)
	time.Sleep(time.Second)
	r.waitIdle(time.Minute)
	require.Equal(t, "2", r.sql("select count(*) from documents"), "自动写入与 retain 工具各一条\n"+r.table()+"\n"+r.sql("select id, left(original_text, 300) from documents"))
	got := r.take()
	t.Log("工程记忆的新写入", kinds(got))
	assert.Empty(t, leaked(got, realMarks...))
	for _, plain := range []string{"PLAINAUTO", "PLAINTOOL", "PLAINREPLY"} {
		assert.NotEmpty(t, leaked(got, plain), "普通内容照常抽取："+plain)
	}
	assert.Equal(t, "0", r.ops("oryn", "failed"))

	// 召回与反思：查询里带着密钥也遮掉，普通内容召回得到
	hit := ask(t, gw, "/memories/recall", map[string]any{"query": "PLAINAUTO 部署在哪 " + fakeText})
	assert.Contains(t, hit, "web-02")
	ask(t, gw, "/reflect", map[string]any{"query": "PLAINREFLECT 部署在哪 " + fakeText})
	got = r.take()
	t.Log("召回与反思", kinds(got))
	assert.NotZero(t, kinds(got)["reflect"])
	assert.NotZero(t, kinds(got)["rerank"])
	assert.NotEmpty(t, leaked(got, "PLAINREFLECT"))
	assert.Empty(t, leaked(got, realMarks...), "召回与反思")

	// 助手记忆：对话自动整理、主人明确要求记住、专职 Bot 的工作日志。不接写入前的脱敏，只看控制面写出与中转这两道
	own := ownermem.New(ownermem.Config{Q: e.st.Q, Box: e.cfg.Box, Memory: e.svc})
	_, err = own.PutSettings(ctx, apigen.OwnerMemorySettingsUpdate{Enabled: true})
	require.NoError(t, err)
	old := time.Now().Add(-time.Hour).UnixMilli()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{ID: "c1", Title: "对话", TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "assistant"}))
	payload, _ := json.Marshal(map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "PLAINCHAT 我住在海边。" + fakeText}}}})
	_, err = e.st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: "c1", File: "s.jsonl", EntryID: "e0", Type: "message", Ts: &old, Payload: payload})
	require.NoError(t, err)
	_, err = e.st.DB.Exec(`UPDATE threads SET last_message_at = ?, leaf_entry_id = 'e0' WHERE id = 'c1'`, old)
	require.NoError(t, err)
	n, err := own.Scan(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	_, err = own.CreateExplicit(ctx, "PLAINEXPLICIT 我喝茶。"+fakeText)
	require.NoError(t, err)
	_, err = own.WriteBotJournal(ctx, "abcdefgh", "c1", "PLAINJOURNAL 今天发了周报。"+fakeText)
	require.NoError(t, err)
	time.Sleep(time.Second)
	r.waitIdle(time.Minute)
	got = r.take()
	t.Log("助手记忆的新写入", kinds(got))
	assert.Empty(t, leaked(got, realMarks...))
	for _, plain := range []string{"PLAINCHAT", "PLAINEXPLICIT", "PLAINJOURNAL"} {
		assert.NotEmpty(t, leaked(got, plain), "普通内容照常抽取："+plain)
	}
	res, err := own.Recall(ctx, "PLAINEXPLICIT 喝什么")
	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(res.Results), "喝茶")
	hits, err := own.RecallBot(ctx, "abcdefgh", "PLAINJOURNAL 周报", 1000)
	require.NoError(t, err)
	assert.Contains(t, fmt.Sprint(hits), "周报")
	assert.Empty(t, leaked(r.take(), realMarks...))

	// Hindsight 库里存的也没有明文：新写入在进门时就遮掉了
	for _, m := range realMarks {
		assert.Equal(t, "0", r.sql("select count(*) from documents d where d::text like '%"+strings.ReplaceAll(m, "'", "''")+"%'"), "documents")
		assert.Equal(t, "0", r.sql("select count(*) from memory_units m where m::text like '%"+strings.ReplaceAll(m, "'", "''")+"%'"), "memory_units")
	}
}
