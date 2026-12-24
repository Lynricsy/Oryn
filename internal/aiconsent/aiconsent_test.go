package aiconsent

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestIsLocalHost(t *testing.T) {
	for h, want := range map[string]bool{
		"": false, "localhost": true, "LOCALHOST.": true, "a.localhost": true, "nas.local": true, "host.docker.internal": true,
		"ollama": true, "127.0.0.1": true, "::1": true, "10.0.0.2": true, "172.16.3.4": true, "192.168.0.1": true,
		"169.254.1.1": true, "fe80::1": true, "fd00::1": true, "100.64.0.1": true, "0.0.0.0": true,
		"8.8.8.8": false, "2001:4860::1": false, "api.openai.com": false,
	} {
		assert.Equal(t, want, IsLocalHost(h), h)
	}
}

func TestRecipientIDs(t *testing.T) {
	for _, tc := range []struct {
		provider, host, id string
		third              bool
	}{
		{"anthropic", "api.anthropic.com", "model:anthropic@api.anthropic.com", true},
		{"gw", "B.Example.NET", "model:gw@b.example.net", true},
		{"custom", "", "model:custom", true}, // 环境变量降级：主机未知
		{"ollama", "", "", false},
		{"lmstudio", "", "", false},
		{"ollama", "ollama.com", "model:ollama@ollama.com", true},
		{"home", "192.168.1.20", "", false},
		{"box", "llm-box", "", false},
	} {
		id, third := ModelRecipient(tc.provider, tc.host)
		assert.Equal(t, tc.third, third, tc.provider+"@"+tc.host)
		assert.Equal(t, tc.id, id, tc.provider+"@"+tc.host)
	}

	for _, tc := range []struct {
		prefix, base, model, id string
		third                   bool
	}{
		{PrefixMemoryEmbed, "https://api.openai.com/v1", "text-embedding-3-small", "memory-embed:api.openai.com", true},
		{PrefixMemoryRerank, "http://127.0.0.1:8000", "bge-reranker", "", false},
		// 本机的重排适配器按模型名把请求转给判断模型的官方上游
		{PrefixMemoryRerank, "http://127.0.0.1:27183", "gemini-decision-1", "memory-rerank:generativelanguage.googleapis.com", true},
		{PrefixMemoryRerank, "http://127.0.0.1:27183", "jev-1.14.0", "memory-rerank:api.typesafe.ai", true},
		{PrefixMemoryDecide, "https://generativelanguage.googleapis.com", "models/gemini-decision-1", "memory-decide:generativelanguage.googleapis.com", true},
		{PrefixMemoryDecide, "https://api.typesafe.ai", "jev-1.14.0", "memory-decide:api.typesafe.ai", true},
		{PrefixMemoryEmbed, "not a url", "x", "", false},
	} {
		id, third := EndpointRecipient(tc.prefix, tc.base, tc.model)
		assert.Equal(t, tc.third, third, tc.base)
		assert.Equal(t, tc.id, id, tc.base)
	}
}

func TestGate(t *testing.T) {
	ctx := context.Background()
	at := int64(1)
	st := openStore(t, ctx)
	defer st.Close()
	set := func(at *int64, recipients string) {
		t.Helper()
		_, err := st.Q.SetOwnerAiConsent(ctx, db.SetOwnerAiConsentParams{ConsentedAt: at, Recipients: recipients})
		require.NoError(t, err)
	}
	g := NewGate(st)
	const a, b = "model:gw@a.example.com", "model:gw@b.example.net"

	err := g.Check(ctx, a)
	require.Error(t, err, "还没有所有者：拒绝")
	assert.True(t, IsDenied(err))
	assert.Contains(t, err.Error(), Code)
	assert.Contains(t, err.Error(), "设置 → 隐私与数据")

	require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	set(nil, `["`+a+`"]`)
	assert.Error(t, g.Check(ctx, a), "没有同意时间（撤回之后）：拒绝")

	set(&at, `["`+a+`"]`)
	assert.NoError(t, g.Check(ctx, a), "同意之后立即放行（每次现读）")
	assert.Error(t, g.Check(ctx, b), "新的接收方没有同意")

	set(&at, "[]")
	assert.Error(t, g.Check(ctx, a), "撤回之后立即拒绝")

	set(&at, "{bad")
	assert.True(t, IsDenied(g.Check(ctx, a)), "记录坏了：重试没有用，按没有同意拒绝")

	assert.True(t, IsDenied(Check(ctx, nil, a)), "没有接上同意来源：拒绝")
	assert.NoError(t, Check(ctx, CheckerFunc(func(context.Context, string) error { return nil }), a))
}

// 写连接被占住（写事务卡在磁盘上）时，已同意的接收方照常放行、撤回过的照常拒绝，不排在写事务后面。
func TestGateDuringWriteStall(t *testing.T) {
	ctx := context.Background()
	at := int64(1)
	st := openStore(t, ctx)
	defer st.Close()
	const a, b = "model:gw@a.example.com", "model:gw@b.example.net"
	require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := st.Q.SetOwnerAiConsent(ctx, db.SetOwnerAiConsentParams{ConsentedAt: &at, Recipients: `["` + a + `"]`})
	require.NoError(t, err)

	tx, err := st.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	start := time.Now()
	g := NewGate(st)
	assert.NoError(t, g.Check(ctx, a))
	assert.True(t, IsDenied(g.Check(ctx, b)))
	assert.Less(t, time.Since(start), readTimeout, "不等写事务")
}

// 读不到同意记录：不放行，但不说成「没有同意」，对外是可重试的 503。
func TestGateReadFailure(t *testing.T) {
	ctx := context.Background()
	st := openStore(t, ctx)
	require.NoError(t, st.Close())
	const a = "model:gw@a.example.com"

	err := NewGate(st).Check(ctx, a)
	require.Error(t, err)
	assert.False(t, IsDenied(err))
	assert.NotContains(t, err.Error(), Code)
	status, code := HTTPStatus(err)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, CodeUnavailable, code)

	status, code = HTTPStatus(&DeniedError{Recipient: a})
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, Code, code)
}

func openStore(t *testing.T, ctx context.Context) *store.Store {
	t.Helper()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	return st
}
