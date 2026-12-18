package agentcfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/internal/egress"
)

var agyBuiltin = BuiltinProvider{Key: "antigravity", Node: map[string]any{
	"api":    "openai-completions",
	"auth":   "none",
	"models": []map[string]any{{"id": "gemini-4-carbon", "contextWindow": 440000}},
}}

// renderedProviders 解析渲染结果里的 providers。
func renderedProviders(t *testing.T, b []byte) map[string]map[string]any {
	t.Helper()
	var doc struct {
		Providers map[string]map[string]any `yaml:"providers"`
	}
	require.NoError(t, yaml.Unmarshal(b, &doc), string(b))
	return doc.Providers
}

// 内置 provider（M50）：没有 models.yml、空文件、`providers:` 为空、已有别的 provider 时都注入，baseUrl 指向出站代理、
// 路由是 Builtin；主人写了同名 provider 时以主人的为准并给 Warning；没有 Builtins 时没有 models.yml 的情形不凭空造文件。
func TestRenderBuiltins(t *testing.T) {
	opts := RenderOptions{EgressAddr: "127.0.0.1:9", Builtins: []BuiltinProvider{agyBuiltin}}
	for name, files := range map[string]map[string][]byte{
		"无文件":        {"settings.json": []byte("{}")},
		"空文件":        {ModelsFile: []byte("")},
		"空providers": {ModelsFile: []byte("providers:\n")},
		"已有provider": {ModelsFile: []byte("providers:\n  local:\n    baseUrl: http://127.0.0.1:1234/v1\n")},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := RenderWith(files, fakeResolver{}, opts)
			require.NoError(t, err)
			p := renderedProviders(t, out.Files[ModelsFile])
			require.Contains(t, p, "antigravity")
			assert.Equal(t, "http://127.0.0.1:9/llm/antigravity/v1", p["antigravity"]["baseUrl"])
			assert.Equal(t, "openai-completions", p["antigravity"]["api"])
			assert.Equal(t, egress.Route{Provider: "antigravity", Builtin: "antigravity"}, out.Routes["antigravity"])
			if name == "已有provider" {
				assert.Contains(t, p, "local")
			}
			if name == "无文件" {
				assert.Equal(t, []byte("{}"), out.Files["settings.json"])
			}
		})
	}

	out, err := RenderWith(map[string][]byte{ModelsFile: []byte("providers:\n  antigravity:\n    baseUrl: http://127.0.0.1:5555/v1\n")}, fakeResolver{}, opts)
	require.NoError(t, err)
	p := renderedProviders(t, out.Files[ModelsFile])
	assert.Equal(t, "http://127.0.0.1:5555/v1", p["antigravity"]["baseUrl"], "主人的同名 provider 优先")
	assert.Empty(t, out.Routes["antigravity"].Builtin)
	assert.Len(t, out.Warnings, 1)

	out, err = RenderWith(map[string][]byte{"settings.json": []byte("{}")}, fakeResolver{}, RenderOptions{})
	require.NoError(t, err)
	assert.NotContains(t, out.Files, ModelsFile)
}

func TestRenderManagedProviders(t *testing.T) {
	opts := RenderOptions{EgressAddr: "127.0.0.1:9", NoEnvFallback: true}
	for _, key := range []string{"stencil", "openai-codex", "anthropic"} {
		opts.Builtins = append(opts.Builtins, BuiltinProvider{Key: key, Node: map[string]any{
			"transport": "pi-native", "apiKey": "oryn-managed-" + key,
		}})
	}
	out, err := RenderWith(nil, fakeResolver{}, opts)
	require.NoError(t, err)
	p := renderedProviders(t, out.Files[ModelsFile])
	for _, b := range opts.Builtins {
		assert.Equal(t, "http://127.0.0.1:9/llm/"+b.Key, p[b.Key]["baseUrl"], "Core 自己拼 /v1/pi/models")
		assert.Equal(t, egress.Route{Provider: b.Key, Builtin: b.Key}, out.Routes[b.Key])
	}
	assert.Empty(t, out.Env)
	assert.Empty(t, ScreenSecrets(out.Files, nil), "runner 也能收到占位配置")

	out, err = RenderWith(map[string][]byte{ModelsFile: []byte("providers:\n  stencil:\n    baseUrl: https://custom.example/v1\n    apiKey: CUSTOM_KEY\n")}, fakeResolver{}, opts)
	require.NoError(t, err)
	p = renderedProviders(t, out.Files[ModelsFile])
	assert.Equal(t, "CUSTOM_KEY", p["stencil"]["apiKey"])
	assert.Equal(t, egress.Route{Provider: "stencil", Origin: "https://custom.example"}, out.Routes["stencil"])
}
