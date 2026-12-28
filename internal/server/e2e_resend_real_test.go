package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 控制面重启后网页用同一个键重发，用钉住的真实 omp 核对：每条消息让模型往文件里追加一行，行数就是执行次数。没有 omp 时跳过（CI 没有）。

var runRe = regexp.MustCompile(`RUN-(\w+)`)

// runLLM 对正文带 RUN-<名字> 的消息先调用一次 bash 往 file 追加名字，读到结果后停在 gate，放行才结束回合。
type runLLM struct {
	file  string
	mu    sync.Mutex
	gates map[string]chan struct{}
	ran   map[string]bool // 副作用已经发生、停在 gate
}

func (l *runLLM) gate(name string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gates[name] == nil {
		l.gates[name] = make(chan struct{})
	}
	return l.gates[name]
}

// openGate 同 gate：用例事先放行、不停在模型端的。
func (l *runLLM) openGate(name string) chan struct{} {
	g := l.gate(name)
	select {
	case <-g:
		l.mu.Lock()
		l.gates[name] = nil
		l.mu.Unlock()
		return l.gate(name)
	default:
		return g
	}
}

func (l *runLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	name, ran := "", false
	for _, m := range body.Messages {
		switch m.Role {
		case "user":
			if h := runRe.FindSubmatch(m.Content); h != nil {
				name, ran = string(h[1]), false
			}
		case "tool":
			ran = true
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	defer func() { _, _ = io.WriteString(w, "data: [DONE]\n\n") }()
	if name != "" && len(body.Tools) > 0 {
		if !ran {
			args, _ := json.Marshal(map[string]any{"command": "echo " + name + " >> '" + l.file + "'", "i": "x"})
			chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_" + name, "type": "function",
				"function": map[string]any{"name": "bash", "arguments": string(args)}}}}, nil)
			chunk(map[string]any{}, "tool_calls")
			return
		}
		hold := l.gate(name)
		l.mu.Lock()
		l.ran[name] = true
		l.mu.Unlock()
		select {
		case <-hold:
		case <-r.Context().Done():
			return
		}
	}
	chunk(map[string]any{"role": "assistant", "content": "done"}, "stop")
}

type resendRig struct {
	*stack
	llm      *runLLM
	id       string
	pid, hld string // omp 进程号的文件；存在时 omp 启动前等着
}

func newResendRig(t *testing.T) *resendRig {
	t.Helper()
	llm := &runLLM{file: filepath.Join(t.TempDir(), "ran"), gates: map[string]chan struct{}{}, ran: map[string]bool{}}
	r := newRealRig(t, llm)
	r.llm = llm
	return r
}

// newRealRig 起一套控制面与钉住的真实 omp，模型端由 llm 扮演。
func newRealRig(t *testing.T, llm http.Handler) *resendRig {
	t.Helper()
	coretest.PinnedOmp(t, "../..") // 没有时先跳过，不必起控制面
	return newRealRigOn(t, newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)}), llm)
}

// newRealRigOn 同 newRealRig，用给定的控制面。
func newRealRigOn(t *testing.T, s *stack, llm http.Handler) *resendRig {
	t.Helper()
	omp := coretest.SharedNatives(t, coretest.PinnedOmp(t, "../.."))
	dir := t.TempDir()
	r := &resendRig{stack: s, pid: filepath.Join(dir, "pid"), hld: filepath.Join(dir, "hold")}
	sc := &scene{}
	keepScene(t, s, sc, func() string { return r.id })
	srv := httptest.NewServer(sc.watch(llm))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	wrap := filepath.Join(dir, "omp")
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\nwhile [ -f '"+r.hld+"' ]; do sleep 0.02; done\necho $$ > '"+r.pid+"'\n"+
		"exec '"+omp+"' \"$@\"\n"), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap)
	e := &m16Env{stack: s}
	// apiKey 写环境变量名：不带 Oryn 密钥的本机上游不改写到出站代理（agentcfg.renderModels），omp 从一开始就直连假模型端
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: FAKE_MODEL_KEY\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text], contextWindow: 1000000, maxTokens: 1000}\n"+
		"      - {id: fake-advisor, name: Advisor, input: [text], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n", 200)
	return r
}

// create 建一条线程。
func (r *resendRig) create() {
	var created struct {
		Thread threadView `json:"thread"`
	}
	r.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
}

func (r *resendRig) count(name string) int {
	b, _ := os.ReadFile(r.llm.file)
	return strings.Count(string(b), name+"\n")
}

// send 保存一版草稿并带着它的认领、作为 cmd 用 key 发出；应答进返回的 chan。返回发出的帧，供重发。
func (r *resendRig) send(cmd, key, text string) (json.RawMessage, chan json.RawMessage) {
	r.t.Helper()
	d, err := r.srv.Threads.GetComposerDraft(context.Background(), r.id)
	require.NoError(r.t, err)
	res, err := r.srv.Threads.PutComposerDraft(context.Background(), r.id, threads.ComposerDraftInput{BaseRev: d.Rev, Text: text, Device: "devA"})
	require.NoError(r.t, err)
	frame := json.RawMessage(fmt.Sprintf(`{"type":%q,"message":%q,"orynDraft":{"rev":%d,"device":"devA","edited":false}}`, cmd, text, res.Draft.Rev))
	return frame, r.resend(key, frame)
}

func (r *resendRig) resend(key string, frame json.RawMessage) chan json.RawMessage {
	r.t.Helper()
	ch := make(chan json.RawMessage, 1)
	require.NoError(r.t, r.srv.Threads.CommandKeyed(context.Background(), r.id, key, frame, func(b json.RawMessage) { ch <- b }))
	return ch
}

func (r *resendRig) reply(ch chan json.RawMessage) (out struct {
	Success bool
	Code    string
	Error   json.RawMessage
}) {
	r.t.Helper()
	select {
	case b := <-ch:
		require.NoError(r.t, json.Unmarshal(b, &out))
	case <-time.After(60 * time.Second):
		r.t.Fatal("等不到应答")
	}
	return out
}

// ranAndHeld 等 name 的副作用发生、回合停在模型端。
func (r *resendRig) ranAndHeld(name string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		return r.llm.ran[name]
	}, 60*time.Second, 5*time.Millisecond, "%s 没有执行", name)
}

func resendRounds() int {
	if n, err := strconv.Atoi(os.Getenv("ORYN_RESEND_ROUNDS")); err == nil {
		return n
	}
	return 3
}

// Core 已经收到并执行了（副作用已发生、回合还没结束），控制面没等到应答就重启，网页连着重发两次：不再执行，应答照样成功。
// 之后 agent 进程也没了再重发：会话里有它，同样答成功、不再执行。
func TestE2EResendReceivedRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i := range resendRounds() {
		r.create() // 每轮一条新线程：同一条反复杀进程会用尽自动重启次数
		r.idle(r.id)
		name, key := fmt.Sprintf("a%d", i), fmt.Sprintf("resend-key-a%d", i)
		frame, _ := r.send("prompt", key, "RUN-"+name)
		r.ranAndHeld(name)
		r.restart()
		r.resend(key, frame)
		got := r.reply(r.resend(key, frame))
		assert.True(t, got.Success, "第 %d 轮：最后一次重发总有应答 %s %s", i, got.Code, got.Error)

		pid, _ := os.ReadFile(r.pid)
		if i%2 == 1 {
			n, err := strconv.Atoi(strings.TrimSpace(string(pid)))
			require.NoError(t, err)
			require.NoError(t, syscall.Kill(n, syscall.SIGKILL))
			require.Eventually(t, func() bool { b, _ := os.ReadFile(r.pid); return len(b) > 0 && string(b) != string(pid) }, 60*time.Second, 10*time.Millisecond)
			close(r.llm.gate(name))
			r.idle(r.id)
			r.restart()
			got = r.reply(r.resend(key, frame))
			assert.True(t, got.Success, "第 %d 轮 %s %s", i, got.Code, got.Error)
		} else {
			close(r.llm.gate(name))
		}
		r.idle(r.id)
		assert.Equal(t, 1, r.count(name), "第 %d 轮执行次数", i)
	}
}

// agent 冷启动途中发出、控制面重启：重发的那条恰好执行一次；紧接着正文相同的另一条（键不同）是新消息，也执行一次。
func TestE2EResendQueuedRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i := range resendRounds() {
		require.NoError(t, os.WriteFile(r.hld, nil, 0o600))
		r.create()
		name, key := fmt.Sprintf("q%d", i), fmt.Sprintf("resend-key-q%d", i)
		frame, ch := r.send("follow_up", key, "RUN-"+name) // 首条提示词的回合可能还在跑
		r.restart()
		assert.Empty(t, ch, "重启前没有应答")
		again := r.resend(key, frame)
		require.NoError(t, os.Remove(r.hld))
		got := r.reply(again)
		assert.True(t, got.Success, "%s", got.Error)
		close(r.llm.gate(name))
		r.idle(r.id)
		assert.Equal(t, 1, r.count(name), "第 %d 轮执行次数", i)

		_, twin := r.send("prompt", key+"-twin", "RUN-"+name)
		assert.True(t, r.reply(twin).Success)
		r.idle(r.id)
		assert.Equal(t, 2, r.count(name), "正文相同的另一条不能当成重复")
	}
}
