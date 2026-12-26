package memory_test

// 真实 Hindsight 1.3.x 加假的模型、嵌入、重排服务端：按下游实际收到的请求内容判断，不看日志。默认跳过，运行方法见
// scripts/real-hindsight-tests.sh（需要本机的 Postgres + pgvector 与装了 hindsight-api-slim 的虚拟环境）。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// outbound 是假下游收到的一次请求。
type outbound struct {
	Kind string // 用途：retain、consolidation、…、embed、rerank
	Body string
}

// realRig 是一套真实 Hindsight：Postgres、Hindsight 进程、orynd 的中转（可换成新旧两种实现）与假下游。
type realRig struct {
	t    *testing.T
	dir  string
	dsn  string
	addr string // orynd 中转的固定地址，重启控制面后不变
	hs   string // Hindsight 根地址
	up   string // 假嵌入与重排服务端
	env  []string
	proc *exec.Cmd

	relay *http.Server

	mu   sync.Mutex
	got  []outbound
	fail map[string]int // 用途 → 假下游返回的状态；hangs 表示拖到超时，`*` 表示全部用途
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().String()
}

func newRealRig(t *testing.T) *realRig {
	t.Helper()
	if os.Getenv("ORYN_REAL_HINDSIGHT") == "" {
		t.Skip("只在 scripts/real-hindsight-tests.sh 里运行")
	}
	r := &realRig{t: t, dir: t.TempDir(), addr: freeAddr(t)}
	pg := filepath.Join(r.dir, "pg")
	run := func(name string, args ...string) {
		out, err := exec.Command(name, args...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run("initdb", "-D", pg, "-U", "hs", "--auth=trust", "--no-sync")
	_, port, _ := net.SplitHostPort(freeAddr(t))
	db := exec.Command("postgres", "-D", pg, "-p", port, "-k", r.dir, "-c", "fsync=off", "-c", "listen_addresses=127.0.0.1")
	db.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	require.NoError(t, db.Start())
	t.Cleanup(func() { _ = db.Process.Signal(syscall.SIGINT); _ = db.Wait() })
	r.dsn = "postgresql://hs@127.0.0.1:" + port + "/postgres"
	require.Eventually(t, func() bool { return exec.Command("psql", r.dsn, "-c", "select 1").Run() == nil }, 30*time.Second, 200*time.Millisecond)
	run("psql", r.dsn, "-c", "CREATE EXTENSION vector")
	r.hs = "http://" + freeAddr(t)
	return r
}

// serve 让 h 接管中转地址（重启控制面 = 换一个 h）。
func (r *realRig) serve(h http.Handler) {
	r.t.Helper()
	if r.relay != nil {
		_ = r.relay.Close()
	}
	var l net.Listener
	require.Eventually(r.t, func() bool {
		var err error
		l, err = net.Listen("tcp", r.addr)
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
	r.relay = &http.Server{Handler: h}
	srv := r.relay
	go func() { _ = srv.Serve(l) }()
	r.t.Cleanup(func() { _ = srv.Close() })
}

// start 用 orynd 生成的 .env 启动 Hindsight；extra 追加或覆盖变量（测试把长时限改短）。
func (r *realRig) start(dotenv string, extra ...string) {
	r.t.Helper()
	r.env = nil
	for _, l := range strings.Split(dotenv, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			r.env = append(r.env, l)
		}
	}
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(r.hs, "http://"))
	r.env = append(r.env, "HINDSIGHT_API_DATABASE_URL="+r.dsn, "HINDSIGHT_API_VECTOR_EXTENSION=pgvector",
		"HINDSIGHT_API_TEXT_SEARCH_EXTENSION=native", "HINDSIGHT_API_SKIP_LLM_VERIFICATION=true",
		"HINDSIGHT_API_HOST=127.0.0.1", "HINDSIGHT_API_PORT="+port)
	r.env = append(r.env, extra...)
	r.launch()
}

func (r *realRig) launch() {
	r.t.Helper()
	log, err := os.OpenFile(filepath.Join(os.TempDir(), "real-hindsight.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(r.t, err)
	defer log.Close()
	r.proc = exec.Command(os.Getenv("ORYN_REAL_HINDSIGHT"))
	r.proc.Env = append(os.Environ(), r.env...)
	r.proc.Stdout, r.proc.Stderr = log, log
	r.proc.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	require.NoError(r.t, r.proc.Start())
	r.t.Cleanup(r.stop)
	require.Eventually(r.t, func() bool {
		resp, err := http.Get(r.hs + "/health/ready")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}, 120*time.Second, 300*time.Millisecond, "Hindsight 没有就绪，日志在 /tmp/real-hindsight.log")
}

func (r *realRig) stop() {
	if r.proc == nil {
		return
	}
	_ = r.proc.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	p := r.proc
	go func() { _ = p.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = p.Process.Kill()
		<-done
	}
	r.proc = nil
}

// restart 重启 Hindsight（同一个数据库与 .env）。
func (r *realRig) restart() { r.stop(); r.launch() }

// sql 在 Hindsight 的库里执行一条语句，返回不带表头的结果。
func (r *realRig) sql(q string) string {
	r.t.Helper()
	out, err := exec.Command("psql", r.dsn, "-XAtc", q).CombinedOutput()
	require.NoError(r.t, err, string(out))
	return strings.TrimSpace(string(out))
}

// ops 数出 bank 里处于某些状态的任务。
func (r *realRig) ops(bank string, statuses ...string) string {
	return r.sql(fmt.Sprintf("select count(*) from async_operations where bank_id='%s' and status in ('%s')", bank, strings.Join(statuses, "','")))
}

// due 让全部推迟的任务立即到期，等于等到了重试时间。
func (r *realRig) due() {
	r.sql("update async_operations set next_retry_at = now() where status='pending' and next_retry_at is not null")
}

func (r *realRig) table() string {
	return r.sql("select bank_id, operation_type, status, retry_count, next_retry_at - now(), left(coalesce(error_message, result_metadata::text), 160) from async_operations order by created_at")
}

// hangs 让假模型不应答，直到对方超时。
const hangs = -1

// slow 让假模型过几秒才正常应答：这段时间请求在途中。
const slow = -2

func (r *realRig) add(kind string, body []byte) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, outbound{kind, string(body)})
	if s, ok := r.fail[kind]; ok {
		return s
	}
	return r.fail["*"]
}

// take 取走并清空已收到的请求。
func (r *realRig) take() []outbound {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = nil
	return out
}

func (r *realRig) seen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

// failWith 设定哪些用途失败；空表示全部恢复。
func (r *realRig) failWith(fail map[string]int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail = fail
}

func kinds(reqs []outbound) map[string]int {
	out := map[string]int{}
	for _, q := range reqs {
		out[q.Kind]++
	}
	return out
}

// leaked 列出含有 marks 任一明文的请求用途。
func leaked(reqs []outbound, marks ...string) map[string]int {
	out := map[string]int{}
	for _, q := range reqs {
		for _, m := range marks {
			if strings.Contains(q.Body, m) {
				out[q.Kind]++
				break
			}
		}
	}
	return out
}

// llm 是假的 Core 网关：按用途回最小可用的结构化结果。事实里带上原文，这样整理、心智模型与嵌入都会再次用到它。
func (r *realRig) llm(ctx context.Context, path string, body []byte) (memory.GatewayReply, error) {
	var m struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		ResponseFormat struct {
			JSONSchema struct {
				Schema map[string]any `json:"schema"`
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	_ = json.Unmarshal(body, &m)
	kind := strings.TrimPrefix(m.Model, "oai/")
	status := r.add(kind, body)
	if status == hangs {
		<-ctx.Done()
		return memory.GatewayReply{}, ctx.Err()
	}
	if status == slow {
		time.Sleep(4 * time.Second)
		status = 0
	}
	if status != 0 {
		return memory.GatewayReply{Status: status, ContentType: "application/json",
			Body: []byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`)}, nil
	}
	msg := map[string]any{"role": "assistant"}
	var last string
	for _, x := range m.Messages {
		if x.Role == "user" {
			_ = json.Unmarshal(x.Content, &last)
		}
	}
	// 抽取时只复述原文。连提示词开头一起写进事实，会让之后的整理与反思看起来也像抽取，被中转拦下
	if _, chunk, ok := strings.Cut(last, "\n\nContent:\n"); ok && kind == "retain" {
		last = chunk
	}
	switch {
	case m.ResponseFormat.JSONSchema.Schema != nil:
		b, _ := json.Marshal(fill(m.ResponseFormat.JSONSchema.Schema, nil, clip(last)))
		msg["content"] = string(b)
	case kind == "retain":
		msg["content"] = `{"facts":[{"what":"` + jsonIn(clip(last)) + `","when":"N/A","where":"N/A","who":"主人","why":"N/A","fact_type":"world","fact_kind":"conversation","entities":[]}]}`
	case kind == "consolidation":
		msg["content"] = `{"creates":[],"updates":[],"deletes":[]}`
	default:
		msg["content"] = "整理结果：" + clip(last)
	}
	b, _ := json.Marshal(map[string]any{"id": "x", "object": "chat.completion", "created": 1, "model": m.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": msg}},
		"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}})
	return memory.GatewayReply{Status: http.StatusOK, ContentType: "application/json", Body: b}, nil
}

// fill 造一个符合 schema 的值：字符串填 text，数组留空。
func fill(s, defs map[string]any, text string) any {
	if d, ok := s["$defs"].(map[string]any); ok {
		defs = d
	}
	if ref, ok := s["$ref"].(string); ok {
		d, _ := defs[ref[strings.LastIndex(ref, "/")+1:]].(map[string]any)
		return fill(d, defs, text)
	}
	if e, ok := s["enum"].([]any); ok {
		return e[0]
	}
	if c, ok := s["const"]; ok {
		return c
	}
	for _, k := range []string{"anyOf", "oneOf"} {
		if l, ok := s[k].([]any); ok {
			d, _ := l[0].(map[string]any)
			return fill(d, defs, text)
		}
	}
	switch s["type"] {
	case "object":
		out := map[string]any{}
		props, _ := s["properties"].(map[string]any)
		for k, v := range props {
			d, _ := v.(map[string]any)
			if t := text; k == "query" || k == "reason" {
				out[k] = fill(d, defs, "部署")
			} else {
				out[k] = fill(d, defs, t)
			}
		}
		return out
	case "array":
		return []any{}
	case "integer", "number":
		return 5
	case "boolean":
		return false
	case "string":
		return text
	}
	return nil
}

// clip 取提示词末尾的一段（对话原文在后面）。
func clip(s string) string {
	r := []rune(s)
	return string(r[max(0, len(r)-600):])
}

func jsonIn(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// endpoints 是假的嵌入与重排服务端。
func (r *realRig) endpoints() *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		kind := "embed"
		if strings.Contains(req.URL.Path, "rerank") {
			kind = "rerank"
		}
		w.Header().Set("Content-Type", "application/json")
		if status := r.add(kind, body); status > 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		var m struct {
			Input     []string `json:"input"`
			Documents []any    `json:"documents"`
		}
		_ = json.Unmarshal(body, &m)
		if kind == "rerank" {
			var res []any
			for i := range m.Documents {
				res = append(res, map[string]any{"index": i, "relevance_score": 0.5})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "x", "results": res})
			return
		}
		var data []any
		for i, s := range m.Input {
			v := make([]float64, 8)
			for j, c := range []byte(s) {
				v[j%8] += float64(c)
			}
			v[0]++
			data = append(data, map[string]any{"object": "embedding", "index": i, "embedding": v})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "model": "e", "usage": map[string]any{"prompt_tokens": 1, "total_tokens": 1}})
	}))
	r.t.Cleanup(srv.Close)
	return srv
}

// waitIdle 等 bank 里没有正在跑或马上要跑的任务。
func (r *realRig) waitIdle(d time.Duration) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		return r.sql("select count(*) from async_operations where status='processing' or (status='pending' and (next_retry_at is null or next_retry_at <= now() + interval '1 second'))") == "0"
	}, d, 500*time.Millisecond, "任务没有停下：\n%s", r.table())
}

// call 直接访问 Hindsight（夹具用，绕过 orynd）。
func (r *realRig) call(key, method, path string, in any) string {
	r.t.Helper()
	b, _ := json.Marshal(in)
	req, err := http.NewRequest(method, r.hs+path, bytes.NewReader(b))
	require.NoError(r.t, err)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(r.t, err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	require.Less(r.t, resp.StatusCode, 300, "%s %s: %s", method, path, out)
	return string(out)
}

// realEnv 是接在真实 Hindsight 上的记忆服务。
type realEnv struct {
	*env
	rig *realRig
	key string
}

// newRealEnv 建服务、配好模型与接口并启动 Hindsight。
func newRealEnv(t *testing.T, extra ...string) *realEnv {
	rig := newRealRig(t)
	ctx := context.Background()
	e := newRealService(t, rig)
	rig.up = rig.endpoints().URL
	for _, p := range memory.Purposes {
		require.NoError(t, e.st.Q.UpsertMemoryModel(ctx, db.UpsertMemoryModelParams{Purpose: string(p), ProviderKey: "oai", ModelID: string(p), UpdatedAt: 1}))
	}
	dims := int64(8)
	for _, k := range []apigen.MemoryEndpointKind{apigen.MemoryEndpointEmbed, apigen.MemoryEndpointRerank} {
		require.NoError(t, e.st.Q.UpsertMemoryEndpoint(ctx, db.UpsertMemoryEndpointParams{Kind: string(k), BaseUrl: rig.up, Model: "m", Dimensions: &dims, UpdatedAt: 1}))
	}
	_, err := e.svc.PutSettings(ctx, apigen.MemorySettingsUpdate{Enabled: true, HindsightURL: &rig.hs})
	require.NoError(t, err)
	out, err := e.svc.GenerateEnvFile(ctx)
	require.NoError(t, err)
	rig.serve(e.svc.RelayHandler())
	rig.start(out.Content, extra...)
	return &realEnv{env: e, rig: rig, key: envValue(t, out.Content, "HINDSIGHT_API_TENANT_API_KEY")}
}

func (e *realEnv) enable(t *testing.T, on bool) {
	t.Helper()
	_, err := e.svc.PutSettings(context.Background(), apigen.MemorySettingsUpdate{Enabled: on, HindsightURL: &e.rig.hs})
	require.NoError(t, err)
}

// oldRetain 直接写进 Hindsight：等于旧版本没有脱敏时排进去的任务。
func (e *realEnv) oldRetain(bank, doc, content string) {
	e.rig.call(e.key, http.MethodPost, "/v1/default/banks/"+bank+"/memories", map[string]any{
		"items": []any{map[string]any{"content": content, "document_id": doc, "tags": []string{"project:p"}}}, "async": true,
	})
}
