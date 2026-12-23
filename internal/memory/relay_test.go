package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/memory/relayroute"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 假上游里出现的真实密钥（只在 orynd 的密钥库和 memory_endpoints 里）。
const (
	keyOpenAI    = "sk-oai-REAL-0123456789"
	keyAnthropic = "sk-ant-REAL-abcdefghij"
	keyGemini    = "AIza-REAL-gemini-key"
	keyEmbed     = "emb-REAL-key-42"
	keyRerank    = "rr-REAL-key-43"
)

// gatewayCall 是假 Core 网关收到的一次请求。
type gatewayCall struct {
	Path string
	Body map[string]any
}

// fakeGateway 扮演 Core 网关（memory.Config.Gateway）：记下请求，按路由回各协议的应答与用量；fail 非 nil 时报错。
type fakeGateway struct {
	mu    sync.Mutex
	calls []gatewayCall
	fail  error
}

func (g *fakeGateway) do(_ context.Context, path string, body []byte) (memory.GatewayReply, error) {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return memory.GatewayReply{}, err
	}
	g.mu.Lock()
	g.calls = append(g.calls, gatewayCall{Path: path, Body: m})
	fail := g.fail
	g.mu.Unlock()
	if fail != nil {
		return memory.GatewayReply{}, fail
	}
	if m["stream"] == true {
		return memory.GatewayReply{Status: http.StatusOK, ContentType: "text/event-stream",
			Body: []byte("data: {\"usage\":{\"prompt_tokens\":999}}\n\ndata: [DONE]\n\n")}, nil
	}
	var out map[string]any
	switch path {
	case "/v1/chat/completions":
		out = map[string]any{"model": m["model"], "usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7}}
	case "/v1/responses":
		out = map[string]any{"model": m["model"], "usage": map[string]any{"input_tokens": 5, "output_tokens": 3}}
	case "/v1/messages":
		out = map[string]any{"model": m["model"], "usage": map[string]any{"input_tokens": 20, "cache_read_input_tokens": 2, "output_tokens": 9}}
	default:
		return memory.GatewayReply{Status: http.StatusNotFound, ContentType: "application/json", Body: []byte(`{}`)}, nil
	}
	b, err := json.Marshal(out)
	return memory.GatewayReply{Status: http.StatusOK, ContentType: "application/json", Body: b}, err
}

func (g *fakeGateway) last(t *testing.T) gatewayCall {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	require.NotEmpty(t, g.calls)
	return g.calls[len(g.calls)-1]
}

func (g *fakeGateway) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// upstreamReq 是假上游收到的一次请求。
type upstreamReq struct {
	Path   string
	Header http.Header
	Body   map[string]any
}

// fakeUpstream 扮演嵌入 / 重排上游，并在响应里回显收到的凭据（检验脱敏）。
type fakeUpstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []upstreamReq
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) last(t *testing.T) upstreamReq {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotEmpty(t, f.reqs)
	return f.reqs[len(f.reqs)-1]
}

func (f *fakeUpstream) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func (f *fakeUpstream) serve(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	f.reqs = append(f.reqs, upstreamReq{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Echo-Auth", r.Header.Get("Authorization")+r.Header.Get("X-Api-Key")+r.Header.Get("X-Goog-Api-Key"))
	echo := r.Header.Get("Authorization") + "|" + r.Header.Get("X-Api-Key") + "|" + r.Header.Get("X-Goog-Api-Key")
	var out map[string]any
	switch r.URL.Path {
	case "/emb/embeddings":
		// 仿 Gemini 的 OpenAI 兼容接口：第 0 条省略 index（proto3 零值），其余带上
		data := []any{}
		inputs, _ := body["input"].([]any)
		for i := range inputs {
			item := map[string]any{"object": "embedding", "embedding": []float64{float64(i)}}
			if i > 0 {
				item["index"] = i
			}
			data = append(data, item)
		}
		out = map[string]any{"model": body["model"], "echo": echo, "data": data, "usage": map[string]any{"prompt_tokens": 6, "total_tokens": 6}}
	case "/rr/v1/rerank":
		out = map[string]any{"echo": echo, "results": []any{map[string]any{"index": 0, "relevance_score": 0.9}}}
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

type relayEnv struct {
	st    *store.Store
	box   *secrets.Box
	svc   *memory.Service
	h     http.Handler
	up    *fakeUpstream
	gw    *fakeGateway
	token string
}

// newRelayEnv 建一个带真实路由解析（models.yml 判定上游协议）的记忆服务，对话请求交给假 Core 网关，并生成 `.env`
// 取得中转令牌。选定模型：default → oai/gpt-real-1（openai），reflect → claude/claude-real（anthropic），
// consolidation → gem/gemini-real（gemini）；嵌入与重排指向假上游的 /emb、/rr。
// 上游都在本机，不经 AI 数据同意判定（判定见 TestRelayEndpointRequiresConsent）。
func newRelayEnv(t *testing.T) *relayEnv {
	return newRelayEnvWith(t, nil, nil)
}

// newRelayEnvWith 同 newRelayEnv，consent 是 AI 数据同意，client 非 nil 时代替访问嵌入 / 重排接口的客户端。
func newRelayEnvWith(t *testing.T, consent aiconsent.Checker, client *http.Client) *relayEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	vault := secrets.NewVault(st, box)
	home, err := agentcfg.NewHome(t.TempDir())
	require.NoError(t, err)
	up := newFakeUpstream(t)
	models := "providers:\n" +
		"  oai:\n    baseUrl: " + up.srv.URL + "/v1\n    api: openai-completions\n    apiKey: " + keyOpenAI + "\n" +
		"  claude:\n    baseUrl: " + up.srv.URL + "\n    api: anthropic-messages\n    apiKey: " + keyAnthropic + "\n" +
		"  gem:\n    baseUrl: " + up.srv.URL + "/v1beta\n    api: google-generative-ai\n    apiKey: " + keyGemini + "\n"
	_, err = home.Put(ctx, agentcfg.ModelsFile, []byte(models), 0, vault)
	require.NoError(t, err)

	routes := relayroute.New(home, vault, consent)
	gw := &fakeGateway{}
	now := time.Unix(1_800_000_000, 0)
	svc := memory.New(memory.Config{
		Q: st.Q, Box: box, PublicURL: testPublicURL, Now: func() time.Time { return now },
		Family: routes.Family, Gateway: gw.do, AIConsent: consent, HTTP: client,
	})
	e := &relayEnv{st: st, box: box, svc: svc, h: svc.RelayHandler(), up: up, gw: gw}
	e.selectModel(t, "default", "oai", "gpt-real-1")
	e.selectModel(t, "reflect", "claude", "claude-real")
	e.selectModel(t, "consolidation", "gem", "gemini-real")
	e.endpoint(t, apigen.MemoryEndpointEmbed, up.srv.URL+"/emb", "qwen-embed", keyEmbed)
	e.endpoint(t, apigen.MemoryEndpointRerank, up.srv.URL+"/rr", "bge-rerank", keyRerank)

	out, err := svc.GenerateEnvFile(ctx)
	require.NoError(t, err)
	for _, p := range []string{"LLM", "RETAIN_LLM", "REFLECT_LLM", "CONSOLIDATION_LLM", "MENTAL_MODEL_REFRESH_LLM"} {
		assert.Equal(t, "openai", envValue(t, out.Content, "HINDSIGHT_API_"+p+"_PROVIDER"), "经 Core 网关，与上游协议无关")
	}
	e.token = envValue(t, out.Content, "HINDSIGHT_API_LLM_API_KEY")
	return e
}

func (e *relayEnv) selectModel(t *testing.T, purpose, provider, model string) {
	t.Helper()
	e.selectModelThinking(t, purpose, provider, model, "")
}

// selectModelThinking 同 selectModel，thinking 非空时一并设思考档位。
func (e *relayEnv) selectModelThinking(t *testing.T, purpose, provider, model, thinking string) {
	t.Helper()
	var level *string
	if thinking != "" {
		level = &thinking
	}
	require.NoError(t, e.st.Q.UpsertMemoryModel(context.Background(), db.UpsertMemoryModelParams{
		Purpose: purpose, ProviderKey: provider, ModelID: model, ThinkingLevel: level, UpdatedAt: 1,
	}))
}

func (e *relayEnv) endpoint(t *testing.T, kind apigen.MemoryEndpointKind, base, model, key string) {
	t.Helper()
	enc, err := e.box.Seal("memory/endpoint/"+string(kind)+"/api-key", []byte(key))
	require.NoError(t, err)
	require.NoError(t, e.st.Q.UpsertMemoryEndpoint(context.Background(), db.UpsertMemoryEndpointParams{
		Kind: string(kind), BaseUrl: base, Model: model, ApiKeyEnc: enc, UpdatedAt: 1,
	}))
}

// post 以 Hindsight 的身份发一条中转请求；authHeader 为空时用 `Authorization: Bearer`。
func (e *relayEnv) post(t *testing.T, path, authHeader, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, memory.RelayPathPrefix+path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	switch authHeader {
	case "":
		r.Header.Set("Authorization", "Bearer "+token)
	default:
		r.Header.Set(authHeader, token)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Code
}

// assertNoSecrets 检查中转令牌与任何真实密钥都不出现在响应里。
func assertNoSecrets(t *testing.T, w *httptest.ResponseRecorder, token string) {
	t.Helper()
	dump := w.Body.String()
	for k, vs := range w.Header() {
		dump += k + strings.Join(vs, ",")
	}
	for _, s := range []string{keyOpenAI, keyAnthropic, keyGemini, keyEmbed, keyRerank, token} {
		assert.NotContains(t, dump, s)
	}
}

func TestRelayUnauthorized(t *testing.T) {
	e := newRelayEnv(t)
	body := map[string]any{"model": "oryn-default", "messages": []any{}}
	for _, tc := range []struct{ name, header, token string }{
		{"缺令牌", "", ""},
		{"错令牌", "", "omr_wrong"},
		{"错令牌 x-api-key", "X-Api-Key", "omr_wrong"},
		{"真实密钥不能当中转令牌", "", keyOpenAI},
	} {
		w := e.post(t, "default/chat/completions", tc.header, tc.token, body)
		assert.Equal(t, http.StatusUnauthorized, w.Code, tc.name)
		assert.Equal(t, "unauthorized", errCode(t, w), tc.name)
	}
	// 读不到设置：不放行，但回可重试的 503，不说成令牌无效
	restore := storetest.Break(t, e.st, "memory_settings")
	w := e.post(t, "default/chat/completions", "", e.token, body)
	restore()
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
	assert.Zero(t, e.up.count(), "未鉴权的请求不能到达上游")
	assert.Zero(t, e.gw.count(), "未鉴权的请求不能到达 Core 网关")

	// 不在放行范围的路径：鉴权通过后仍是 404，不转发
	for _, p := range []string{"default/models", "nope/chat/completions", "embed/v1/embeddings", "gemini/v1beta/models/oryn-unknown:generateContent"} {
		w := e.post(t, p, "", e.token, body)
		assert.Equal(t, http.StatusNotFound, w.Code, p)
	}
	assert.Zero(t, e.up.count())
	assert.Zero(t, e.gw.count())
}

// 对话请求经 Core 网关：别名换成 `provider/id`，路由按 Hindsight 用的协议映射；上游是什么协议都放行（Core 负责换算）。
func TestRelayLLMViaCoreGateway(t *testing.T) {
	e := newRelayEnv(t)
	w := e.post(t, "default/chat/completions", "", e.token, map[string]any{"model": "oryn-default", "messages": []any{}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Body.String(), `"oai/gpt-real-1"`, "应答原样回写")
	got := e.gw.last(t)
	assert.Equal(t, "/v1/chat/completions", got.Path)
	assert.Equal(t, "oai/gpt-real-1", got.Body["model"], "别名换成 omp 选择器")
	assert.NotContains(t, got.Body, "reasoning_effort", "没设档位时交给 Core 按模型默认")

	// gemini 上游的模型照样经 OpenAI 协议调用
	w = e.post(t, "consolidation/chat/completions", "", e.token, map[string]any{"model": "oryn-consolidation"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "gem/gemini-real", e.gw.last(t).Body["model"])

	// 旧版 .env 的 anthropic 协议请求照常中转
	w = e.post(t, "reflect/v1/messages", "X-Api-Key", e.token, map[string]any{"model": "oryn-reflect"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = e.gw.last(t)
	assert.Equal(t, "/v1/messages", got.Path)
	assert.Equal(t, "claude/claude-real", got.Body["model"])

	w = e.post(t, "default/responses", "", e.token, map[string]any{"model": "oryn-default"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "/v1/responses", e.gw.last(t).Path)
	assertNoSecrets(t, w, e.token)
}

func TestRelayModelSwitchFollowsDefault(t *testing.T) {
	e := newRelayEnv(t)
	// R16：换模型（哪怕换了上游协议）下一条请求就生效，不用重启 Hindsight
	e.selectModelThinking(t, "default", "claude", "claude-real", "low")
	w := e.post(t, "default/chat/completions", "", e.token, map[string]any{"model": "oryn-default"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "claude/claude-real", e.gw.last(t).Body["model"])

	// 没单独选模型的用途跟随 default，连同思考档位
	w = e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "oryn-retain"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got := e.gw.last(t)
	assert.Equal(t, "claude/claude-real", got.Body["model"])
	assert.Equal(t, "low", got.Body["reasoning_effort"])
}

// 思考档位按 Hindsight 用的协议写进请求体，覆盖它自带的同类参数；Core 再换成上游自己的参数。
func TestRelayThinkingPerProtocol(t *testing.T) {
	cases := []struct {
		name, path, header, level string
		body                      map[string]any
		want                      map[string]any
		absent                    []string
	}{
		{name: "chat high", path: "default/chat/completions", level: "high",
			body: map[string]any{"reasoning_effort": "low"}, want: map[string]any{"reasoning_effort": "high"}},
		{name: "chat off", path: "default/chat/completions", level: "off",
			want: map[string]any{"reasoning_effort": "none"}},
		{name: "chat auto", path: "default/chat/completions", level: "auto",
			absent: []string{"reasoning_effort", "reasoning"}},
		{name: "responses low", path: "default/responses", level: "low",
			body: map[string]any{"reasoning": map[string]any{"summary": "auto"}},
			want: map[string]any{"reasoning": map[string]any{"summary": "auto", "effort": "low"}}},
		{name: "messages high", path: "default/v1/messages", header: "X-Api-Key", level: "high",
			body:   map[string]any{"thinking": map[string]any{"type": "disabled"}, "output_config": map[string]any{"format": "x"}},
			want:   map[string]any{"output_config": map[string]any{"format": "x", "effort": "high"}},
			absent: []string{"thinking"}},
		{name: "messages off", path: "default/v1/messages", header: "X-Api-Key", level: "off",
			body:   map[string]any{"output_config": map[string]any{"effort": "max"}},
			want:   map[string]any{"thinking": map[string]any{"type": "disabled"}},
			absent: []string{"output_config"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRelayEnv(t)
			e.selectModelThinking(t, "default", "oai", "gpt-real-1", tc.level)
			body := map[string]any{"model": "oryn-default"}
			for k, v := range tc.body {
				body[k] = v
			}
			w := e.post(t, tc.path, tc.header, e.token, body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			got := e.gw.last(t).Body
			for k, v := range tc.want {
				assert.Equal(t, v, got[k], k)
			}
			for _, k := range tc.absent {
				assert.NotContains(t, got, k)
			}
			assert.Equal(t, "oai/gpt-real-1", got["model"])
		})
	}
}

// 旧版 `.env` 的 gemini 协议：Core 网关不收，提示主人按新 `.env` 重启；不转发。
func TestRelayGeminiLegacyConflict(t *testing.T) {
	e := newRelayEnv(t)
	w := e.post(t, "gemini/v1beta/models/oryn-consolidation:generateContent", "X-Goog-Api-Key", e.token, map[string]any{"contents": []any{}})
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Equal(t, "family_mismatch", errCode(t, w))
	assert.Zero(t, e.gw.count())
}

// 选定的模型解析不出上游（provider 已从 models.yml 删掉）或 Core 网关失败：502，不计用量。
func TestRelayLLMUpstreamFailures(t *testing.T) {
	e := newRelayEnv(t)
	e.selectModel(t, "retain", "gone", "x")
	w := e.post(t, "retain/chat/completions", "", e.token, map[string]any{"model": "oryn-retain"})
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, "upstream_unavailable", errCode(t, w))
	assert.Zero(t, e.gw.count())

	e.gw.fail = errors.New("boom")
	w = e.post(t, "default/chat/completions", "", e.token, map[string]any{"model": "oryn-default"})
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, "upstream_unavailable", errCode(t, w))
	rows, err := e.st.Q.SumMemoryUsageSince(context.Background(), 0)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestRelayEndpointsForwardWithTheirKeys(t *testing.T) {
	e := newRelayEnv(t)
	w := e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "oryn-embed", "input": []string{"你好"}, "dimensions": 1024})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got := e.up.last(t)
	assert.Equal(t, "/emb/embeddings", got.Path)
	assert.Equal(t, "qwen-embed", got.Body["model"])
	assert.Equal(t, float64(1024), got.Body["dimensions"])
	assert.Equal(t, "Bearer "+keyEmbed, got.Header.Get("Authorization"))
	assertNoSecrets(t, w, e.token)
	assert.Contains(t, w.Body.String(), "oryn-redacted")

	w = e.post(t, "rerank/v1/rerank", "", e.token, map[string]any{"model": "oryn-rerank", "query": "q", "documents": []string{"a"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	got = e.up.last(t)
	assert.Equal(t, "/rr/v1/rerank", got.Path)
	assert.Equal(t, "bge-rerank", got.Body["model"])
	assert.Equal(t, "Bearer "+keyRerank, got.Header.Get("Authorization"))
	assertNoSecrets(t, w, e.token)
}

// TestRelayEmbedFillsMissingIndex：上游（Gemini）第 0 条省略 index 时，中转按位置补齐，Hindsight 按 index 排序不再出错；
// 嵌入向量与其余字段原样保留。
func TestRelayEmbedFillsMissingIndex(t *testing.T) {
	e := newRelayEnv(t)
	w := e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "oryn-embed", "input": []string{"甲", "乙", "丙"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Data []struct {
			Index     *int      `json:"index"`
			Object    string    `json:"object"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Usage map[string]any `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp), w.Body.String())
	require.Len(t, resp.Data, 3)
	for i, d := range resp.Data {
		require.NotNil(t, d.Index, "第 %d 条缺 index", i)
		assert.Equal(t, i, *d.Index)
		assert.Equal(t, "embedding", d.Object)
		assert.Equal(t, []float64{float64(i)}, d.Embedding)
	}
	assert.Equal(t, float64(6), resp.Usage["prompt_tokens"])
}

func TestRelayUsagePerProtocol(t *testing.T) {
	e := newRelayEnv(t)
	ctx := context.Background()
	steps := []struct{ path, header string }{
		{"default/chat/completions", ""},
		{"default/responses", ""},
		{"reflect/v1/messages", "X-Api-Key"},
		{"embed/embeddings", ""},
		{"rerank/v1/rerank", ""},
	}
	for _, s := range steps {
		w := e.post(t, s.path, s.header, e.token, map[string]any{"model": "x"})
		require.Equal(t, http.StatusOK, w.Code, s.path+": "+w.Body.String())
	}
	// 流式请求原样回写 SSE：计调用次数，不解析用量
	w := e.post(t, "mental_model/chat/completions", "", e.token, map[string]any{"model": "oryn-mental-model", "stream": true})
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Body.String(), "[DONE]")
	// 失败的调用（409）不计
	require.Equal(t, http.StatusConflict, e.post(t, "gemini/v1beta/models/oryn-retain:generateContent", "X-Goog-Api-Key", e.token, map[string]any{}).Code)

	rows, err := e.st.Q.SumMemoryUsageSince(ctx, 0)
	require.NoError(t, err)
	got := map[string][3]int64{}
	for _, r := range rows {
		got[r.Purpose] = [3]int64{r.Calls, r.InputTokens, r.OutputTokens}
	}
	assert.Equal(t, map[string][3]int64{
		"default":      {2, 11 + 5, 7 + 3},
		"reflect":      {1, 20 + 2, 9},
		"embed":        {1, 6, 0},
		"rerank":       {1, 0, 0},
		"mental_model": {1, 0, 0},
	}, got)
}

// TestRelayEndpointRequiresConsent：第三方嵌入 / 重排接口须主人已同意；没有同意时 403 ai_consent_required、上游 0 个请求，
// 撤回后再次拒绝。本机的 decision-rerank 适配器（模型 gemini-decision-*）按 Google 判定。
func TestRelayEndpointRequiresConsent(t *testing.T) {
	var mu sync.Mutex
	granted := map[string]bool{}
	grant := func(ids ...string) {
		mu.Lock()
		defer mu.Unlock()
		granted = map[string]bool{}
		for _, id := range ids {
			granted[id] = true
		}
	}
	consent := aiconsent.CheckerFunc(func(_ context.Context, id string) error {
		mu.Lock()
		defer mu.Unlock()
		if !granted[id] {
			return &aiconsent.DeniedError{Recipient: id}
		}
		return nil
	})
	var upAddr string
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "embed.example.com:80" || addr == "rerank.example.com:80" {
			addr = upAddr
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}
	e := newRelayEnvWith(t, consent, client)
	upAddr = e.up.srv.Listener.Addr().String()
	e.endpoint(t, apigen.MemoryEndpointEmbed, "http://embed.example.com/emb", "qwen-embed", keyEmbed)
	e.endpoint(t, apigen.MemoryEndpointRerank, "http://rerank.example.com/rr", "bge-rerank", keyRerank)
	embed := func() *httptest.ResponseRecorder {
		return e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "oryn-embed", "input": []string{"你好"}})
	}
	rerank := func() *httptest.ResponseRecorder {
		return e.post(t, "rerank/v1/rerank", "", e.token, map[string]any{"model": "oryn-rerank", "query": "q", "documents": []string{"a"}})
	}

	w := embed()
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	assert.Equal(t, aiconsent.Code, errCode(t, w))
	assert.Contains(t, w.Body.String(), "memory-embed:embed.example.com")
	w = rerank()
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Zero(t, e.up.count(), "没有同意时上游一个请求也收不到")

	grant("memory-embed:embed.example.com")
	w = embed()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, 1, e.up.count())
	assert.Equal(t, http.StatusForbidden, rerank().Code, "只同意了嵌入")
	assert.Equal(t, 1, e.up.count())

	grant()
	assert.Equal(t, http.StatusForbidden, embed().Code, "撤回之后立即拒绝")
	assert.Equal(t, 1, e.up.count())

	// 本机的 decision-rerank 适配器：地址在回环上，接收方仍是 Google
	e.endpoint(t, apigen.MemoryEndpointRerank, e.up.srv.URL+"/rr", "gemini-decision-1", keyRerank)
	w = rerank()
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "memory-rerank:generativelanguage.googleapis.com")
	assert.Equal(t, 1, e.up.count())
	grant("memory-rerank:generativelanguage.googleapis.com")
	require.Equal(t, http.StatusOK, rerank().Code)
	assert.Equal(t, 2, e.up.count())
}

// 读不到同意记录：嵌入中转回可重试的 503 ai_consent_unavailable，上游 0 个请求。
func TestRelayEndpointConsentUnavailable(t *testing.T) {
	e := newRelayEnvWith(t, aiconsent.CheckerFunc(func(_ context.Context, id string) error {
		return &aiconsent.UnavailableError{Recipient: id, Err: context.DeadlineExceeded}
	}), http.DefaultClient)
	e.endpoint(t, apigen.MemoryEndpointEmbed, "http://embed.example.com/emb", "qwen-embed", keyEmbed)
	w := e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "oryn-embed", "input": []string{"你好"}})
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, aiconsent.CodeUnavailable, errCode(t, w))
	assert.Zero(t, e.up.count())
}

// 已同意的嵌入接口 A 返回 307 指向 B：中转不跟随、也不把 3xx 交给 Hindsight（它会自己直连 B），B 收不到记忆文本。
func TestRelayEndpointBlocksRedirect(t *testing.T) {
	var bHits atomic.Int32
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { bHits.Add(1) }))
	t.Cleanup(b.Close)
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://b.example.net/emb/embeddings", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(a.Close)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		switch addr {
		case "embed.example.com:80":
			addr = a.Listener.Addr().String()
		case "b.example.net:80":
			addr = b.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}
	consent := aiconsent.CheckerFunc(func(_ context.Context, id string) error {
		if id != "memory-embed:embed.example.com" {
			return &aiconsent.DeniedError{Recipient: id}
		}
		return nil
	})
	e := newRelayEnvWith(t, consent, client)
	e.endpoint(t, apigen.MemoryEndpointEmbed, "http://embed.example.com/emb", "qwen-embed", keyEmbed)
	w := e.post(t, "embed/embeddings", "", e.token, map[string]any{"model": "oryn-embed", "input": []string{"你好"}})
	assert.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
	assert.Equal(t, "upstream_redirect", errCode(t, w))
	assert.Empty(t, w.Header().Get("Location"))
	assert.Zero(t, bHits.Load(), "重定向目标收不到记忆文本")
}
