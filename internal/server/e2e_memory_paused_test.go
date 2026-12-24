package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
)

// 升级到暂停记忆的版本：升级前就在跑的 agent 还带着记忆工具，会把内容排进本地队列并说「已记下」。下一回合开始之前必须
// 先换成不带记忆的新进程，主人的那条消息由新进程回答；空闲的与冻结的环境都一样。

// upgradeToPaused 把控制面换成暂停记忆的版本，orb 里的 orbd 与 agent 不动。
func (s *stack) upgradeToPaused() {
	memoryActive = false
	s.restart()
}

func TestE2EMemoryPausedReplacesOldAgent(t *testing.T) {
	dump := t.TempDir()
	t.Setenv("FAKEOMP_DUMP_DIR", dump)
	activateMemory(t)
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	e := &m16Env{stack: s, hs: newFakeHindsight(t), up: newFakeUpstream(t), dump: dump}
	e.stepConfigure(t)
	view := func(th m16Thread) (v threadView) {
		s.rest("GET", "/api/v1/threads/"+th.id, nil, &v, 200)
		return v
	}
	memURL := func(id string) string {
		var rec struct {
			Env map[string]string `json:"env"`
		}
		b, err := os.ReadFile(filepath.Join(dump, id+".json"))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &rec))
		return rec.Env["HINDSIGHT_API_URL"]
	}
	idle, frozen := e.newOrbThread(t, map[string]any{"prompt": "a"}), e.newOrbThread(t, map[string]any{"prompt": "b"})
	s.freeze(view(frozen))
	e.hs.take()

	s.upgradeToPaused()
	for name, th := range map[string]m16Thread{"空闲": idle, "冻结": frozen} {
		s.prompt(th.id, "升级后的第一条")
		assert.Empty(t, memURL(th.id), "%s的旧 agent 仍带着记忆回答了", name)
	}
	assert.Empty(t, e.hs.take(), "升级之后仍访问记忆服务")
}

// 同一件事用钉住的真实 omp：看模型实际收到的工具表。没有钉住的 omp 时跳过（CI 没有）。
func TestMemoryPausedReplacesOldAgentRealOmp(t *testing.T) {
	activateMemory(t)
	r := newStopRig(t)
	e := &m16Env{stack: r.stack, hs: newFakeHindsight(t), up: newFakeUpstream(t)}
	e.stepConfigure(t)
	// tools 是最近一次主会话请求里的记忆工具
	tools := func() (names []string) {
		r.llm.mu.Lock()
		defer r.llm.mu.Unlock()
		var body struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(r.llm.last, &body))
		require.NotEmpty(t, body.Tools)
		for _, x := range body.Tools {
			if n := x.Function.Name; n == "retain" || n == "recall" || n == "reflect" {
				names = append(names, n)
			}
		}
		return names
	}
	start := func(prompt string) threadView {
		var created struct {
			Thread threadView `json:"thread"`
		}
		r.rest("POST", "/api/v1/threads", map[string]any{"prompt": prompt, "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
		r.id = created.Thread.ID
		r.idle()
		require.Contains(t, tools(), "retain", "对照：升级前的 agent 带着记忆工具")
		var v threadView
		r.rest("GET", "/api/v1/threads/"+r.id, nil, &v, 200)
		return v
	}
	idle, frozen := start("升级前说的话甲"), start("升级前说的话乙")
	r.freeze(frozen)
	e.hs.take()

	r.upgradeToPaused()
	for _, th := range []threadView{idle, frozen} {
		r.id = th.ID
		r.prompt(th.ID, "升级后的第一条")
		r.idle()
		assert.Empty(t, tools(), "旧 agent 仍带着记忆工具回答了")
		r.llm.mu.Lock()
		last := string(r.llm.last)
		r.llm.mu.Unlock()
		assert.Contains(t, last, "升级前说的话", "对话接得上")
		assert.Equal(t, 1, strings.Count(last, "升级后的第一条"), "消息不丢不重")
	}
	assert.Empty(t, e.hs.take(), "升级之后仍访问记忆服务")
}
