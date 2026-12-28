package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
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

// 协调者中止线程时怎样判断主人有没有参与（threads/segsource.go），在真实的控制面、orbd 与钉住的 omp 上验证；模型端是假的，
// 提示词里的 HOLD-<名字> 与自动续跑的消息（名字依次为 resume1、resume2…）让回复停在半途。
// 没有钉住的 omp 时跳过（CI 没有）。

// holdLLM 是假模型端。
type holdLLM struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
	seen  map[string]int // 名字 → 带着它的请求数
	last  []byte         // 最近一次主会话请求的正文
	// calls 是带着某个名字的请求依次要发起的工具调用（{"name", "arguments"}），发完才回「done」；{"batch": […]} 一次并行发起几个。
	calls map[string][]map[string]any
	// say 是带着某个名字的请求的回答，没有时回「done」。
	say map[string]string
	// side 是正文带 SIDE-HOLD 的长旁路请求（没有工具：压缩上下文；起标题的只带开头几千字，不算）收到的次数；它们一直停着，直到 Core 取消。
	side int
}

var holdRe = regexp.MustCompile(`HOLD-([a-z0-9]+)`)

func (l *holdLLM) gate(name string) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gates[name] == nil {
		l.gates[name] = make(chan struct{})
	}
	return l.gates[name]
}

func (l *holdLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)
	name, resumes := "", 0
	for _, m := range body.Messages {
		if m.Role != "user" {
			continue
		}
		name = ""
		if h := holdRe.FindSubmatch(m.Content); h != nil {
			name = string(h[1])
		} else if bytes.Contains(m.Content, []byte("[Oryn auto-resume")) {
			resumes++
			name = fmt.Sprintf("resume%d", resumes)
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	chunk(map[string]any{"role": "assistant", "content": "partial "}, nil)
	if len(body.Tools) == 0 && len(raw) > 10_000 && bytes.Contains(raw, []byte("SIDE-HOLD")) {
		l.mu.Lock()
		l.side++
		l.mu.Unlock()
		<-r.Context().Done()
		return
	}
	if name != "" && len(body.Tools) > 0 { // 没有工具的是起标题等旁路请求
		l.mu.Lock()
		l.last = raw
		l.seen[name]++
		l.mu.Unlock()
		select {
		case <-l.gate(name):
		case <-r.Context().Done():
			return
		}
		l.mu.Lock()
		var call map[string]any
		if next := l.calls[name]; len(next) > 0 {
			call, l.calls[name] = next[0], next[1:]
		}
		n := l.seen[name]
		l.mu.Unlock()
		if call != nil {
			batch, ok := call["batch"].([]map[string]any)
			if !ok {
				batch = []map[string]any{call}
			}
			for i, c := range batch {
				chunk(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": fmt.Sprintf("call_%s_%d_%d", name, n, i), "type": "function", "function": c}}}, nil)
			}
			chunk(map[string]any{}, "tool_calls")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
	}
	l.mu.Lock()
	say := cmp.Or(l.say[name], "done")
	l.mu.Unlock()
	chunk(map[string]any{"content": say}, "stop")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

type stopRig struct {
	*stack
	llm *holdLLM
	omp string
	id  string
	n   int
}

func newStopRig(t *testing.T) *stopRig { return newStopRigWindow(t, 1000000) }

// newStopRigWindow 指定假模型的上下文窗口：小的几条消息就会先压缩。
func newStopRigWindow(t *testing.T, window int) *stopRig {
	omp := coretest.PinnedOmp(t, "../..")
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	r := &stopRig{stack: s, omp: omp, llm: &holdLLM{gates: map[string]chan struct{}{}, seen: map[string]int{}}}
	sc := &scene{}
	keepScene(t, s, sc, func() string { return r.id })
	srv := httptest.NewServer(sc.watch(r.llm))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	// 图片不转 WebP，用例才解得开
	wrap := filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(wrap, []byte("#!/bin/sh\n"+
		"export OMP_NO_WEBP=1\nexec '"+omp+"' \"$@\"\n"), 0o755))
	t.Setenv("ORYN_AGENT_BIN", wrap) // orbd 在建线程时才启动，此时继承
	e := &m16Env{stack: s}
	// apiKey 写环境变量名：不带 Oryn 密钥的本机上游不改写到出站代理（agentcfg.renderModels），omp 从一开始就直连假模型端
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: FAKE_MODEL_KEY\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: "+strconv.Itoa(window)+", maxTokens: 1000}\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n", 200)
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	r.idle()
	return r
}

// idle 等线程真正静止，并且控制面已经知道：Core 报告静止之后才写出 session_settled，这中间发出的消息会与上一段并成一段活动，
// 沿用上一段的来源。
func (r *stopRig) idle() {
	r.t.Helper()
	r.waitThread(r.id, 90*time.Second, func(v threadView) bool { return v.State == "idle" })
	require.Eventually(r.t, func() bool {
		if !r.coreSettled() {
			return false
		}
		settled, err := r.srv.Threads.TurnSettled(context.Background(), r.id)
		return err == nil && settled
	}, 30*time.Second, 10*time.Millisecond, "没有静止")
}

// coreSettled 问 Core 是否静止。应答与事件走同一条流，收到时控制面已经处理完 Core 在它之前写出的帧。
func (r *stopRig) coreSettled() bool {
	ch := make(chan json.RawMessage, 1)
	if err := r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"get_state"}`), func(b json.RawMessage) { ch <- b }); err != nil {
		return false
	}
	var resp struct{ Data struct{ IsSettled bool } }
	select {
	case b := <-ch:
		return json.Unmarshal(b, &resp) == nil && resp.Data.IsSettled
	case <-time.After(5 * time.Second):
		return false
	}
}

// hold 给出一条会停在半途的正文与它的名字。
func (r *stopRig) hold() (text, name string) {
	r.n++
	name = fmt.Sprintf("s%dx", r.n)
	return "HOLD-" + name, name
}

// running 等模型端收到带 name 的请求：那条输入已经开始执行；再等控制面处理完它开始执行的帧。
func (r *stopRig) running(name string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { r.llm.mu.Lock(); defer r.llm.mu.Unlock(); return r.llm.seen[name] > 0 },
		60*time.Second, time.Millisecond, "%s 没有开始执行", name)
	r.coreSettled()
}

// auto 是协调者发的一条消息。
func (r *stopRig) auto(steer bool) string {
	r.t.Helper()
	text, name := r.hold()
	_, err := r.srv.Threads.Deliver(context.Background(), r.id, threads.AutoMessage{Text: text, Steer: steer}, nil)
	require.NoError(r.t, err)
	return name
}

func (r *stopRig) owner() string {
	r.t.Helper()
	text, name := r.hold()
	frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": text, "streamingBehavior": "followUp"}) // 同网页
	require.NoError(r.t, r.srv.Threads.Command(context.Background(), r.id, frame, func(json.RawMessage) {}))
	return name
}

// stop 中止一次，返回结果：stopped、idle 或错误码。
func (r *stopRig) stop() string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ok, _, err := r.srv.Threads.StopTurn(ctx, r.id, threads.StopTurnParams{Conversation: "T-c", SpaceName: "S", Reason: "r", Admit: func() error { return nil }})
	var e *threads.Error
	switch {
	case errors.As(err, &e):
		return e.Code
	case err != nil:
		return err.Error()
	case ok:
		return "stopped"
	}
	return "idle"
}

// steer 让协调者插一句话，并等 agent 读到它：先放行正在进行的回复。
func (r *stopRig) steer(current string) string {
	r.t.Helper()
	name := r.auto(true)
	time.Sleep(200 * time.Millisecond) // 让它先进 agent 的队列，免得当前回复先结束
	close(r.llm.gate(current))
	r.running(name)
	return name
}

// finish 放行 name 的回复，等线程静止，再确认协调者新开的回合可以中止：拒绝没有一直留着。
func (r *stopRig) finish(name string) {
	r.t.Helper()
	close(r.llm.gate(name))
	r.idle()
	r.running(r.auto(false))
	assert.Equal(r.t, "stopped", r.stop(), "上一段活动结束后，协调者开的回合可以中止")
	r.idle()
}

// pid 找这个 orb 里可执行文件是 bin、命令行含 arg 的那个进程。
func (r *stopRig) pid(bin, arg string) int {
	r.t.Helper()
	home := []byte(r.drv.HomeDir(r.threadRowOrb()))
	var pids []int
	procs, _ := filepath.Glob("/proc/[0-9]*/exe")
	for _, p := range procs {
		if exe, err := os.Readlink(p); err != nil || exe != bin {
			continue
		}
		cmdline, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "cmdline"))
		environ, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "environ"))
		if pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p))); bytes.Contains(cmdline, []byte(arg)) && bytes.Contains(environ, append([]byte("HOME="), home...)) {
			pids = append(pids, pid)
		}
	}
	require.Len(r.t, pids, 1, "应恰好有一个 %s", bin)
	return pids[0]
}

// killAgent 杀掉这条线程的 omp，orbd 会重启它。
func (r *stopRig) killAgent() {
	r.t.Helper()
	require.NoError(r.t, syscall.Kill(r.pid(r.omp, "rpc-ui"), syscall.SIGKILL))
}

func (r *stopRig) threadRowOrb() string {
	row := r.threadRow(r.id)
	require.NotNil(r.t, row.OrbID)
	return *row.OrbID
}

// refused 断言中止一直被拒绝，错误码是 code。刚换回合的一瞬间线程可能还显示空闲（idle，什么也没停），等它过去。
func (r *stopRig) refused(code string) {
	r.t.Helper()
	got := ""
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if got = r.stop(); got == code || got == "stopped" {
			break
		}
	}
	require.Equal(r.t, code, got)
}

func TestE2EStopTurnSourceRealOmp(t *testing.T) {
	r := newStopRig(t)

	t.Run("对照：协调者开的回合可以中止", func(t *testing.T) {
		r.running(r.auto(false))
		assert.Equal(t, "stopped", r.stop())
		r.idle()
	})

	// 帧确认之前重启，orbd 会把主人那条输入再送一遍；确认之后（回合已经跑了一阵）重启就看不到是谁开始的了
	for name, wait := range map[string]time.Duration{"A 控制面重启，输入的帧还没确认": 0, "A 控制面重启，输入的帧已经确认": time.Second} {
		t.Run(name, func(t *testing.T) {
			name := r.owner()
			r.running(name)
			r.refused(threads.CodeOwnerTurn)
			time.Sleep(wait)
			r.restart()
			r.refused(threads.CodeTurnUnknown)
			name = r.steer(name)
			r.refused(threads.CodeTurnUnknown)
			r.finish(name)
		})
	}

	t.Run("B 主人的回合崩溃续跑", func(t *testing.T) {
		r.running(r.owner())
		r.killAgent()
		r.running("resume1")
		r.refused(threads.CodeOwnerTurn)
		name := r.steer("resume1")
		r.refused(threads.CodeOwnerTurn)
		r.finish(name)
	})

	t.Run("自动的回合崩溃续跑仍可中止", func(t *testing.T) {
		r.running(r.auto(false))
		r.killAgent()
		r.running("resume2")
		assert.Equal(t, "stopped", r.stop())
		r.idle()
	})

	t.Run("控制面重启后又崩溃续跑", func(t *testing.T) {
		r.running(r.owner())
		r.restart()
		r.refused(threads.CodeTurnUnknown)
		r.killAgent()
		r.running("resume3")
		r.refused(threads.CodeTurnUnknown)
		r.finish(r.steer("resume3"))
	})

	// 一看到 agent_end 就停住 orbd：随后的 session_settled 留在管道里；这时发出主人的消息，再恢复。控制面于是在下发之后才收到
	// 上一轮的 session_settled。停得不够快时撞不上，所以数真正撞上的次数。
	t.Run("C 主人的消息撞上上一轮收尾", func(t *testing.T) {
		orbd := r.pid(filepath.Join(binDir, "orbd"), "")
		defer func() { _ = syscall.Kill(orbd, syscall.SIGCONT) }()
		w := r.dial()
		w.send(map[string]any{"type": "sub", "threadId": r.id})
		w.until(10*time.Second, func(m wsMsg) bool { return m.Type == "thread.snapshot" })
		// drain 取走已经收到的消息，报告其中有没有 session_settled
		drain := func() (settled bool) {
			for {
				select {
				case m := <-w.ch:
					settled = settled || m.frameType() == "session_settled"
				default:
					return settled
				}
			}
		}
		hits := 0
		for i := 0; hits < 5; i++ {
			require.Less(t, i, 60, "60 次里只撞上 %d 次，没有测到", hits)
			first := r.auto(false)
			r.running(first)
			drain()
			close(r.llm.gate(first))
			w.until(20*time.Second, func(m wsMsg) bool { return m.frameType() == "agent_end" })
			require.NoError(t, syscall.Kill(orbd, syscall.SIGSTOP))
			time.Sleep(100 * time.Millisecond)
			name := r.owner()
			early, late := drain(), false // 停住之前已经收到的不算
			require.NoError(t, syscall.Kill(orbd, syscall.SIGCONT))
			w.until(20*time.Second, func(m wsMsg) bool {
				late = late || m.frameType() == "session_settled"
				return m.frameType() == "message_start"
			})
			if late && !early {
				hits++
			}
			r.running(name)
			r.refused(threads.CodeOwnerTurn)
			name = r.steer(name)
			r.refused(threads.CodeOwnerTurn)
			r.finish(name)
		}
		t.Logf("撞上 %d 次", hits)
	})
}
