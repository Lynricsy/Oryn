package server

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 升级到暂停记忆的版本后，用真实 omp 走完手动重启旧 agent：连着的列进「需重启」，消息照常发；控制面再重启一次仍列着；
// 「重启这些会话」之后换成不带记忆的进程，不再列出。冻结的唤醒后才列出。没有钉住的 omp 时跳过（CI 没有）。
func TestMemoryPausedRestartOldAgentRealOmp(t *testing.T) {
	activateMemory(t)
	r := newStopRig(t)
	e := &m16Env{stack: r.stack, hs: newFakeHindsight(t), up: newFakeUpstream(t)}
	e.stepConfigure(t)
	const hint = "This agent has long-term memory."
	asked := func() string {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		return string(r.llm.main)
	}
	start := func(prompt string) (v threadView) {
		var created struct {
			Thread threadView `json:"thread"`
		}
		r.rest("POST", "/api/v1/threads", map[string]any{"prompt": prompt, "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
		r.id = created.Thread.ID
		r.idle()
		body := asked()
		require.Contains(t, body, prompt, "对照：看到的是这条线程的请求")
		require.Contains(t, body, hint, "对照：升级前的 agent 带着记忆")
		r.rest("GET", "/api/v1/threads/"+r.id, nil, &v, 200)
		return v
	}
	listed := func(id string) bool {
		var st struct {
			Threads []struct {
				ThreadID string   `json:"threadId"`
				Reasons  []string `json:"reasons"`
			} `json:"threads"`
		}
		r.rest("GET", "/api/v1/agent-config/apply-status", nil, &st, 200)
		for _, x := range st.Threads {
			if x.ThreadID == id {
				return slices.Contains(x.Reasons, "memory")
			}
		}
		return false
	}
	until := func(id string, want bool, msg string) {
		t.Helper()
		require.Eventually(t, func() bool { return listed(id) == want }, 30*time.Second, 20*time.Millisecond, msg)
	}
	// 假模型每次的回复都一样，不能用 r.prompt（它等一条不同的回复）
	say := func(id, text string) {
		t.Helper()
		frame, _ := json.Marshal(map[string]string{"type": "prompt", "message": text})
		require.NoError(t, r.srv.Threads.Command(context.Background(), id, frame, func(json.RawMessage) {}))
		require.Eventually(t, func() bool { return strings.Contains(asked(), text) }, 60*time.Second, 20*time.Millisecond, "模型没有收到：%s", text)
		r.idle()
	}
	idle, frozen := start("升级前说的话甲"), start("升级前说的话乙")
	r.freeze(frozen)
	e.hs.visits()

	memoryActive = false
	r.restart()
	until(idle.ID, true, "升级后列出旧 agent")
	r.restart()
	until(idle.ID, true, "控制面再重启一次仍列着")
	assert.False(t, listed(frozen.ID), "冻结的还没连上")
	r.id = idle.ID
	say(idle.ID, "没重启前照常发")

	// asked 是各线程共用的最近一次请求：每次发的话都不同，并核对接上的是本线程、没有串到 other
	restart := func(id, own, other, text string) {
		t.Helper()
		var out struct {
			ThreadIDs []string `json:"threadIds"`
		}
		r.rest("POST", "/api/v1/agent-config/restart-sessions", nil, &out, 200)
		require.Contains(t, out.ThreadIDs, id)
		until(id, false, "停掉后不再列出")
		r.id = id
		say(id, text)
		body := asked()
		assert.NotContains(t, body, hint, "新进程没有记忆")
		assert.NotContains(t, body, `"name":"retain"`)
		assert.Contains(t, body, own, "对话接得上")
		assert.NotContains(t, body, other, "是另一条线程的请求")
		assert.Equal(t, 1, strings.Count(body, text), "消息不丢不重")
		assert.False(t, listed(id))
	}
	restart(idle.ID, "升级前说的话甲", "升级前说的话乙", "甲重启之后的第一条")
	r.wake(frozen)
	until(frozen.ID, true, "唤醒后列出")
	restart(frozen.ID, "升级前说的话乙", "升级前说的话甲", "乙重启之后的第一条")
	r.restart()
	r.id = idle.ID
	say(idle.ID, "再重启控制面")
	assert.False(t, listed(idle.ID), "新进程不会被标上")
	assert.Zero(t, e.hs.visits(), "升级之后没有访问记忆服务")
}
