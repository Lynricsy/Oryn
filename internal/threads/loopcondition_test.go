package threads

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// setCoreVersion 记下 orbd 在 hello 里报告的 Core 版本。
func (f *fixture) setCoreVersion(th *thread, version string) {
	f.t.Helper()
	th.mu.Lock()
	orb := th.orbID
	th.mu.Unlock()
	orbd := "test"
	require.NoError(f.t, f.st.Q.SetOrbHello(f.ctx, db.SetOrbHelloParams{OrbdVersion: &orbd, AgentVersion: &version, ID: orb}))
}

// 旧 Core 不执行 --while / --until，带条件的循环会一直跑：写给 agent 之前按 orb 报告的版本拦下，版本不明也拦。
func TestLoopConditionNeedsNewCore(t *testing.T) {
	const withCondition = `{"type":"set_loop_mode","enabled":true,"args":"5 --until 'make test' 修好单测"}`
	for _, c := range []struct {
		name, version, frame string
		sent                 bool
	}{
		{"开始支持的版本", "omp/19.8.14", withCondition, true},
		{"更新的次版本", "omp/19.10.0", withCondition, true},
		{"更新的主版本", "omp/20.0.0", withCondition, true},
		{"旧版本", "omp/19.8.11", withCondition, false},
		{"按数字而不是按字符比较", "omp/19.8.9", withCondition, false},
		{"版本不明", "omp/test", withCondition, false},
		{"没报告版本", "", withCondition, false},
		{"条件在时长之后", "omp/19.8.11", `{"type":"set_loop_mode","enabled":true,"args":"10 minutes --WHILE=true 修"}`, false},
		{"旧版本上没有条件的循环", "omp/19.8.11", `{"type":"set_loop_mode","enabled":true,"args":"5 修好单测 然后 别用 --until"}`, true},
		{"旧版本上关闭循环", "omp/19.8.11", `{"type":"set_loop_mode","enabled":false}`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), "idle")
			f.setCoreVersion(th, c.version)
			a := fakeAgent(16)
			attach(th, a, "ready")

			var replies []string
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(c.frame), func(r json.RawMessage) { replies = append(replies, string(r)) }))

			wrote := strings.Contains(strings.Join(sent(a), "\n"), `"set_loop_mode"`)
			assert.Equal(t, c.sent, wrote)
			if c.sent {
				assert.Empty(t, replies, "等 Core 应答")
				return
			}
			require.Len(t, replies, 1)
			assert.Contains(t, replies[0], `"success":false`)
			assert.Contains(t, replies[0], `"code":"loop_condition_unsupported"`)
		})
	}
}

// 以带条件的循环开场：建线程时还不知道会落在哪个 Core 上，照常受理；写出时旧 Core 按开场被拒处理，新 Core 收到参数原文。
func TestLoopStartWithCondition(t *testing.T) {
	for version, ok := range map[string]bool{"omp/19.8.14": true, "omp/19.8.11": false} {
		t.Run(version, func(t *testing.T) {
			f := newFixture(t, Config{})
			k := &termSink{}
			f.s.SetSink(k)
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "--until 'make test' 修", StartMode: StartModeLoop, Title: "T"})
			require.NoError(t, err)
			th, err := f.s.get(f.ctx, out.ID)
			require.NoError(t, err)
			f.setCoreVersion(th, version)
			a := fakeAgent(16)
			attach(th, a, "ready")
			th.mu.Lock()
			f.s.onReadyLocked(f.ctx, th)
			th.mu.Unlock()

			frames := strings.Join(sent(a), "\n")
			_, notices, _, _ := k.snapshot()
			all := strings.Join(notices, "\n")
			if ok {
				assert.Contains(t, frames, `"args":"--until 'make test' 修"`)
				assert.NotContains(t, all, `"start_mode_refused"`)
				return
			}
			assert.NotContains(t, frames, `"set_loop_mode"`)
			assert.Contains(t, frames, `"set_session_name"`, "标题照常设置")
			assert.Contains(t, all, `"start_mode_refused"`)
			row, err := f.st.Q.GetThread(f.ctx, th.id)
			require.NoError(t, err)
			assert.Empty(t, row.StartupFrames, "拒绝后重启不再重开循环")
		})
	}
}
