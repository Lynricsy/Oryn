package agentcfg

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const sampleModels = `# 用户注释
providers:
  custom:
    baseUrl: https://llm.example.com/api/v1
    apiKey: sk-literal-custom-0123456789
    models:
      - id: m1
        baseUrl: https://alt.example.com/v2
  anthropic:
    apiKey: sk-ant-literal-abcdef
  envform:
    apiKey: MY_PROVIDER_KEY
  cmdform:
    apiKey: "!pass show key"
  tavily:
    apiKey: tavily-literal-xyz
`

// fakeResolver：密钥名 → {id, 明文, 逗号分隔的 hosts}。
type fakeResolver map[string][3]string

func (f fakeResolver) Lookup(name string) (string, string, error) {
	v, ok := f[name]
	if !ok {
		return "", "", secrets.ErrNotFound
	}
	return v[0], v[1], nil
}

func (f fakeResolver) SecretByID(_ context.Context, id string) (string, []string, error) {
	for _, v := range f {
		if v[0] == id {
			var hosts []string
			if v[2] != "" {
				hosts = strings.Split(v[2], ",")
			}
			return v[1], hosts, nil
		}
	}
	return "", nil, secrets.ErrNotFound
}

func TestImportAndRender(t *testing.T) {
	res, err := Import(map[string][]byte{
		"models.yml":        []byte(sampleModels),
		"AGENTS.md":         []byte("token ghp_abcdefghijklmnopqrstuvwxyz0123"),
		"sessions/x.jsonl":  []byte("ignored"),
		"history.db":        []byte("ignored"),
		"skills/a/SKILL.md": []byte("hello"),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"omp/models/custom/apiKey":    "sk-literal-custom-0123456789",
		"omp/models/anthropic/apiKey": "sk-ant-literal-abcdef",
		"omp/models/tavily/apiKey":    "tavily-literal-xyz",
	}, res.Secrets)
	assert.Equal(t, map[string][]string{
		"omp/models/custom/apiKey":    {"llm.example.com", "alt.example.com"},
		"omp/models/anthropic/apiKey": {"api.anthropic.com"},
	}, res.SecretHosts, "provider 与模型 baseUrl 的主机都绑定；tavily 无上游主机（环境变量降级），不绑定主机")
	assert.NotContains(t, res.Files, "sessions/x.jsonl")
	assert.NotContains(t, res.Files, "history.db")
	assert.Contains(t, res.Files, "skills/a/SKILL.md")
	require.Len(t, res.Warnings, 1)
	assert.Contains(t, res.Warnings[0], "AGENTS.md")
	tmpl := string(res.Files["models.yml"])
	assert.NotContains(t, tmpl, "sk-literal")
	assert.Contains(t, tmpl, "# 用户注释")
	assert.Contains(t, tmpl, "MY_PROVIDER_KEY")
	assert.Contains(t, tmpl, "!pass show key")

	r := fakeResolver{
		"omp/models/custom/apiKey":    {"sec1", "sk-literal-custom-0123456789", "llm.example.com,alt.example.com"},
		"omp/models/anthropic/apiKey": {"sec2", "sk-ant-literal-abcdef", "api.anthropic.com"},
		"omp/models/tavily/apiKey":    {"sec3", "tavily-literal-xyz", ""},
	}
	out, err := Render(res.Files, r)
	require.NoError(t, err)
	var doc struct {
		Providers map[string]struct {
			BaseURL string `yaml:"baseUrl"`
			APIKey  string `yaml:"apiKey"`
			Models  []struct {
				BaseURL string `yaml:"baseUrl"`
			} `yaml:"models"`
		} `yaml:"providers"`
	}
	require.NoError(t, yaml.Unmarshal(out.Files["models.yml"], &doc))
	p := doc.Providers
	assert.Equal(t, "oryn-ph-sec1", p["custom"].APIKey)
	assert.Equal(t, "http://127.0.0.1:7811/llm/custom/api/v1", p["custom"].BaseURL)
	assert.Equal(t, "http://127.0.0.1:7811/llm/custom.m0/v2", p["custom"].Models[0].BaseURL)
	assert.Equal(t, "oryn-ph-sec2", p["anthropic"].APIKey)
	assert.Equal(t, "http://127.0.0.1:7811/llm/anthropic", p["anthropic"].BaseURL)
	assert.Equal(t, "MY_PROVIDER_KEY", p["envform"].APIKey)
	assert.Equal(t, "!pass show key", p["cmdform"].APIKey)
	assert.Equal(t, "ORYN_MODEL_KEY_TAVILY", p["tavily"].APIKey)
	assert.Equal(t, map[string]egress.Route{
		"custom":    {Origin: "https://llm.example.com", SecretIDs: []string{"sec1"}},
		"custom.m0": {Origin: "https://alt.example.com", SecretIDs: []string{"sec1"}},
		"anthropic": {Origin: "https://api.anthropic.com", SecretIDs: []string{"sec2"}},
	}, out.Routes)
	assert.Equal(t, map[string]string{"ORYN_MODEL_KEY_TAVILY": "tavily-literal-xyz"}, out.Env)
	assert.Len(t, out.Warnings, 1)
	assert.NotContains(t, string(out.Files["models.yml"]), "sk-literal")
	assert.NotContains(t, string(out.Files["models.yml"]), "sk-ant-literal")

	// 缺失密钥：各 provider 单独停用，都不放行
	out, err = Render(res.Files, fakeResolver{})
	require.NoError(t, err)
	assert.NotEmpty(t, out.Invalid)
	for k, rt := range out.Routes {
		assert.Error(t, rt.Err, k)
	}
}

// Core 遇到结构错误会停用整个 models.yml：写错的 provider 缩成最小写法、路由带原因，不下发它的密钥；其余原样下发，键名相近的
// 也不受牵连。
func TestRenderDisablesMalformedProviders(t *testing.T) {
	const yml = `providerIcons: {b: 5}
fallbackImageCountBudget: 3
shared: &shared {Accept: text}
providers:
  b: &b
    baseUrl: https://b.example.com/v1
    apiKey: "${oryn:secret:omp/models/b/apiKey}"
    api: zz
    headers: &h {X-A: a}
    models: [{id: m1, baseUrl: "https://b-alt.example.com/v1", contextWindow: 200k}, {name: 没有 id}]
  b.main:
    baseUrl: https://main.example.com/v1
    apiKey: "${oryn:secret:omp/models/b.main/apiKey}"
    headers: *h
    models: [{id: m2, baseUrl: "https://main-alt.example.com/v1", contextWindow: 200000}]
  tavily:
    apiKey: "${oryn:secret:omp/models/tavily/apiKey}"
    authHeader: 是
  other:
    apiKey: "${oryn:secret:omp/models/other/apiKey}"
    headers: *shared
  s: hello
  n:
`
	r := fakeResolver{
		"omp/models/b/apiKey": {"sb", "SB", ""}, "omp/models/b.main/apiKey": {"sm", "SM", ""},
		"omp/models/tavily/apiKey": {"st", "ST", ""}, "omp/models/other/apiKey": {"so", "SO", ""},
	}
	out, err := RenderWith(map[string][]byte{ModelsFile: []byte(yml)}, r, RenderOptions{EgressAddr: "127.0.0.1:9911"})
	require.NoError(t, err)
	doc, providers, err := parseModels(out.Files[ModelsFile])
	require.NoError(t, err)
	assert.Empty(t, dropBadTopLevel(doc.Content[0]), "下发的整份内容 Core 都接受")
	for _, kv := range mapPairs(providers) {
		assert.NoError(t, checkProvider(kv[1]), kv[0].Value)
	}
	get := func(key string) map[string]any { return coreValue(mapGet(providers, key)).(map[string]any) }
	assert.Equal(t, map[string]any{
		"api": "openai-completions", "apiKey": invalidKey, "baseUrl": "http://127.0.0.1:9911/llm/b",
		"models": []any{map[string]any{"id": "m1"}},
	}, get("b"))
	main := get("b.main")
	assert.Equal(t, "oryn-ph-sm", main["apiKey"])
	assert.Equal(t, map[string]any{"X-A": "a"}, main["headers"], "引用了写错的那项里的内容也完整")
	assert.Equal(t, map[string]any{"Accept": "text"}, get("other")["headers"])

	assert.Equal(t, egress.Route{Origin: "https://main.example.com", SecretIDs: []string{"sm"}}, out.Routes["b.main"])
	assert.Equal(t, egress.Route{Origin: "https://main-alt.example.com", SecretIDs: []string{"sm"}}, out.Routes["b.main.m0"])
	for _, k := range []string{"b", "b.m0", "b.m1", "tavily", "s", "n"} {
		assert.Error(t, out.Routes[k].Err, k)
		assert.Empty(t, out.Routes[k].SecretIDs, k)
	}
	assert.Equal(t, map[string]string{"ORYN_MODEL_KEY_OTHER": "SO"}, out.Env, "停用的不下发真实密钥")
	require.Len(t, out.Invalid, 5)
	assert.Contains(t, out.Invalid[0], "模型服务 b 不可用：api 只能是 openai-completions、")
	assert.Contains(t, out.Invalid[0], "models[0].contextWindow 应为 数字；models[1] 缺少 id")
	assert.Equal(t, "模型服务 tavily 不可用：authHeader 应为 true 或 false", out.Invalid[1])
	assert.Equal(t, "模型服务 s 不可用：整项 应为 映射", out.Invalid[2])
	assert.Equal(t, "providerIcons 写错，已忽略：b 应为 文字（数字要加引号）", out.Invalid[4])
	assert.NotContains(t, strings.Join(out.Invalid, ""), "zz", "提示里不带主人写的值")
}

// M9：RenderAt 把模型地址改写到给定代理地址（协调宿主的端口），Render 等价于 RenderAt(EgressAddr)。
func TestRenderAtEgressAddr(t *testing.T) {
	res, err := Import(map[string][]byte{"models.yml": []byte(sampleModels)})
	require.NoError(t, err)
	r := fakeResolver{
		"omp/models/custom/apiKey":    {"sec1", "sk-literal-custom-0123456789", "llm.example.com,alt.example.com"},
		"omp/models/anthropic/apiKey": {"sec2", "sk-ant-literal-abcdef", "api.anthropic.com"},
		"omp/models/tavily/apiKey":    {"sec3", "tavily-literal-xyz", ""},
	}
	at, err := RenderAt(res.Files, r, "127.0.0.1:9911")
	require.NoError(t, err)
	models := string(at.Files["models.yml"])
	assert.Contains(t, models, "http://127.0.0.1:9911/llm/custom/api/v1")
	assert.Contains(t, models, "http://127.0.0.1:9911/llm/custom.m0/v2")
	assert.Contains(t, models, "http://127.0.0.1:9911/llm/anthropic")
	assert.NotContains(t, models, "7811")

	def, err := Render(res.Files, r)
	require.NoError(t, err)
	viaAt, err := RenderAt(res.Files, r, EgressAddr)
	require.NoError(t, err)
	assert.Equal(t, def.Files, viaAt.Files)
	assert.Equal(t, def.Routes, at.Routes, "路由只与上游有关，与代理地址无关")
}

// M21：NoEnvFallback 关闭环境变量降级——没有 baseUrl 的 provider 拿到占位符（不绑定路由、不进 Env），绑定了主机的
// 密钥也不再因此报错；其余 provider 与 Render 相同。
func TestRenderNoEnvFallback(t *testing.T) {
	res, err := Import(map[string][]byte{"models.yml": []byte(sampleModels)})
	require.NoError(t, err)
	r := fakeResolver{
		"omp/models/custom/apiKey":    {"sec1", "sk-literal-custom-0123456789", "llm.example.com,alt.example.com"},
		"omp/models/anthropic/apiKey": {"sec2", "sk-ant-literal-abcdef", "api.anthropic.com"},
		"omp/models/tavily/apiKey":    {"sec3", "tavily-literal-xyz", ""},
	}
	out, err := RenderWith(res.Files, r, RenderOptions{NoEnvFallback: true})
	require.NoError(t, err)
	models := string(out.Files["models.yml"])
	assert.Empty(t, out.Env)
	assert.NotContains(t, models, "ORYN_MODEL_KEY_")
	for _, v := range []string{"tavily-literal-xyz", "sk-literal", "sk-ant-literal"} {
		assert.NotContains(t, models, v)
	}
	assert.Contains(t, models, `apiKey: "oryn-ph-sec3"`)
	assert.NotContains(t, out.Routes, "tavily", "降级 provider 不绑定路由")
	def, err := Render(res.Files, r)
	require.NoError(t, err)
	assert.Equal(t, def.Routes, out.Routes)
	require.Len(t, out.Warnings, 1)
	assert.Contains(t, out.Warnings[0], "tavily")

	// 绑定了主机的密钥：Render 报错（不能以环境变量下发），NoEnvFallback 时只换成占位符
	r["omp/models/tavily/apiKey"] = [3]string{"sec3", "tavily-literal-xyz", "api.tavily.ai"}
	out, err = Render(res.Files, r)
	require.NoError(t, err)
	assert.NotContains(t, out.Env, "ORYN_MODEL_KEY_TAVILY")
	require.Error(t, out.Routes["tavily"].Err)
	out, err = RenderWith(res.Files, r, RenderOptions{NoEnvFallback: true})
	require.NoError(t, err)
	assert.Contains(t, string(out.Files["models.yml"]), `apiKey: "oryn-ph-sec3"`)
}

// 搜索 provider 在内置表里：没写 baseUrl 也经出站代理，key 是占位符、不以环境变量下发（全局助手拿不到降级的密钥，
// 只有这样才能用）。改表之前以环境变量降级导入的密钥没有绑定主机，作为本 provider 自己的 apiKey 照样可用。
func TestRenderBuiltinSearchProviders(t *testing.T) {
	res, err := Import(map[string][]byte{"models.yml": []byte("providers:\n  parallel:\n    apiKey: par-literal-0123\n  exa:\n    apiKey: exa-literal-0123\n")})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{
		"omp/models/parallel/apiKey": {"api.parallel.ai"},
		"omp/models/exa/apiKey":      {"api.exa.ai"},
	}, res.SecretHosts)

	r := fakeResolver{
		"omp/models/parallel/apiKey": {"sp", "par-literal-0123", "api.parallel.ai"},
		"omp/models/exa/apiKey":      {"se", "exa-literal-0123", ""},
	}
	out, err := Render(res.Files, r)
	require.NoError(t, err)
	models := string(out.Files["models.yml"])
	assert.Empty(t, out.Env)
	assert.NotContains(t, models, "literal")
	assert.Contains(t, models, "http://127.0.0.1:7811/llm/parallel")
	assert.Contains(t, models, "http://127.0.0.1:7811/llm/exa")
	assert.Equal(t, map[string]egress.Route{
		"parallel": {Origin: "https://api.parallel.ai", SecretIDs: []string{"sp"}},
		"exa":      {Origin: "https://api.exa.ai", SecretIDs: []string{"se"}},
	}, out.Routes)
}

// Fireworks Nexus 只写 apiKey 时也走出站代理：不下发密钥的宿主（全局助手、后台研究）与记忆中转才用得了它。
func TestRenderFireworksNexusBuiltin(t *testing.T) {
	files := map[string][]byte{"models.yml": []byte("providers:\n  fireworks-nexus:\n    apiKey: \"${oryn:secret:omp/models/fireworks-nexus/apiKey}\"\n")}
	r := fakeResolver{"omp/models/fireworks-nexus/apiKey": {"sn", "fw_literal-0123", ""}}
	out, err := RenderWith(files, r, RenderOptions{EgressAddr: EgressAddr, NoEnvFallback: true})
	require.NoError(t, err)
	models := string(out.Files["models.yml"])
	assert.Empty(t, out.Env)
	assert.Empty(t, out.Warnings)
	assert.NotContains(t, models, "literal")
	assert.Contains(t, models, "http://127.0.0.1:7811/llm/fireworks-nexus/inference/v1")
	assert.Equal(t, map[string]egress.Route{
		"fireworks-nexus": {Origin: "https://api.fireworks.ai", SecretIDs: []string{"sn"}},
	}, out.Routes)
}

func TestExcluded(t *testing.T) {
	for p, want := range map[string]bool{
		"sessions/a.jsonl": true, "blobs/x": true, "agent.db": true, "agent.db-wal": true,
		"auth.json": true, "history.db": true, "config.yml": false, "skills/sessions/x": false,
		"skill-repositories/x/.git/objects/pack/p.pack": true, "extensions/a/node_modules/b/index.js": true,
		"ssh-keys/id_ed25519": true, "remote-pairing.json": true, "models.yml.bak.20260714-220351": true,
		"ssh.json": true, "skills/a/ssh.json": false,
		// history* 只匹配根目录：根目录的提示历史库仍排除，技能里的同名前缀文件照常上传
		"history.db-wal": true, "history.jsonl": true, "history": true,
		"skills/git-workflow/references/history-rewrite-guardrails.md": false,
		"extensions/a/history.ts":                                      false, "agents/history-keeper.md": false,
		// 运行时目录只看首段
		"cache/x.json": true, "logs/omp.log": true, "terminal-sessions/t1": true, "memories/m.json": true,
		"skills/cache/SKILL.md": false, "skills/logs/notes.md": false,
		// 凭据与数据库任意深度都排除
		"extensions/a/state.db": true, "extensions/a/state.db-shm": true, "skills/a/auth.json": true,
		"extensions/a/remote-pairing.json": true, "skills/a/models.yml.bak": true,
	} {
		assert.Equal(t, want, Excluded(p), p)
	}
}

func TestScanSecretLikeNoise(t *testing.T) {
	noisy := "a0162f1e3c4b5d6e7f8091a2b3c4d5e6f7081920 refs/heads/main\nsee https://github.com/owner/some-very-long-repository-name-here\nmax_completion_tokens_per_request_limit_value"
	assert.Empty(t, ScanSecretLike([]byte(noisy)), "git 哈希、URL、单词拼接不告警")
	assert.NotEmpty(t, ScanSecretLike([]byte("token: Xy7kP2mQ9vR4tL8nB3wE6sD1fG5hJ0aZ")))
	assert.NotEmpty(t, ScanSecretLike([]byte("sk-abcdefghijklmnop1234")))
}

// M1：models.yml 不能把任意密钥经 apiKey 送进 orb 或送往任意上游。
func TestSecretRefPolicy(t *testing.T) {
	r := fakeResolver{
		"omp/models/x/apiKey":      {"own", "OWN", ""},
		"omp/models/y/apiKey":      {"oy", "OY", "api.y.com"},
		"git/github.com/token":     {"gh", "GHTOKEN", ""},
		"other/free":               {"free", "FREE", ""},
		"other/bound":              {"bound", "BOUND", "api.y.com"},
		"omp/models/custom/apiKey": {"c", "C", "llm.example.com"},
	}
	bad := map[string]string{
		"apiKey 引用别的 provider 的密钥": "providers:\n  x:\n    apiKey: \"${oryn:secret:omp/models/y/apiKey}\"\n",
		"apiKey 引用任意密钥（环境变量降级）":    "providers:\n  x:\n    apiKey: \"${oryn:secret:other/free}\"\n",
		"apiKey 部分引用":              "providers:\n  x:\n    apiKey: \"k-${oryn:secret:omp/models/x/apiKey}\"\n",
		"引用 git 密钥":                "providers:\n  x:\n    apiKey: \"${oryn:secret:git/github.com/token}\"\n",
		"providers 之外引用 git 密钥":    "foo: \"${oryn:secret:git/github.com/token}\"\n",
		"其它引用未绑定主机":                "providers:\n  custom:\n    baseUrl: https://llm.example.com\n    apiKey: \"${oryn:secret:omp/models/custom/apiKey}\"\n    headers:\n      X-Extra: \"${oryn:secret:other/free}\"\n",
		"绑定主机的密钥不能环境变量降级":          "providers:\n  y:\n    apiKey: \"${oryn:secret:omp/models/y/apiKey}\"\n",
	}
	for name, yml := range bad {
		out, err := Render(map[string][]byte{ModelsFile: []byte(yml)}, r)
		if err != nil {
			continue
		}
		assert.NotEmpty(t, out.Invalid, name)
		assert.Empty(t, out.Env, name)
		for k, rt := range out.Routes {
			assert.Error(t, rt.Err, "%s：%s", name, k)
			assert.Empty(t, rt.SecretIDs, "%s：%s", name, k)
		}
	}
	_, err := Import(map[string][]byte{ModelsFile: []byte(bad["apiKey 引用别的 provider 的密钥"])})
	assert.Error(t, err, "导入（PUT）时同样拒绝")
	_, err = Import(map[string][]byte{ModelsFile: []byte(bad["引用 git 密钥"])})
	assert.Error(t, err)

	// 合法：自己的密钥（未绑定主机）可环境变量降级；绑定主机的其它引用只挂到主机匹配的路由。
	ok := "providers:\n  x:\n    apiKey: \"${oryn:secret:omp/models/x/apiKey}\"\n" +
		"  custom:\n    baseUrl: https://llm.example.com\n    apiKey: \"${oryn:secret:omp/models/custom/apiKey}\"\n" +
		"    headers:\n      X-Extra: \"${oryn:secret:other/bound}\"\n    models:\n      - id: m\n        baseUrl: https://api.y.com/v1\n"
	out, err := Render(map[string][]byte{ModelsFile: []byte(ok)}, r)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ORYN_MODEL_KEY_X": "OWN"}, out.Env)
	assert.Equal(t, egress.Route{Origin: "https://llm.example.com", SecretIDs: []string{"c"}}, out.Routes["custom"])
	assert.Equal(t, egress.Route{Origin: "https://api.y.com", SecretIDs: []string{"c"}, HostBoundIDs: []string{"bound"}}, out.Routes["custom.m0"])
}

// 不带 Oryn 密钥的 provider 上游在公网时同样改写到出站代理（路由不绑定密钥），本机 / 内网上游维持直连；
// 只写了模型条目、没有 apiKey 与 baseUrl 的 provider 顶层不动（接收方清单也不列它）。
func TestKeylessRemoteProvidersRouted(t *testing.T) {
	yml := "providers:\n" +
		"  envform:\n    apiKey: MY_KEY\n    baseUrl: https://llm.example.com/v1\n" +
		"  openai:\n    apiKey: OPENAI_API_KEY\n" +
		"  bare:\n    baseUrl: https://bare.example.org\n    models:\n      - id: a\n        baseUrl: http://192.168.1.5:8000/v1\n" +
		"      - id: b\n        baseUrl: https://cloud.example.net/v1\n" +
		"  home:\n    baseUrl: http://gpu.local/v1\n" +
		"  anthropic:\n    models:\n      - id: x\n"
	out, err := RenderAt(map[string][]byte{ModelsFile: []byte(yml)}, fakeResolver{}, "127.0.0.1:9911")
	require.NoError(t, err)
	assert.Equal(t, map[string]egress.Route{
		"envform": {Origin: "https://llm.example.com"},
		"openai":  {Origin: "https://api.openai.com"},
		"bare":    {Origin: "https://bare.example.org"},
		"bare.m1": {Origin: "https://cloud.example.net"},
	}, out.Routes)
	var doc struct {
		Providers map[string]struct {
			BaseURL string `yaml:"baseUrl"`
			APIKey  string `yaml:"apiKey"`
			Models  []struct {
				BaseURL string `yaml:"baseUrl"`
			} `yaml:"models"`
		} `yaml:"providers"`
	}
	require.NoError(t, yaml.Unmarshal(out.Files[ModelsFile], &doc))
	p := doc.Providers
	assert.Equal(t, "http://127.0.0.1:9911/llm/envform/v1", p["envform"].BaseURL)
	assert.Equal(t, "MY_KEY", p["envform"].APIKey, "请求里的凭据由 omp 自己带上，代理原样转发")
	assert.Equal(t, "http://127.0.0.1:9911/llm/openai/v1", p["openai"].BaseURL)
	assert.Equal(t, "http://127.0.0.1:9911/llm/bare", p["bare"].BaseURL)
	assert.Equal(t, "http://192.168.1.5:8000/v1", p["bare"].Models[0].BaseURL, "内网上游维持直连")
	assert.Equal(t, "http://127.0.0.1:9911/llm/bare.m1/v1", p["bare"].Models[1].BaseURL)
	assert.Equal(t, "http://gpu.local/v1", p["home"].BaseURL)
	assert.Empty(t, p["anthropic"].BaseURL)
}

// OD5：provider 的模型条目 baseUrl 在另一台主机上：导入绑定的主机含它，经 egress 的请求能用上真实密钥。
func TestModelBaseURLOnOtherHostAuthenticates(t *testing.T) {
	var got string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "ok")
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	// 同一上游，provider 用 127.0.0.1、模型条目用 localhost：两个不同的主机名。
	yml := fmt.Sprintf("providers:\n  custom:\n    baseUrl: http://127.0.0.1:%s/api\n    apiKey: sk-real-key-0123456789\n"+
		"    models:\n      - id: m\n        baseUrl: http://localhost:%s/v2\n", u.Port(), u.Port())
	imp, err := Import(map[string][]byte{ModelsFile: []byte(yml)})
	require.NoError(t, err)
	name := ModelKeySecretName("custom")
	r := fakeResolver{name: {"sid", imp.Secrets[name], strings.Join(imp.SecretHosts[name], ",")}}
	out, err := Render(imp.Files, r)
	require.NoError(t, err)

	h := egress.NewHandler("orb-x", policyResolver{fakeResolver: r, pol: egress.Policy{Routes: out.Routes}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/llm/custom.m0/v2/chat", nil)
	req.Header.Set("Authorization", "Bearer "+Placeholder("sid"))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "Bearer sk-real-key-0123456789", got)
}

type policyResolver struct {
	fakeResolver
	egress.NoGateLookup
	egress.NoMemory
	egress.NoMCPAuth
	egress.NoHostedGit
	pol egress.Policy
}

func (p policyResolver) Policy() (egress.Policy, error)                   { return p.pol, nil }
func (p policyResolver) GitToken(string, string) (string, bool)           { return "", false }
func (p policyResolver) GitHubToken() (string, bool)                      { return "", false }
func (p policyResolver) GitHubTokenRejected(string)                       {}
func (p policyResolver) GitHubWriteBegin(egress.GitHubWrite) string       { return "" }
func (p policyResolver) GitHubWriteEnd(egress.GitHubWrite, int, []string) {}

// WebConsent：这里没有正向代理。
func (p policyResolver) WebConsent() error { return nil }

// 「会进 orb」的提示与真正的降级一致：列出的恰好是 Render 放进环境变量的那些；原因按能不能靠填地址解决来分。
func TestKeysInOrbMatchesRender(t *testing.T) {
	ref := func(k string) string { return "    apiKey: " + SecretRef(ModelKeySecretName(k)) + "\n" }
	models := "providers:\n"
	r := fakeResolver{}
	for i, k := range []string{"mistral", "tavily", "amazon-bedrock", "typesafe", "exa", "anthropic"} {
		models += "  " + k + ":\n" + ref(k)
		r[ModelKeySecretName(k)] = [3]string{"sec" + strconv.Itoa(i), "literal-" + k, ""}
	}
	models += "  written:\n    baseUrl: https://w.example.com/v1\n" + ref("written") + "  broken:\n    api: nope\n" + ref("broken") + "  own-env:\n    apiKey: MY_KEY\n"
	r[ModelKeySecretName("written")] = [3]string{"sw", "literal-w", ""}
	r[ModelKeySecretName("broken")] = [3]string{"sb", "literal-b", ""}

	got, err := KeysInOrb([]byte(models))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		ModelKeySecretName("mistral"): InOrbNoAddress, ModelKeySecretName("tavily"): InOrbSearch, ModelKeySecretName("amazon-bedrock"): InOrbSigned,
	}, got)
	out, err := Render(map[string][]byte{ModelsFile: []byte(models)}, r)
	require.NoError(t, err)
	assert.Len(t, out.Env, len(got))
	for name := range got {
		assert.Contains(t, out.Env, EnvFallbackName(strings.Split(name, "/")[2]))
	}
	assert.Equal(t, "https://api.typesafe.ai", out.Routes["typesafe"].Origin)

	got, err = KeysInOrb(nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}
