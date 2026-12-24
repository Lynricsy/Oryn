package modelcat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

const fakeOutput = `{"models":[
{"provider":"anthropic","kind":"chat","id":"claude-fable-5","selector":"anthropic/claude-fable-5","name":"Claude Fable 5","contextWindow":1000000,"maxTokens":128000,"reasoning":true,"thinking":["low","medium","high","xhigh","max"],"input":["text","image"],"cost":{"cacheRead":1,"cacheWrite":12.5,"input":10,"output":50},"pricingStatus":"fixed","extra":"忽略"},
{"provider":"openai","kind":"embedding","id":"text-embedding-3-small","selector":"openai/text-embedding-3-small","name":"Embedding","contextWindow":8191,"maxTokens":0,"reasoning":false,"thinking":null,"input":["text"]}
]}`

func newHome(t *testing.T) *agentcfg.Home {
	t.Helper()
	h, err := agentcfg.NewHome(t.TempDir())
	require.NoError(t, err)
	return h
}

func writeFile(t *testing.T, h *agentcfg.Home, rel, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(h.Dir(), rel), []byte(content), 0o600))
}

// counter 是计数的假 Run：每次返回 out（fail 为真时失败）。
type counter struct {
	n    atomic.Int32
	fail atomic.Bool
	gate chan struct{} // 非 nil 时运行前等它关闭
}

func (f *counter) run(ctx context.Context, home string) ([]byte, []byte, error) {
	f.n.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	if f.fail.Load() {
		return nil, []byte("boom\n"), errors.New("exit status 1")
	}
	return []byte(fakeOutput), nil, nil
}

func TestFakeOmpScript(t *testing.T) {
	t.Setenv("ORYN_LEAK", "1")
	h := newHome(t)
	writeFile(t, h, agentcfg.ModelsFile, "providers:\n  custom:\n    baseUrl: https://api.example.com/v1\n    apiKey: MY_KEY\n")
	writeFile(t, h, agentcfg.ConfigFile, "modelRoles:\n  default: anthropic/claude-fable-5\n")
	dir := t.TempDir()
	homeFile := filepath.Join(dir, "home")
	script := `#!/bin/sh
[ "$*" = "models --json --kind all" ] || { echo "bad args: $*" >&2; exit 2; }
[ "$PI_CODING_AGENT_DIR" = "$HOME/.omp/agent" ] || { echo "bad agent dir" >&2; exit 3; }
[ -f "$PI_CODING_AGENT_DIR/models.yml" ] && [ -f "$PI_CODING_AGENT_DIR/config.yml" ] || { echo "missing config" >&2; exit 3; }
[ -z "$ORYN_LEAK" ] || { echo "env leaked" >&2; exit 4; }
[ "$(pwd -P)" = "$(cd "$HOME" && pwd -P)" ] || { echo "bad cwd" >&2; exit 5; }
printf '%s' "$HOME" > '` + homeFile + `'
echo "注意：provider custom 发现失败" >&2
cat <<'EOF'
` + fakeOutput + `
EOF
`
	omp := filepath.Join(dir, "omp")
	require.NoError(t, os.WriteFile(omp, []byte(script), 0o755))

	c := New(Config{OmpPath: omp}, h, nil)
	r, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.False(t, r.Stale)
	assert.WithinDuration(t, time.Now(), r.FetchedAt, time.Minute)
	assert.Equal(t, []string{"注意：provider custom 发现失败"}, r.Warnings)
	require.Len(t, r.Models, 2)
	assert.Equal(t, Model{
		Provider: "anthropic", ID: "claude-fable-5", Selector: "anthropic/claude-fable-5", Name: "Claude Fable 5", Kind: "chat",
		ContextWindow: 1000000, MaxTokens: 128000, Reasoning: true,
		Thinking: []string{"low", "medium", "high", "xhigh", "max"}, Input: []string{"text", "image"},
		Cost:          &Cost{Input: 10, Output: 50, CacheRead: 1, CacheWrite: 12.5},
		PricingStatus: "fixed",
	}, r.Models[0])
	assert.Nil(t, r.Models[1].Thinking)
	assert.Nil(t, r.Models[1].Cost)
	assert.Equal(t, "embedding", r.Models[1].Kind)

	tmpHome, err := os.ReadFile(homeFile)
	require.NoError(t, err)
	require.NotEmpty(t, tmpHome)
	assert.NoDirExists(t, string(tmpHome), "临时 HOME 用完即删")
}

func TestParseErrors(t *testing.T) {
	_, err := parse([]byte(`{"items":[]}`))
	assert.ErrorContains(t, err, "models")
	_, err = parse([]byte(`not json`))
	assert.Error(t, err)
	m, err := parse([]byte(`{"models":[]}`))
	require.NoError(t, err)
	assert.Empty(t, m)
}

// thinkingDefault 三态：有档位、Core 报告 null（已知没有）、旧版 Core 不输出（未知）；落盘缓存往返后不变。
func TestThinkingDefaultReported(t *testing.T) {
	models, err := parse([]byte(`{"models":[
{"provider":"p","id":"a","thinkingDefault":"medium"},
{"provider":"p","id":"b","thinkingDefault":null},
{"provider":"p","id":"c"}]}`))
	require.NoError(t, err)
	want := []ReportedLevel{{Set: true, Value: "medium"}, {Set: true}, {}}
	got := func(ms []Model) []ReportedLevel {
		out := make([]ReportedLevel, len(ms))
		for i := range ms {
			out[i] = ms[i].ThinkingDefault
		}
		return out
	}
	assert.Equal(t, want, got(models))
	b, err := json.Marshal(models)
	require.NoError(t, err)
	var back []Model
	require.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, want, got(back), "落盘缓存往返")
}

// 运行期间模型请求经本机回环 egress 代理注入真实密钥；临时 HOME 里只有占位符；运行后代理关闭。
func TestEgressDuringRun(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	vault := secrets.NewVault(st, box)
	meta, err := vault.Put(t.Context(), agentcfg.ModelKeySecretName("acme"), secrets.ModeProxy, "sk-real", nil)
	require.NoError(t, err)

	var gotAuth atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization") + " " + r.URL.Path)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	t.Cleanup(upstream.Close)

	h := newHome(t)
	writeFile(t, h, agentcfg.ModelsFile, "providers:\n  acme:\n    baseUrl: "+upstream.URL+"/v1\n    apiKey: "+agentcfg.SecretRef(agentcfg.ModelKeySecretName("acme"))+"\n")

	var baseURL, apiKey string
	run := func(ctx context.Context, home string) ([]byte, []byte, error) {
		b, err := os.ReadFile(filepath.Join(AgentDir(home), agentcfg.ModelsFile))
		if err != nil {
			return nil, nil, err
		}
		var doc struct {
			Providers map[string]struct {
				BaseURL string `yaml:"baseUrl"`
				APIKey  string `yaml:"apiKey"`
			} `yaml:"providers"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, nil, err
		}
		baseURL, apiKey = doc.Providers["acme"].BaseURL, doc.Providers["acme"].APIKey
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, nil, errors.New(resp.Status)
		}
		return []byte(fakeOutput), nil, nil
	}

	c := New(Config{Run: run}, h, vault)
	r, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.Len(t, r.Models, 2)
	assert.Equal(t, agentcfg.Placeholder(meta.ID), apiKey, "临时 HOME 里只有占位符")
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+/llm/acme/v1$`, baseURL)
	assert.Equal(t, "Bearer sk-real /v1/models", gotAuth.Load())

	_, err = http.Get(baseURL + "/models")
	assert.Error(t, err, "运行结束后代理已关闭")
}

// 模型目录不要求数据同意，只能查询目录，不能借它调用付费模型或 Stencil 辅助服务。
func TestManagedProviderDiscoveryOnly(t *testing.T) {
	var calls atomic.Int32
	c := New(Config{
		Builtins: func() []agentcfg.BuiltinProvider {
			return []agentcfg.BuiltinProvider{{Key: "stencil", Node: map[string]any{"transport": "pi-native", "apiKey": "oryn-managed-stencil"}}}
		},
		ProviderHandler: func(key string) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "stencil", key)
				assert.Equal(t, "/v1/pi/models", r.URL.Path)
				w.WriteHeader(http.StatusOK)
			})
		},
		Run: func(ctx context.Context, home string) ([]byte, []byte, error) {
			b, err := os.ReadFile(filepath.Join(AgentDir(home), agentcfg.ModelsFile))
			if err != nil {
				return nil, nil, err
			}
			var doc struct {
				Providers map[string]map[string]string `yaml:"providers"`
			}
			if err := yaml.Unmarshal(b, &doc); err != nil {
				return nil, nil, err
			}
			for _, tc := range []struct {
				method, path string
				want         int
			}{
				{"GET", "/v1/pi/models", http.StatusOK},
				{"POST", "/v1/pi/models", http.StatusForbidden},
				{"POST", "/v1/search", http.StatusForbidden},
				{"GET", "/v1/tunnel", http.StatusForbidden},
			} {
				req, err := http.NewRequestWithContext(ctx, tc.method, doc.Providers["stencil"]["baseUrl"]+tc.path, nil)
				if err != nil {
					return nil, nil, err
				}
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					return nil, nil, err
				}
				_ = res.Body.Close()
				assert.Equal(t, tc.want, res.StatusCode, "%s %s", tc.method, tc.path)
			}
			return []byte(fakeOutput), nil, nil
		},
	}, newHome(t), nil)
	_, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.EqualValues(t, 1, calls.Load())
}

func TestCacheKeyFollowsConfig(t *testing.T) {
	h := newHome(t)
	writeFile(t, h, agentcfg.ModelsFile, "providers:\n  custom:\n    baseUrl: https://a.example.com/v1\n    apiKey: KEY_A\n")
	f := &counter{}
	c := New(Config{Run: f.run}, h, nil)

	key1, _, err := c.loadConfig()
	require.NoError(t, err)
	key1b, _, err := c.loadConfig()
	require.NoError(t, err)
	assert.Equal(t, key1, key1b, "配置不变时缓存键稳定")

	_, err = c.Get(t.Context(), false)
	require.NoError(t, err)
	_, err = c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.EqualValues(t, 1, f.n.Load(), "键不变且未过期：命中缓存")

	writeFile(t, h, agentcfg.ModelsFile, "providers:\n  custom:\n    baseUrl: https://b.example.com/v1\n    apiKey: KEY_A\n")
	key2, _, err := c.loadConfig()
	require.NoError(t, err)
	assert.NotEqual(t, key1, key2, "models.yml 变了，缓存键随之变化")
	r, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.False(t, r.Stale)
	assert.EqualValues(t, 2, f.n.Load())

	writeFile(t, h, agentcfg.ConfigFile, "modelRoles:\n  default: openai/gpt\n")
	_, err = c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.EqualValues(t, 3, f.n.Load(), "config.yml 也进入缓存键")

	_, err = c.Get(t.Context(), true)
	require.NoError(t, err)
	assert.EqualValues(t, 4, f.n.Load(), "force 总是重跑")
}

func TestConcurrentGetsRunOnce(t *testing.T) {
	f := &counter{gate: make(chan struct{})}
	c := New(Config{Run: f.run}, newHome(t), nil)
	var wg sync.WaitGroup
	results := make([]Result, 10)
	errs := make([]error, 10)
	for i := range 10 {
		wg.Go(func() { results[i], errs[i] = c.Get(t.Context(), false) })
	}
	time.Sleep(100 * time.Millisecond)
	close(f.gate)
	wg.Wait()
	assert.EqualValues(t, 1, f.n.Load())
	for i := range 10 {
		require.NoError(t, errs[i])
		assert.Len(t, results[i].Models, 2)
		assert.False(t, results[i].Stale)
	}
}

func TestFailureReturnsStale(t *testing.T) {
	f := &counter{}
	f.fail.Store(true)
	c := New(Config{Run: f.run}, newHome(t), nil)
	_, err := c.Get(t.Context(), false)
	require.Error(t, err, "从未成功过：返回错误")
	assert.ErrorContains(t, err, "boom")

	f.fail.Store(false)
	good, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	require.False(t, good.Stale)

	f.fail.Store(true)
	r, err := c.Get(t.Context(), true)
	require.NoError(t, err)
	assert.True(t, r.Stale)
	assert.Equal(t, good.Models, r.Models)
	assert.Equal(t, good.FetchedAt, r.FetchedAt)
	require.NotEmpty(t, r.Warnings)
	assert.Contains(t, r.Warnings[len(r.Warnings)-1], "刷新模型目录失败")
	assert.EqualValues(t, 3, f.n.Load())

	again, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.False(t, again.Stale, "失败不覆盖上一份结果")
	assert.Empty(t, again.Warnings, "回退时附加的说明不污染缓存")
}

// 落盘的结果在重启后立即返回（Stale），同时后台按当前配置重跑；过期结果同理。
func TestDiskCacheAndTTL(t *testing.T) {
	h := newHome(t)
	cacheDir := filepath.Join(t.TempDir(), "model-catalog")
	first := &counter{}
	_, err := New(Config{Run: first.run, CacheDir: cacheDir}, h, nil).Get(t.Context(), false)
	require.NoError(t, err)
	fi, err := os.Stat(filepath.Join(cacheDir, cacheFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	f := &counter{gate: make(chan struct{})}
	c := New(Config{Run: f.run, CacheDir: cacheDir, TTL: time.Hour}, h, nil)
	r, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.True(t, r.Stale, "重启后的磁盘结果在重跑前标 Stale")
	assert.Len(t, r.Models, 2)
	close(f.gate)
	require.Eventually(t, func() bool {
		r, err := c.Get(t.Context(), false)
		return err == nil && !r.Stale
	}, 5*time.Second, 10*time.Millisecond)
	assert.EqualValues(t, 1, f.n.Load())

	// 磁盘缓存的键与当前配置不符：阻塞重跑而不是返回旧目录
	writeFile(t, h, agentcfg.ModelsFile, "providers: {}\n")
	g := &counter{}
	r, err = New(Config{Run: g.run, CacheDir: cacheDir}, h, nil).Get(t.Context(), false)
	require.NoError(t, err)
	assert.False(t, r.Stale)
	assert.EqualValues(t, 1, g.n.Load())

	// 过期：先回旧结果，后台重跑
	e := &counter{}
	ce := New(Config{Run: e.run, TTL: time.Nanosecond}, h, nil)
	_, err = ce.Get(t.Context(), false)
	require.NoError(t, err)
	r, err = ce.Get(t.Context(), false)
	require.NoError(t, err)
	assert.True(t, r.Stale)
	require.Eventually(t, func() bool {
		ce.mu.Lock()
		defer ce.mu.Unlock()
		return e.n.Load() == 2 && ce.inflight == nil
	}, 5*time.Second, 10*time.Millisecond)
}

// stderr 取自 omp 19.8.11 的 `models --json --kind all` 原文（枚举列表有删减）。
func TestCheckModels(t *testing.T) {
	const (
		one  = "Warning: models.yml validation failed — custom providers disabled\nFailed to load config file models, Schema error: providers.b.api: must be \"openai-completions\" or \"typesafe\" (was \"openai-complet\")\n"
		many = "Warning: models.yml validation failed — custom providers disabled\nFailed to load config file models, Schema error: \n  - providers.b.models.0.id: must be a string (was missing)\n  - providers.x y: must be an object (was a string)\n"
		skip = "Warning: Unknown compat key in /tmp/x/models.yml: providers.c.compat.zork (configuration still loaded).\nWarning: models.yml validation failed — the entries named below were skipped\n" +
			"Failed to load config file models, Validate(models) error: Provider b: \"baseUrl\" is required when defining custom models. Its declared models were skipped.\nProvider c, model m-d: invalid contextWindow The model was skipped.\n"
	)
	cases := map[string][]string{
		"": nil,
		"注意：provider custom 发现失败\n": nil,
		one:  {`providers.b.api: must be "openai-completions" or "typesafe" (was "openai-complet")`},
		many: {"providers.b.models.0.id: must be a string (was missing)", "providers.x y: must be an object (was a string)"},
		skip: {`Provider b: "baseUrl" is required when defining custom models. Its declared models were skipped.`, "Provider c, model m-d: invalid contextWindow The model was skipped."},
	}
	var stderr string
	var fail error
	runs := 0
	c := New(Config{Run: func(_ context.Context, home string) ([]byte, []byte, error) {
		runs++
		b, err := os.ReadFile(filepath.Join(AgentDir(home), agentcfg.ModelsFile))
		if err != nil || len(b) == 0 {
			return nil, nil, errors.New("没有写入 models.yml")
		}
		return []byte(fakeOutput), []byte(stderr), fail
	}}, newHome(t), nil)
	i := 0
	for in, want := range cases {
		i++
		body := fmt.Appendf(nil, "providers: {p%d: {}}\n", i)
		stderr, fail, runs = in, errors.New("boom"), 0
		assert.Empty(t, c.CheckModels(body), "没跑成：不报错")
		fail = nil
		assert.Equal(t, want, c.CheckModels(body), in)
		assert.Equal(t, want, c.CheckModels(body), in)
		assert.Equal(t, 2, runs, "没跑成的不缓存，跑成的同一份正文只跑一次")
	}
}

// 一项写错不能让目录丢掉其余的模型服务：停用写错的再列一次，原来的报错留作提示。
func TestCatalogKeepsOtherProviders(t *testing.T) {
	h := newHome(t)
	writeFile(t, h, agentcfg.ModelsFile, "providers:\n  b:\n    baseUrl: https://b.example.com/v1\n    api: zz\n    models: [{id: m}]\n  c:\n    baseUrl: https://c.example.com/v1\n    models: [{id: m}]\n")
	runs := 0
	c := New(Config{Run: func(_ context.Context, home string) ([]byte, []byte, error) {
		runs++
		b, err := os.ReadFile(filepath.Join(AgentDir(home), agentcfg.ModelsFile))
		if err != nil {
			return nil, nil, err
		}
		if strings.Contains(string(b), "zz") {
			return []byte(`{"models":[]}`), []byte("Warning: models.yml validation failed — custom providers disabled\nFailed to load config file models, Schema error: providers.b.api: must be X\n"), nil
		}
		return []byte(fakeOutput), nil, nil
	}}, h, nil)
	r, err := c.Get(t.Context(), false)
	require.NoError(t, err)
	assert.Equal(t, 2, runs)
	assert.NotEmpty(t, r.Models)
	assert.Contains(t, strings.Join(r.Warnings, "\n"), "providers.b.api: must be X")
}

// 各次运行共用一份原生库；解压到一半被杀的那次只清掉自己的半成品，不动别的进程正在写的。
func TestNativesSharedAcrossRuns(t *testing.T) {
	cache, bin := t.TempDir(), filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/sh
d="$PI_NATIVES_DIR/1.0/embedded-ab"
mkdir -p "$d"
[ -e "$d/n.node" ] && { echo '{"models":[]}'; exit 0; }
: > "$d/n.node.tmp.$$.1"
: > "$d/n.node.tmp.999999999.1"
exec sleep 30
`), 0o755))
	c := New(Config{OmpPath: bin, CacheDir: cache}, newHome(t), nil)
	run := func(d time.Duration) error {
		home, err := newTempHome()
		require.NoError(t, err)
		defer func() { _ = os.RemoveAll(home) }()
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		_, _, err = c.runOmp(ctx, home)
		return err
	}
	dir := filepath.Join(cache, "natives", "1.0", "embedded-ab")
	require.Error(t, run(500*time.Millisecond))
	left, err := filepath.Glob(filepath.Join(dir, "*"))
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dir, "n.node.tmp.999999999.1")}, left)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "n.node"), nil, 0o600))
	assert.NoError(t, run(10*time.Second), "HOME 不同也用已有的那份")
}
