package relayroute

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
)

// TestMain 让测试二进制兼任假 Core：网关以 `<omp> auth-gateway stdio` 启动它。
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "auth-gateway" && os.Args[2] == "stdio" {
		os.Exit(fakeCoreGateway())
	}
	os.Exit(m.Run())
}

// fakeCoreGateway 按 `omp auth-gateway stdio` 的 JSON 行协议应答：读 PI_CODING_AGENT_DIR 下渲染好的 models.yml，
// 把 `provider/id` 的请求以 provider 的 baseUrl 与 apiKey（占位符）转发出去，应答体里带上本进程 pid。
// model 为 `crash/now` 时直接退出（模拟子进程崩溃）。
func fakeCoreGateway() int {
	raw, err := os.ReadFile(filepath.Join(os.Getenv("PI_CODING_AGENT_DIR"), agentcfg.ModelsFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "no models.yml:", err)
		return 2
	}
	var doc modelsDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return 2
	}
	var mu sync.Mutex
	out := json.NewEncoder(os.Stdout)
	emit := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = out.Encode(v)
	}
	emit(map[string]any{"ready": true, "version": "fake"})
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 32<<20)
	var wg sync.WaitGroup
	for sc.Scan() {
		var req struct {
			ID   int64          `json:"id"`
			Path string         `json:"path"`
			Body map[string]any `json:"body"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		sel, _ := req.Body["model"].(string)
		if sel == "crash/now" {
			os.Exit(3)
		}
		wg.Go(func() {
			pk, id, _ := strings.Cut(sel, "/")
			prov := doc.Providers[pk]
			req.Body["model"] = id
			b, _ := json.Marshal(req.Body)
			hr, _ := http.NewRequest(http.MethodPost, prov.BaseURL+"/chat/completions", bytes.NewReader(b))
			hr.Header.Set("Authorization", "Bearer "+prov.APIKey)
			resp, err := http.DefaultClient.Do(hr)
			if err != nil {
				emit(map[string]any{"id": req.ID, "status": 502, "body": map[string]any{"error": err.Error()}})
				return
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			var parsed map[string]any
			_ = json.Unmarshal(body, &parsed)
			if parsed == nil {
				parsed = map[string]any{"raw": string(body)}
			}
			parsed["pid"] = os.Getpid()
			if req.Body["stream"] == true {
				emit(map[string]any{"id": req.ID, "status": resp.StatusCode, "body": "data: [DONE]\n\n"})
				return
			}
			emit(map[string]any{"id": req.ID, "status": resp.StatusCode, "body": parsed})
		})
	}
	wg.Wait()
	return 0
}

const gwKey = "sk-gw-REAL-0123456789"

// gwEnv 是一套带假上游的网关：上游回显收到的 Authorization 与请求体里的 model。
type gwEnv struct {
	home  *agentcfg.Home
	vault *secrets.Vault
	g     *Gateway
	up    *httptest.Server
	mu    sync.Mutex
	auth  []string
}

func newGwEnv(t *testing.T) *gwEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	e := &gwEnv{vault: secrets.NewVault(st, box)}
	e.home, err = agentcfg.NewHome(t.TempDir())
	require.NoError(t, err)
	e.up = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		e.mu.Lock()
		e.auth = append(e.auth, r.Header.Get("Authorization"))
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "model": body["model"],
			"effort": body["reasoning_effort"], "echo": r.Header.Get("Authorization")})
	}))
	t.Cleanup(e.up.Close)
	e.putModels(t, "m1")
	exe, err := os.Executable()
	require.NoError(t, err)
	e.g = New(e.home, e.vault, nil).Gateway(exe)
	e.g.readyTimeout = 10 * time.Second
	t.Cleanup(e.g.Close)
	return e
}

// putModels 写控制面的 models.yml（模型 id 不同即配置不同）。
func (e *gwEnv) putModels(t *testing.T, model string) {
	t.Helper()
	models := "providers:\n  oai:\n    baseUrl: " + e.up.URL + "/v1\n    api: openai-completions\n    apiKey: " + gwKey +
		"\n    models:\n      - id: " + model + "\n"
	_, err := e.home.Put(context.Background(), agentcfg.ModelsFile, []byte(models), 0, e.vault)
	require.NoError(t, err)
}
func (e *gwEnv) do(t *testing.T, model string, extra map[string]any) (memory.GatewayReply, map[string]any) {
	t.Helper()
	body := map[string]any{"model": model, "messages": []any{}}
	for k, v := range extra {
		body[k] = v
	}
	b, err := json.Marshal(body)
	require.NoError(t, err)
	r, err := e.g.Do(context.Background(), "/v1/chat/completions", b)
	require.NoError(t, err)
	var out map[string]any
	if r.ContentType == "application/json" {
		require.NoError(t, json.Unmarshal(r.Body, &out), string(r.Body))
	}
	return r, out
}

// 请求经回环 egress 到上游：egress 注入真实密钥、应答里回显的密钥被脱敏；同一配置复用同一个子进程。
func TestGatewayForwardsThroughEgress(t *testing.T) {
	e := newGwEnv(t)
	r, out := e.do(t, "oai/m1", map[string]any{"reasoning_effort": "high"})
	assert.Equal(t, http.StatusOK, r.Status)
	assert.Equal(t, "/v1/chat/completions", out["path"])
	assert.Equal(t, "m1", out["model"])
	assert.Equal(t, "high", out["effort"])
	e.mu.Lock()
	assert.Equal(t, []string{"Bearer " + gwKey}, e.auth, "上游收到真实密钥")
	e.mu.Unlock()
	assert.NotContains(t, string(r.Body), gwKey, "应答里回显的密钥被脱敏")

	_, again := e.do(t, "oai/m1", nil)
	assert.Equal(t, out["pid"], again["pid"], "同一配置复用子进程")

	// 流式应答是 SSE 文本
	r, _ = e.do(t, "oai/m1", map[string]any{"stream": true})
	assert.Equal(t, "text/event-stream", r.ContentType)
	assert.Equal(t, "data: [DONE]\n\n", string(r.Body))
}

// models.yml 变了换新子进程；子进程崩溃后的下一个请求自动重起；空闲到点退出后下一个请求再起；Close 之后失败。
func TestGatewayLifecycle(t *testing.T) {
	e := newGwEnv(t)
	_, first := e.do(t, "oai/m1", nil)

	e.putModels(t, "m2")
	_, second := e.do(t, "oai/m2", nil)
	assert.NotEqual(t, first["pid"], second["pid"], "配置变了换新进程")

	_, err := e.g.Do(context.Background(), "/v1/chat/completions", []byte(`{"model":"crash/now"}`))
	require.Error(t, err)
	_, third := e.do(t, "oai/m2", nil)
	assert.NotEqual(t, second["pid"], third["pid"], "崩溃后重起")

	e.g.mu.Lock()
	p := e.g.proc
	e.g.idle = 50 * time.Millisecond
	p.idle.Reset(e.g.idle)
	e.g.mu.Unlock()
	require.Eventually(t, func() bool {
		e.g.mu.Lock()
		defer e.g.mu.Unlock()
		return e.g.proc == nil
	}, 5*time.Second, 10*time.Millisecond, "空闲到点退役")
	require.Eventually(t, func() bool {
		_, err := os.Stat(p.tmp)
		return os.IsNotExist(err)
	}, 10*time.Second, 10*time.Millisecond, "子进程退出后删除临时 HOME")
	_, fourth := e.do(t, "oai/m2", nil)
	assert.NotEqual(t, third["pid"], fourth["pid"])

	e.g.Close()
	_, err = e.g.Do(context.Background(), "/v1/chat/completions", []byte(`{"model":"oai/m2"}`))
	assert.Error(t, err)
}
