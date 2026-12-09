package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store"
)

var fakeagyBin string

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil))) // 迁移日志
	dir, err := os.MkdirTemp("", "agy-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fakeagyBin = filepath.Join(dir, "fakeagy")
	cmd := exec.Command("go", "build", "-o", fakeagyBin, "github.com/Lynricsy/Oryn/cmd/fakeagy")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fakeagy:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// env 是一个跑在 fakeagy 上的网关。
type env struct {
	t       *testing.T
	base    string
	script  string
	record  string
	st      *store.Store
	cfg     config.Antigravity
	svc     *Service
	srv     *httptest.Server
	applies atomic.Int32
	tune    func(*engine)
}

// envOption 调整配置块或引擎。
type envOption func(*env)

// withConfig 改配置块。
func withConfig(fn func(*config.Antigravity)) envOption { return func(e *env) { fn(&e.cfg) } }

// withEngine 在网关接请求之前调整引擎（缩短排队、调并发上限）。
func withEngine(fn func(*engine)) envOption { return func(e *env) { e.tune = fn } }

// newEnv 建网关（fakeagy 的脚本是 script），启用并登录。
func newEnv(t *testing.T, script string, opts ...envOption) *env {
	t.Helper()
	e := newBareEnv(t, script, opts...)
	e.enable()
	e.signIn()
	return e
}

// newBareEnv 建网关但不启用、不登录。
func newBareEnv(t *testing.T, script string, opts ...envOption) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{t: t, base: base, script: filepath.Join(base, "script.json"), record: filepath.Join(base, "record.jsonl")}
	if script == "" {
		script = "{}"
	}
	require.NoError(t, os.WriteFile(e.script, []byte(script), 0o600))
	wrapper := filepath.Join(base, "agy")
	require.NoError(t, os.WriteFile(wrapper, []byte(fmt.Sprintf("#!/bin/sh\nexport FAKEAGY_SCRIPT=%q FAKEAGY_RECORD=%q\nexec %q \"$@\"\n", e.script, e.record, fakeagyBin)), 0o755))
	st, err := store.Open(context.Background(), filepath.Join(base, "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	e.st = st
	e.cfg = config.Antigravity{
		Dir: filepath.Join(base, "antigravity"), AgyPath: wrapper, MaxSessions: 6,
		IdleTimeout: config.Duration(5 * time.Minute), HoldLimit: config.Duration(150 * time.Second),
		SessionTTL: config.Duration(336 * time.Hour), AllowHosts: []string{"*.googleapis.com"},
	}
	for _, o := range opts {
		o(e)
	}
	e.start()
	return e
}

// start 建（或重建）Service 与测试服务器。
func (e *env) start() {
	t := e.t
	svc, err := New(Config{
		Antigravity: e.cfg, Store: e.st, Version: "test",
		Apply:       func() { e.applies.Add(1) },
		HostOptions: host.Options{SkipSandbox: true, Log: slog.New(slog.NewTextHandler(io.Discard, nil))},
	})
	require.NoError(t, err)
	e.svc = svc
	if e.tune != nil && svc.eng != nil {
		e.tune(svc.eng)
	}
	h := svc.Handler()
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		orb := r.Header.Get("X-Test-Orb")
		if orb == "" {
			orb = "orb-1"
		}
		if orb != "none" {
			r = r.WithContext(egress.WithLLMCaller(r.Context(), egress.LLMCaller{OrbID: orb}))
		}
		h.ServeHTTP(w, r)
	}))
	srv, s := e.srv, svc
	t.Cleanup(func() {
		srv.Close()
		s.Close()
	})
}

// restart 关掉 Service 再用同一目录与库建一个（模拟 orynd 重启）。
func (e *env) restart() {
	e.srv.Close()
	e.svc.Close()
	e.start()
}

func (e *env) enable() {
	_, err := e.svc.UpdateSettings(context.Background(), agyapi.SettingsPatch{AcknowledgeRisk: new(true), Enabled: new(true)})
	require.NoError(e.t, err)
}

func (e *env) signIn() {
	t := e.t
	ctx := context.Background()
	ls, err := e.svc.BeginLogin(ctx)
	require.NoError(t, err)
	require.Contains(t, ls.URL, "https://accounts.google.com/")
	st, err := e.svc.FinishLogin(ctx, ls.LoginID, "good-code")
	require.NoError(t, err)
	require.Equal(t, agyapi.AccountOK, st.Account.State)
	require.True(t, e.svc.Active())
}

// eng 返回网关的引擎。
func (e *env) eng() *engine { return e.svc.eng }

// ---- 请求 ----

type msg = map[string]any

func sysMsg() msg          { return msg{"role": "system", "content": "You are a test assistant."} }
func userMsg(s string) msg { return msg{"role": "user", "content": s} }
func asstMsg(content string, calls ...conv.ToolCall) msg {
	m := msg{"role": "assistant", "content": content}
	if len(calls) > 0 {
		m["tool_calls"] = calls
	}
	return m
}
func toolMsg(id, content string) msg {
	return msg{"role": "tool", "tool_call_id": id, "content": content}
}

var readTool = msg{"type": "function", "function": msg{"name": "read", "description": "Read a file",
	"parameters": msg{"type": "object", "properties": msg{"path": msg{"type": "string"}}}}}

func chatReq(msgs ...msg) msg {
	return msg{"model": "gemini-4-carbon", "stream": true, "stream_options": msg{"include_usage": true}, "messages": msgs, "tools": []msg{readTool}}
}

// result 是一次响应解析后的样子。
type result struct {
	status    int
	header    http.Header
	content   string
	reasoning string
	calls     []conv.ToolCall
	finish    string
	usage     *conv.Usage
	errBody   *conv.ErrorDetail
	done      bool
}

func (e *env) chat(req msg) *result { return e.chatAs("orb-1", "conv-1", req) }

func (e *env) chatAs(orb, session string, req msg) *result {
	e.t.Helper()
	resp := e.post(context.Background(), orb, session, req)
	defer resp.Body.Close()
	return parseResponse(e.t, resp)
}

func (e *env) post(ctx context.Context, orb, session string, req any) *http.Response {
	e.t.Helper()
	raw, err := json.Marshal(req)
	require.NoError(e.t, err)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, e.srv.URL+"/v1/chat/completions", strings.NewReader(string(raw)))
	require.NoError(e.t, err)
	hr.Header.Set("X-Test-Orb", orb)
	if session != "" {
		hr.Header.Set(sessionHeader, session)
	}
	resp, err := http.DefaultClient.Do(hr)
	require.NoError(e.t, err)
	return resp
}

func parseResponse(t *testing.T, resp *http.Response) *result {
	t.Helper()
	r := &result{status: resp.StatusCode, header: resp.Header}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		var body struct {
			Error   *conv.ErrorDetail `json:"error"`
			Choices []struct {
				Message struct {
					Content          *string         `json:"content"`
					ReasoningContent string          `json:"reasoning_content"`
					ToolCalls        []conv.ToolCall `json:"tool_calls"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *conv.Usage `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(raw, &body), string(raw))
		r.errBody, r.usage = body.Error, body.Usage
		if len(body.Choices) > 0 {
			c := body.Choices[0]
			if c.Message.Content != nil {
				r.content = *c.Message.Content
			}
			r.reasoning, r.calls, r.finish = c.Message.ReasoningContent, c.Message.ToolCalls, c.FinishReason
		}
		return r
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		if line == "[DONE]" {
			r.done = true
			break
		}
		var ch struct {
			conv.Chunk
			Error *conv.ErrorDetail `json:"error"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &ch), line)
		if ch.Error != nil {
			r.errBody = ch.Error
			continue
		}
		if ch.Usage != nil {
			r.usage = ch.Usage
		}
		for _, c := range ch.Choices {
			r.content += c.Delta.Content
			r.reasoning += c.Delta.ReasoningContent
			for _, tc := range c.Delta.ToolCalls {
				r.calls = append(r.calls, conv.ToolCall{ID: tc.ID, Type: tc.Type, Function: tc.Function})
			}
			if c.FinishReason != nil {
				r.finish = *c.FinishReason
			}
		}
	}
	return r
}

// ---- fakeagy 收到的帧 ----

type frame struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (e *env) frames(method string) []json.RawMessage {
	e.t.Helper()
	raw, err := os.ReadFile(e.record)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(e.t, err)
	var out []json.RawMessage
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var f frame
		if json.Unmarshal([]byte(line), &f) == nil && f.Method == method {
			out = append(out, f.Params)
		}
	}
	return out
}

// promptTexts 是每条 session/prompt 的文本（文本块相连）。
func (e *env) promptTexts() []string {
	var out []string
	for _, p := range e.frames("session/prompt") {
		var v struct {
			Prompt []struct {
				Type, Text, MimeType string
			} `json:"prompt"`
		}
		require.NoError(e.t, json.Unmarshal(p, &v))
		var b strings.Builder
		for _, blk := range v.Prompt {
			if blk.Type == "text" {
				b.WriteString(blk.Text)
			} else {
				fmt.Fprintf(&b, "[%s %s]", blk.Type, blk.MimeType)
			}
		}
		out = append(out, b.String())
	}
	return out
}

// onlySession 返回唯一的会话。
func (e *env) onlySession() *session {
	e.t.Helper()
	g := e.eng()
	g.mu.Lock()
	defer g.mu.Unlock()
	require.Len(e.t, g.sessions, 1)
	for _, s := range g.sessions {
		return s
	}
	return nil
}

func eventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, 10*time.Second, 10*time.Millisecond, msg)
}

func TestSmoke(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"HELLO","steps":[{"thought":"thinking hard","chunk":4},{"text":"Hello, world!","chunk":3}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("HELLO there")))
	require.Equal(t, http.StatusOK, r.status)
	require.Equal(t, "Hello, world!", r.content)
	require.Equal(t, "thinking hard", r.reasoning)
	require.Equal(t, "stop", r.finish)
	require.NotNil(t, r.usage)
	require.True(t, r.done)
}
