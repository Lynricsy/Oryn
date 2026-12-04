package threads

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// planStart 建一条计划模式开场的线程并让 agent 就绪，返回 fixture、线程、agent 流、帧收集器与就绪后写出的帧（去掉 mark）。
func planStart(t *testing.T) (*fixture, *thread, *agentConn, *termSink, []string) {
	t.Helper()
	f := newFixture(t, Config{})
	k := &termSink{}
	f.s.SetSink(k)
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "plan hello", Role: "Cyrene", PlanMode: true, Title: "T"})
	require.NoError(t, err)
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	a := fakeAgent(16)
	attach(th, a, "ready")
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames := withoutGetState(afterMark(t, sent(a)))
	require.Len(t, frames, 2, frames)
	assert.Contains(t, frames[0], `"oryn_select_model"`)
	assert.Contains(t, frames[1], `"set_plan_mode"`)
	return f, th, a, k, frames
}

// withoutGetState 去掉控制面自己的 get_state 刷新（与首批命令的先后无关）。
func withoutGetState(frames []string) []string {
	var out []string
	for _, fr := range frames {
		if typ, _, ok := frameHeader([]byte(fr)); !ok || typ != "get_state" {
			out = append(out, fr)
		}
	}
	return out
}

func assertNoPrompt(t *testing.T, frames []string) {
	t.Helper()
	for _, fr := range frames {
		assert.NotContains(t, fr, `"type":"prompt"`, fr)
	}
}

// 首条 prompt 等 Core 确认进入计划模式才下发：就绪时只写出 oryn_select_model → set_plan_mode；
// 应答 enabled:true 之后才写出 prompt。
func TestPlanStartGatesPromptOnConfirmation(t *testing.T) {
	f, th, a, _, frames := planStart(t)
	f.respond(th, frames[1], true, `{"enabled":true}`)
	next := withoutGetState(sent(a))
	require.NotEmpty(t, next)
	assert.Contains(t, next[0], `"type":"prompt"`)
	assert.Contains(t, next[0], `plan hello`)
}

// Core 拒绝开启（失败应答）或应答 enabled:false：一条 prompt 都不发，首批命令记录清除（重启不重发），
// 线程收到 code 为 plan_mode_refused 的 error notice；标题照常设置。
func TestPlanStartRefusedSendsNoPrompt(t *testing.T) {
	for name, refuse := range map[string]func(f *fixture, th *thread, frame string){
		"失败应答":          func(f *fixture, th *thread, frame string) { f.respondErr(th, frame, "Exit goal mode first") },
		"enabled false": func(f *fixture, th *thread, frame string) { f.respond(th, frame, true, `{"enabled":false}`) },
	} {
		t.Run(name, func(t *testing.T) {
			f, th, a, k, frames := planStart(t)
			refuse(f, th, frames[1])
			next := withoutGetState(sent(a))
			assertNoPrompt(t, next)
			require.Len(t, next, 1, next)
			assert.Contains(t, next[0], `"set_session_name"`)

			row, err := f.st.Q.GetThread(f.ctx, th.id)
			require.NoError(t, err)
			assert.Empty(t, row.StartupFrames)

			_, out, _, _ := k.snapshot()
			var notice string
			for _, fr := range out {
				if strings.Contains(fr, `"plan_mode_refused"`) {
					notice = fr
				}
			}
			require.NotEmpty(t, notice, out)
			assert.Contains(t, notice, `"level":"error"`)
		})
	}
}

// 「未送达」（进程在命令到达前退出）：set_plan_mode 留到下次就绪重发，prompt 仍在闸门之后。
func TestPlanStartUndeliveredKeepsGate(t *testing.T) {
	f, th, a, _, frames := planStart(t)
	f.respondErr(th, frames[1], undeliveredError)
	assertNoPrompt(t, sent(a))

	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	again := afterMark(t, sent(a))
	assertNoPrompt(t, again)
	var plan string
	for _, fr := range again {
		if strings.Contains(fr, `"set_plan_mode"`) {
			plan = fr
		}
	}
	require.NotEmpty(t, plan, again)

	f.respond(th, plan, true, `{"enabled":true}`)
	next := sent(a)
	require.NotEmpty(t, next)
	assert.Contains(t, next[0], `plan hello`)
}
