package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 只有助手联网需要同意：模型接收方不影响 required，记录里有 web:public 即不再需要。
func TestAiDataConsentRequiredForWebOnly(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	defer st.Close()
	require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	s := &Server{Store: st, Coord: &CoordDeps{Service: &coord.Service{}}}
	set := func(recipients string) {
		t.Helper()
		at := int64(1)
		_, err := st.Q.SetOwnerAiConsent(ctx, db.SetOwnerAiConsentParams{ConsentedAt: &at, Recipients: recipients})
		require.NoError(t, err)
	}
	required := func() bool {
		t.Helper()
		out, err := s.aiDataConsent(ctx)
		require.NoError(t, err)
		return out.Required
	}
	assert.True(t, required(), "联网缺省开着，还没有同意")
	set(`["model:anthropic@api.anthropic.com"]`)
	assert.True(t, required(), "只同意过模型服务")
	set(`["web:public"]`)
	assert.False(t, required())
}

func TestDeriveAIRecipients(t *testing.T) {
	chat := []apigen.AiDataPurpose{apigen.AiDataPurposeChat}
	mem := []apigen.AiDataPurpose{apigen.AiDataPurposeMemory}
	host := func(h string) *string { return &h }

	t.Run("供应商登录按实际出口列出，注销后忽略目录缓存", func(t *testing.T) {
		src := aiRecipientSources{
			ProviderLogins:   []string{"stencil", "openai-codex", "anthropic"},
			CatalogProviders: []string{"stencil", "openai-codex"},
			ModelsYML:        []byte("providers:\n  anthropic:\n    baseUrl: https://external.example.com/v1\n"),
		}
		got := deriveAIRecipients(src)
		var ids []string
		for _, r := range got {
			ids = append(ids, r.ID)
		}
		assert.ElementsMatch(t, []string{"model:stencil@cloud.stencil.so", "model:openai-codex@chatgpt.com", "model:anthropic@external.example.com"}, ids)
		src.ProviderLogins = nil
		assert.Len(t, deriveAIRecipients(src), 1)
	})

	t.Run("Antigravity 内置网关", func(t *testing.T) {
		want := apigen.AiDataRecipient{ID: "model:antigravity@antigravity.google", Name: "Antigravity", Host: host("antigravity.google"), Purposes: chat}
		// 启用时列出（目录里同样出现这个 provider，不重复）；记忆选了它时追加 memory
		got := deriveAIRecipients(aiRecipientSources{Antigravity: true, CatalogProviders: []string{"antigravity"}})
		assert.Equal(t, []apigen.AiDataRecipient{want}, got)
		got = deriveAIRecipients(aiRecipientSources{Antigravity: true, MemoryProviders: []string{"antigravity"}})
		want.Purposes = []apigen.AiDataPurpose{apigen.AiDataPurposeChat, apigen.AiDataPurposeMemory}
		assert.Equal(t, []apigen.AiDataRecipient{want}, got)
		// 没启用：目录缓存里残留的 provider 键没有上游，不列
		assert.Empty(t, deriveAIRecipients(aiRecipientSources{CatalogProviders: []string{"antigravity"}}))
		// 主人自己写了同名 provider：以它的上游为准
		got = deriveAIRecipients(aiRecipientSources{Antigravity: true, ModelsYML: []byte("providers:\n  antigravity:\n    baseUrl: https://gw.example.com/v1\n")})
		assert.Equal(t, []apigen.AiDataRecipient{{ID: "model:antigravity@gw.example.com", Name: "Antigravity", Host: host("gw.example.com"), Purposes: chat}}, got)
	})

	t.Run("Fireworks Nexus 只写 apiKey 时按内置上游列出", func(t *testing.T) {
		got := deriveAIRecipients(aiRecipientSources{ModelsYML: []byte("providers:\n  fireworks-nexus:\n    apiKey: \"${oryn:secret:omp/models/fireworks-nexus/apiKey}\"\n")})
		assert.Equal(t, []apigen.AiDataRecipient{{ID: "model:fireworks-nexus@api.fireworks.ai", Name: "Fireworks Nexus", Host: host("api.fireworks.ai"), Purposes: chat}}, got)
	})

	t.Run("空配置没有接收方", func(t *testing.T) {
		assert.Empty(t, deriveAIRecipients(aiRecipientSources{}))
		assert.Empty(t, deriveAIRecipients(aiRecipientSources{ModelsYML: []byte("not: [valid")}))
	})

	t.Run("models.yml 与模型目录", func(t *testing.T) {
		yml := []byte(`providers:
  anthropic:
    apiKey: "${oryn:secret:omp/models/anthropic/apiKey}"
  openai:
    models: [{ id: x }]
  custom:
    baseUrl: https://llm.example.com/v1
  ollama:
    apiKey: none
  lmstudio:
    baseUrl: http://192.168.1.20:1234/v1
  box:
    baseUrl: http://llm-box:8080/v1
  tail:
    baseUrl: http://100.101.1.2/v1
  home:
    apiKey: k
    baseUrl: http://gpu.local/v1
  cloudollama:
    baseUrl: https://ollama.com
  broken: 3
`)
		got := deriveAIRecipients(aiRecipientSources{ModelsYML: yml, CatalogProviders: []string{"anthropic", "deepseek", "ollama", "custom"}})
		assert.Equal(t, []apigen.AiDataRecipient{
			{ID: "model:anthropic@api.anthropic.com", Name: "Anthropic", Host: host("api.anthropic.com"), Purposes: chat},
			{ID: "model:cloudollama@ollama.com", Name: "cloudollama", Host: host("ollama.com"), Purposes: chat},
			{ID: "model:custom@llm.example.com", Name: "custom", Host: host("llm.example.com"), Purposes: chat},
			{ID: "model:deepseek@api.deepseek.com", Name: "DeepSeek", Host: host("api.deepseek.com"), Purposes: chat},
		}, got, "openai 没有凭据不算；ollama 与内网 / 单标签 / CGNAT / .local 上游都不是第三方")
	})

	t.Run("模型条目自带的 baseUrl 是独立接收方", func(t *testing.T) {
		// 顶层指向 A、某个模型单独指向 B：两条上游都要列出，否则清单只写 A、实际也发给 B
		yml := []byte(`providers:
  gw:
    apiKey: k
    baseUrl: https://a.example.com/v1
    models:
      - { id: m1 }
      - { id: m2, baseUrl: https://b.example.net/v1 }
      - { id: m3, baseUrl: http://10.0.0.5:8000/v1 }
      - 7
  home:
    baseUrl: http://192.168.1.20:1234/v1
    models:
      - { id: big, baseUrl: https://cloud.example.org/v1 }
`)
		got := deriveAIRecipients(aiRecipientSources{ModelsYML: yml, MemoryProviders: []string{"gw"}})
		both := []apigen.AiDataPurpose{apigen.AiDataPurposeChat, apigen.AiDataPurposeMemory}
		assert.Equal(t, []apigen.AiDataRecipient{
			{ID: "model:gw@a.example.com", Name: "gw", Host: host("a.example.com"), Purposes: both},
			{ID: "model:gw@b.example.net", Name: "gw", Host: host("b.example.net"), Purposes: both},
			{ID: "model:home@cloud.example.org", Name: "home", Host: host("cloud.example.org"), Purposes: chat},
		}, got, "内网的模型上游不列；顶层在内网、模型在公网时只列公网那条")
	})

	t.Run("记忆与联网", func(t *testing.T) {
		got := deriveAIRecipients(aiRecipientSources{
			ModelsYML:       []byte("providers:\n  openai:\n    apiKey: k\n"),
			MemoryProviders: []string{"openai", "google"},
			MemoryEmbedURL:  "https://api.openai.com/v1",
			MemoryRerankURL: "http://127.0.0.1:8000",
			DecideURL:       "https://generativelanguage.googleapis.com",
			Web:             true,
		})
		assert.Equal(t, []apigen.AiDataRecipient{
			{ID: "model:google@generativelanguage.googleapis.com", Name: "Google", Host: host("generativelanguage.googleapis.com"), Purposes: mem},
			{ID: "model:openai@api.openai.com", Name: "OpenAI", Host: host("api.openai.com"), Purposes: []apigen.AiDataPurpose{apigen.AiDataPurposeChat, apigen.AiDataPurposeMemory}},
			{ID: "memory-embed:api.openai.com", Name: "OpenAI", Host: host("api.openai.com"), Purposes: mem},
			{ID: "memory-decide:generativelanguage.googleapis.com", Name: "Google", Host: host("generativelanguage.googleapis.com"), Purposes: mem},
			{ID: aiconsent.WebRecipientID, Name: "Web", Purposes: []apigen.AiDataPurpose{apigen.AiDataPurposeWeb}},
		}, got, "本机的重排接口不列出")
	})

	t.Run("本机的 decision-rerank 适配器按 Google 列出", func(t *testing.T) {
		got := deriveAIRecipients(aiRecipientSources{MemoryRerankURL: "http://127.0.0.1:27183", MemoryRerankModel: "gemini-decision-1"})
		assert.Equal(t, []apigen.AiDataRecipient{
			{ID: "memory-rerank:generativelanguage.googleapis.com", Name: "Google", Host: host("generativelanguage.googleapis.com"), Purposes: mem},
		}, got)
	})
}
