package memory_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 合成的密钥：已登记的真值（看格式认不出来）、常见格式、私钥与带密码的连接串。
const (
	markKnown  = "Zeta-lantern/quiet 77 orchard"
	markFormat = "sk-FAKEFAKEFAKEFAKEFAKE0123456789"
	markConn   = "FAKEdbpassWORD42"
	markPEM    = "FAKEcm9wZXJ0eS1vZi1vcnluLXRlc3QtZml4dHVyZS1ub3QtYS1rZXktMDAwMDAw"
)

var (
	fakePEM   = "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat(markPEM+"\n", 3) + "FAKEtail==\n-----END PRIVATE KEY-----"
	fakeMarks = []string{markKnown, markFormat, markConn, markPEM, "FAKEtail=="}
	// fakeText 是一段带全部密钥的对话。
	fakeText = "主人：部署口令是 " + markKnown + "，备用 " + markFormat + "，库在 postgres://app:" + markConn + "@db:5432/app 。\n" + fakePEM + "\n就这些。"
)

// plainText 是不该被改动的普通内容。
const plainText = "提交 9f1c2b7ad0e44c1f8a6b3d5e7f90123456789abc 修了线程 0b9f3c1e-4d5a-4c1b-9a7e-2f6d8c0b1a23 的问题；" +
	"把 max_tokens=4096 改成 8192，见 https://github.com/a/b/pull/12 。\nfunc main() { fmt.Println(\"a\\tb\", x[\"k\"]) }\n" +
	"部署在3号机的web-02上，用Go1.27和PG17，代号 $$SEC1$$ 与 @s:cs_01ABCDEF 保持原样。\n" +
	"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n" +
	"5e884898da28047151d0e56f8dc6292773603d0d6aabbdd62a11ef721d1542d8\n" +
	"2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae\n"

// fakeKnown 是可以弄坏的密钥库。
type fakeKnown struct {
	rev  int64
	err  error
	vals []redact.Value
}

func newFakeKnown() *fakeKnown {
	return &fakeKnown{rev: 1, vals: []redact.Value{{ID: "deploy", Secret: markKnown}}}
}

func (k *fakeKnown) Rev() int64 { return k.rev }

func (k *fakeKnown) Load(context.Context) (*secrets.KnownSet, error) {
	if k.err != nil {
		return nil, k.err
	}
	return &secrets.KnownSet{Rev: k.rev, Redactor: redact.New(k.vals)}, nil
}

// broken 让密钥库从现在起读不到。
func (k *fakeKnown) broken() { k.rev++; k.err = errors.New("database is locked") }

func assertClean(t *testing.T, body string) {
	t.Helper()
	for _, m := range fakeMarks {
		assert.NotContains(t, body, m)
	}
}

func chat(content any) map[string]any {
	return map[string]any{"model": "oryn-retain", "user": memory.BankID, "messages": []any{map[string]any{"role": "user", "content": content}}}
}

func TestRelayScrubsOutbound(t *testing.T) {
	e := newRelayEnv(t)
	nested, err := json.Marshal(map[string]string{"text": fakeText}) // Hindsight 常把记忆编成 JSON 再放进提示词
	require.NoError(t, err)

	e.relay(t, "retain/chat/completions", chat(fakeText+"\n"+string(nested)+"\n"+plainText), http.StatusOK)
	msgs := e.gw.last(t).Body["messages"].([]any)
	sent := msgs[0].(map[string]any)["content"].(string)
	assertClean(t, sent)
	assert.Contains(t, sent, "[REDACTED:credential]")
	assert.Contains(t, sent, "postgres://app:[REDACTED:credential]@db:5432/app", "只遮密码")
	assert.Contains(t, sent, plainText, "普通内容原样")
	assert.NotContains(t, e.gw.last(t).Body, "user", "bank 名不传给供应商")

	// 被切块切开的私钥：只剩中段或尾段
	e.relay(t, "retain/chat/completions", chat("上文 "+strings.Repeat(markPEM+"\n", 2)+"FAKEtail==\n-----END PRIVATE KEY-----\n下文"), http.StatusOK)
	sent = e.gw.last(t).Body["messages"].([]any)[0].(map[string]any)["content"].(string)
	assertClean(t, sent)
	assert.Contains(t, sent, "下文")
	e.relay(t, "retain/chat/completions", chat("上文\n"+strings.Repeat(markPEM+"\n", 3)+"下文"), http.StatusOK)
	sent = e.gw.last(t).Body["messages"].([]any)[0].(map[string]any)["content"].(string)
	assertClean(t, sent)

	e.relay(t, "embed/embeddings", map[string]any{"model": "oryn-embed", "user": "oryn", "input": []string{fakeText, plainText}}, http.StatusOK)
	up := e.up.last(t).Body
	assertClean(t, up["input"].([]any)[0].(string))
	assert.Equal(t, plainText, up["input"].([]any)[1])
	assert.NotContains(t, up, "user")

	e.relay(t, "rerank/v1/rerank", map[string]any{"model": "oryn-rerank", "query": fakeText, "documents": []string{fakeText, plainText}}, http.StatusOK)
	up = e.up.last(t).Body
	assertClean(t, up["query"].(string)+up["documents"].([]any)[0].(string))
	assert.Equal(t, plainText, up["documents"].([]any)[1])

	// 图片没法检查：不外发，也不让 Hindsight 反复重试
	n := e.gw.count()
	e.relay(t, "retain/chat/completions", chat([]any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}}}), http.StatusUnprocessableEntity)
	assert.Equal(t, n, e.gw.count())
}

// relay 以 Hindsight 的身份发一条中转请求并核对状态。
func (e *relayEnv) relay(t *testing.T, path string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := e.post(t, path, "", e.token, body)
	require.Equal(t, status, w.Code, path+": "+w.Body.String())
	return w
}

// assertHeld 核对应答会让 Hindsight 推迟任务而不是记一次失败。
func assertHeld(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.Equal(t, "600", w.Header().Get("Retry-After"))
	assert.Equal(t, "false", w.Header().Get("X-Should-Retry"))
	assert.Contains(t, w.Body.String(), `"code":"insufficient_quota"`)
}

func (e *relayEnv) all(t *testing.T, user string, status int) []*httptest.ResponseRecorder {
	t.Helper()
	c := chat("普通内容")
	em := map[string]any{"model": "oryn-embed", "input": []string{"普通内容"}}
	if delete(c, "user"); user != "" {
		c["user"], em["user"] = user, user
	}
	var out []*httptest.ResponseRecorder
	for _, p := range memory.Purposes {
		out = append(out, e.relay(t, string(p)+"/chat/completions", c, status))
	}
	return append(out, e.relay(t, "embed/embeddings", em, status))
}

func TestRelayHoldsWhenSwitchedOffOrUnreadable(t *testing.T) {
	e := newRelayEnv(t)
	sent := func() int { return e.gw.count() + e.up.count() }

	e.enable(t, false)
	for _, w := range append(e.all(t, "", http.StatusTooManyRequests),
		e.relay(t, "rerank/v1/rerank", map[string]any{"query": "q", "documents": []string{"d"}}, http.StatusTooManyRequests)) {
		assertHeld(t, w)
	}
	assert.Zero(t, sent())
	// 重启控制面：开关在库里
	e.svc = memory.New(e.cfg)
	e.svc.NoOldBatches()
	e.h = e.svc.RelayHandler()
	e.all(t, "", http.StatusTooManyRequests)
	assert.Zero(t, sent())

	e.enable(t, true)
	e.all(t, "", http.StatusOK)
	n := sent()
	assert.Equal(t, 6, n)

	// 读不到密钥库：不发原文；恢复后照常
	e.known.broken()
	for _, w := range e.all(t, "", http.StatusTooManyRequests) {
		assertHeld(t, w)
	}
	assert.Equal(t, n, sent())
}

func TestRelayHoldsOneBank(t *testing.T) {
	e := newRelayEnv(t)
	on := false
	e.svc.GateBank("oryn-owner", func(context.Context) bool { return on })
	running := `{"total":0}`
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/default/banks/oryn-owner/operations", r.URL.Path)
		_, _ = w.Write([]byte(running))
	}))
	defer hs.Close()
	_, err := e.svc.PutSettings(context.Background(), apigen.MemorySettingsUpdate{Enabled: true, HindsightURL: &hs.URL})
	require.NoError(t, err)

	e.all(t, "oryn-owner", http.StatusTooManyRequests)
	e.all(t, "oryn", http.StatusOK)
	e.all(t, "oryn-bot-abcdefgh", http.StatusOK)
	// compose.yaml 还是旧的、没有标明 bank：只在关着的 bank 有任务在跑时推迟
	e.all(t, "", http.StatusOK)
	running = `{"total":1}`
	e.all(t, "", http.StatusTooManyRequests)
	on = true
	e.all(t, "oryn-owner", http.StatusOK)
}

func TestGatewayScrubsBothWays(t *testing.T) {
	g := newGWEnv(t)
	ctx := context.Background()
	k := newFakeKnown()
	g.cfg.Secrets = k
	g.svc = memory.New(g.cfg)
	g.svc.NoOldBatches()
	g.gw = memory.NewGateway(g.svc)
	tag := memory.ProjectTag(prjA)
	id := memory.ProjectModelIDs(prjA)[0]
	g.f.text = fakeText // 更早没脱敏就存下的内容
	g.f.models = []map[string]any{{"id": id, "tags": []string{tag}, "content": fakeText}}
	a := caller("T-A", new(prjA))
	const root = "/v1/default/banks/x"
	sent := func() string {
		b, err := json.Marshal(func() (out []any) {
			for _, c := range g.f.take() {
				out = append(out, c.body)
			}
			return out
		}())
		require.NoError(t, err)
		return string(b)
	}
	item := map[string]any{"content": fakeText, "context": fakeText, "tags": []string{"x"}, "document_id": "d1", "metadata": map[string]string{"k": fakeText}}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/memories", map[string]any{"items": []any{item}, "async": true}},
		{http.MethodPost, "/memories/recall", map[string]any{"query": fakeText}},
		{http.MethodPost, "/reflect", map[string]any{"query": fakeText, "context": fakeText}},
		{http.MethodPost, "/mental-models", map[string]any{"id": id, "name": "n", "source_query": fakeText, "tags": []string{tag}}},
		{http.MethodGet, "/mental-models", nil},
		{http.MethodGet, "/mental-models/" + id, nil},
	} {
		code, _, raw := g.do(t, &a, c.method, root+c.path, c.body)
		require.Equal(t, http.StatusOK, code, c.path+raw)
		assertClean(t, raw)
		assertClean(t, sent())
	}
	// 普通内容原样写进去
	g.do(t, &a, http.MethodPost, root+"/memories", map[string]any{"items": []any{map[string]any{"content": plainText, "tags": []string{"x"}, "document_id": "d2"}}})
	calls := g.f.take()
	require.Len(t, calls, 1)
	assert.Equal(t, plainText, calls[0].body["items"].([]any)[0].(map[string]any)["content"])

	// 全局候选存在 orynd 自己的库里；升级前入队的那些没有脱敏过
	delete(item, "tags")
	code, _, raw := g.do(t, &a, http.MethodPost, root+"/memories", map[string]any{"items": []any{item}})
	require.Equal(t, http.StatusOK, code, raw)
	rows, err := g.st.Q.ListMemoryCandidates(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assertClean(t, rows[0].Content+*rows[0].Context)
	old := fakeText
	require.NoError(t, g.st.Q.InsertMemoryCandidate(ctx, db.InsertMemoryCandidateParams{ID: "mcd_old", Content: old, Context: &old, CreatedAt: 1}))
	list, err := g.svc.ListCandidates(ctx)
	require.NoError(t, err)
	b, _ := json.Marshal(list)
	assertClean(t, string(b))
	doc, err := g.svc.ApproveCandidate(ctx, "mcd_old", nil)
	require.NoError(t, err)
	assertClean(t, *doc.Content)
	out := sent()
	assert.Contains(t, out, "[REDACTED:credential]")
	assertClean(t, out)

	// 读不到密钥库：不转发，用 503 让 Core 的 outbox 留着以后重发
	k.broken()
	code, _, raw = g.do(t, &a, http.MethodPost, root+"/memories", map[string]any{"items": []any{map[string]any{"content": "x", "tags": []string{"x"}}}})
	assert.Equal(t, http.StatusServiceUnavailable, code)
	assert.Contains(t, raw, "memory_redaction_unavailable")
	_, err = g.svc.CreateGlobal(ctx, "x")
	require.Error(t, err)
	assert.Empty(t, g.f.take())
}
