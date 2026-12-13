package threads

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// modeStart 建一条以 mode 开场的线程并让 agent 就绪，返回 fixture、线程、agent 流、帧收集器与就绪后写出的帧
// （去掉 mark 与 get_state），并断言只写出了 oryn_select_model 与开启命令。
func modeStart(t *testing.T, mode string) (*fixture, *thread, *agentConn, *termSink, []string) {
	t.Helper()
	f := newFixture(t, Config{})
	k := &termSink{}
	f.s.SetSink(k)
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "mode hello", Role: "Cyrene", StartMode: mode, Title: "T"})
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
	assert.Contains(t, frames[1], `"`+startModeFrame[mode]+`"`)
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

// plan / vibe / precise：首条 prompt 等 Core 确认开启才下发；应答 enabled:true 之后才写出 prompt。
func TestStartModeGatesPromptOnConfirmation(t *testing.T) {
	for _, mode := range []string{StartModePlan, StartModeVibe, StartModePrecise} {
		t.Run(mode, func(t *testing.T) {
			f, th, a, _, frames := modeStart(t, mode)
			assert.Contains(t, frames[1], `"enabled":true`)
			f.respond(th, frames[1], true, `{"enabled":true}`)
			next := withoutGetState(sent(a))
			require.Len(t, next, 2, next)
			assert.Contains(t, next[1], `"set_session_name"`)
			assert.Contains(t, next[0], `"type":"prompt"`)
			assert.Contains(t, next[0], `mode hello`)
		})
	}
}

// goal：首批命令里没有 prompt，set_goal 带目标；受理后清除记录（Core 自己把目标作为第一轮提交），只再写出标题。
func TestGoalStartSetsObjectiveWithoutPrompt(t *testing.T) {
	f, th, a, _, frames := modeStart(t, StartModeGoal)
	assert.Contains(t, frames[1], `"objective":"mode hello"`)
	f.respond(th, frames[1], true, `{"enabled":true,"status":"active","objective":"mode hello"}`)
	next := withoutGetState(sent(a))
	assertNoPrompt(t, next)
	require.Len(t, next, 1, next)
	assert.Contains(t, next[0], `"set_session_name"`)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames, "set_goal 受理即清除，重启不再重设目标")
}

// guided_goal 的第一轮来自 Core，不再下发 prompt；应答用 started 而非 enabled。
func TestGuidedGoalStart(t *testing.T) {
	f, th, a, k, frames := modeStart(t, StartModeGuidedGoal)
	assert.Contains(t, frames[1], `"type":"guided_goal"`)
	assert.Contains(t, frames[1], `"initial":"mode hello"`)
	f.respond(th, frames[1], true, `{"started":true}`)
	next := withoutGetState(sent(a))
	require.Len(t, next, 1, next)
	assert.Contains(t, next[0], `"set_session_name"`)
	_, out, _, _ := k.snapshot()
	assert.NotContains(t, strings.Join(out, "\n"), `"start_mode_refused"`)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

func TestGuidedGoalStartRejectsTag(t *testing.T) {
	f := newFixture(t, Config{})
	_, err := f.s.Create(f.ctx, CreateParams{StartMode: StartModeGuidedGoal, Prompt: "task", Tag: "delivery"})
	require.Error(t, err)
}

// loop：首批命令里没有 prompt，set_loop_mode 带 `/loop` 参数原文由 Core 解析；受理后清除记录，只再写出标题。
func TestLoopStartSendsArgsWithoutPrompt(t *testing.T) {
	f, th, a, _, frames := modeStart(t, StartModeLoop)
	assert.Contains(t, frames[1], `"enabled":true`)
	assert.Contains(t, frames[1], `"args":"mode hello"`)
	f.respond(th, frames[1], true, `{"enabled":true,"state":"running","prompt":"mode hello"}`)
	next := withoutGetState(sent(a))
	assertNoPrompt(t, next)
	require.Len(t, next, 1, next)
	assert.Contains(t, next[0], `"set_session_name"`)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames, "set_loop_mode 受理即清除，重启不再重开循环")
}

// loop 带 --while / --until：Core 的 RPC 循环不执行条件，Create 直接拒绝；条件词落在任务深处不算。
func TestLoopStartRejectsCondition(t *testing.T) {
	f := newFixture(t, Config{})
	for _, args := range []string{"--until 'make test' 修", "5 --while=true 修", "10 minutes --UNTIL x 修"} {
		_, err := f.s.Create(f.ctx, CreateParams{Prompt: args, StartMode: StartModeLoop})
		require.Error(t, err, args)
	}
	_, err := f.s.Create(f.ctx, CreateParams{Prompt: "5 修好单测 然后 别用 --until", StartMode: StartModeLoop})
	assert.NoError(t, err)
}

// Core 拒绝开启（失败应答）或缺少本模式的成功标志：一条 prompt 都不发，首批命令记录清除（重启不重发），
// 线程收到 code 为 start_mode_refused 的 error notice；标题照常设置。
func TestStartModeRefusedSendsNoPrompt(t *testing.T) {
	for _, mode := range []string{StartModePlan, StartModeVibe, StartModeGoal, StartModeLoop, StartModePrecise, StartModeGuidedGoal} {
		for name, refuse := range map[string]func(f *fixture, th *thread, frame string){
			"失败应答": func(f *fixture, th *thread, frame string) { f.respondErr(th, frame, "Exit goal mode first") },
			"未开启": func(f *fixture, th *thread, frame string) {
				if mode == StartModeGuidedGoal {
					f.respond(th, frame, true, `{"started":false,"enabled":true}`)
				} else {
					f.respond(th, frame, true, `{"enabled":false,"started":true}`)
				}
			},
		} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				f, th, a, k, frames := modeStart(t, mode)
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
					if strings.Contains(fr, `"start_mode_refused"`) {
						notice = fr
					}
				}
				require.NotEmpty(t, notice, out)
				assert.Contains(t, notice, `"level":"error"`)
				assert.Contains(t, notice, `"mode":"`+mode+`"`)
			})
		}
	}
}

// 先暂持、后开场应答、再重启：热换 quiesce 期间受理的消息与首批命令同在 startup_frames，开场应答（受理或拒绝）只清首批
// 命令，暂持帧保留，搬迁未结束时重启后仍在暂持，不丢。
func TestStartModeAnswerKeepsSwapHeld(t *testing.T) {
	for _, mode := range []string{StartModeGoal, StartModeLoop, StartModePlan} {
		for name, answer := range map[string]func(f *fixture, th *thread, frame string){
			"受理": func(f *fixture, th *thread, frame string) { f.respond(th, frame, true, `{"enabled":true}`) },
			"拒绝": func(f *fixture, th *thread, frame string) { f.respondErr(th, frame, "Exit goal mode first") },
		} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				f, th, a, _, frames := modeStart(t, mode)
				th.mu.Lock()
				orb := th.orbID
				th.mu.Unlock()
				f.startSwap(orb)
				require.NoError(t, f.s.Command(f.ctx, th.id, prompt("held during swap"), nil))
				answer(f, th, frames[1])
				for _, fr := range sent(a) {
					assert.NotContains(t, fr, "held during swap", "搬迁未结束：暂持帧不下发")
				}

				rows, _ := f.startupRow(th.id)
				var held []json.RawMessage
				for _, fr := range rows {
					if holdOf(fr) == holdPending {
						held = append(held, fr)
					}
				}
				require.Len(t, held, 1, "开场应答不清暂持帧")
				assert.Equal(t, "held during swap", msgOf(t, string(held[0])))

				f2 := f.restart()
				th2, err := f2.s.get(f.ctx, th.id)
				require.NoError(t, err)
				th2.mu.Lock()
				defer th2.mu.Unlock()
				require.Len(t, th2.swapHeld, 1, "重启后仍在暂持")
				assert.Equal(t, "held during swap", msgOf(t, string(th2.swapHeld[0].frame)))
			})
		}
	}
}

// 「未送达」（进程在命令到达前退出）：开启命令留到下次就绪重发，prompt 仍在闸门之后。
func TestStartModeUndeliveredKeepsGate(t *testing.T) {
	f, th, a, _, frames := modeStart(t, StartModePlan)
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
	next := withoutGetState(sent(a))
	require.NotEmpty(t, next)
	assert.Contains(t, next[0], `mode hello`)
}

// 精确模式已开启、首条 prompt 的应答和会话条目还在路上：重启后仍先确认模式，重放的 prompt 应可由同一 Core 去重。
func TestPreciseStartRecovery(t *testing.T) {
	f, th, a, _, frames := modeStart(t, StartModePrecise)
	f.respond(th, frames[1], true, `{"enabled":true}`)
	first := withoutGetState(sent(a))
	require.Len(t, first, 2)
	var cmd struct {
		Key string `json:"orynKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(first[0]), &cmd))
	require.Regexp(t, keyPattern, cmd.Key)
	f = f.restart()
	th, err := f.s.get(f.ctx, th.id)
	require.NoError(t, err)
	a = fakeAgent(16)
	attach(th, a, "ready")
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames = withoutGetState(afterMark(t, sent(a)))
	require.Len(t, frames, 2)
	assert.Contains(t, frames[1], `"type":"set_precise_mode"`)
	f.respond(th, frames[1], true, `{"enabled":true}`)
	replayed := withoutGetState(sent(a))
	require.Len(t, replayed, 2)
	assert.Contains(t, replayed[0], `"type":"prompt"`)
	assert.Contains(t, replayed[0], `"orynKey":"`+cmd.Key+`"`)
	// 重放也可能收到 prompt 的失败应答，不应让任务停在「发送中」。
	k := &termSink{}
	f.s.SetSink(k)
	f.respondErr(th, replayed[0], "could not submit")
	_, notices, _, _ := k.snapshot()
	assert.Contains(t, strings.Join(notices, "\n"), `"start_mode_refused"`)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

// 控制面丢应答时，主会话条目可能还在路上。重启重放须沿用同一个 Core 幂等键；
// 一旦收到合成的 developer 消息，哪怕还没有 user / assistant 消息也不再重发。
func TestGuidedGoalStartRecovery(t *testing.T) {
	f, th, _, _, frames := modeStart(t, StartModeGuidedGoal)
	var first struct {
		Key string `json:"orynKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(frames[1]), &first))
	require.Regexp(t, keyPattern, first.Key)
	f = f.restart()
	th, err := f.s.get(f.ctx, th.id)
	require.NoError(t, err)
	a := fakeAgent(16)
	attach(th, a, "ready")
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	replayed := withoutGetState(afterMark(t, sent(a)))
	require.Len(t, replayed, 2, replayed)
	assert.Contains(t, replayed[1], `"type":"guided_goal"`)
	assert.Contains(t, replayed[1], `"orynKey":"`+first.Key+`"`)
	f.appendLines(th, th.orbID, "main.jsonl", 0, `{"type":"message","id":"d1","parentId":null,"message":{"role":"developer","synthetic":true,"attribution":"agent","content":[{"type":"text","text":"\u0060/guided-goal\u0060: goal mode"}],"timestamp":1}}`)
	f = f.restart()
	_, err = f.s.get(f.ctx, th.id)
	require.NoError(t, err)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

// goal / loop 开场：重启时若会话里已有消息（开启命令已被受理、应答丢在重启里），不再重发。
func TestTextStartNotResentAfterMessages(t *testing.T) {
	for _, mode := range []string{StartModeGoal, StartModeLoop} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Config{})
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "obj", StartMode: mode})
			require.NoError(t, err)
			row, err := f.st.Q.GetThread(f.ctx, out.ID)
			require.NoError(t, err)
			require.NotEmpty(t, row.StartupFrames)
			th, err := f.s.get(f.ctx, out.ID)
			require.NoError(t, err)
			f.appendLines(th, *row.OrbID, "main.jsonl", 0, msgLine("u1", "", "user", 1))
			row, err = f.st.Q.GetThread(f.ctx, out.ID)
			require.NoError(t, err)
			startup, released, held := f.s.pendingStartup(f.ctx, row)
			assert.Empty(t, startup)
			assert.Empty(t, released)
			assert.Empty(t, held)
		})
	}
}

// 首条提示词是会换会话文件 / 改 SSH 目录的内置斜杠命令：Create 直接拒绝（不经 Command 也拦）。
func TestCreateRejectsManagedSlashPrompt(t *testing.T) {
	f := newFixture(t, Config{})
	for _, msg := range []string{"/move /tmp", "/worktree x", "/session delete", "/ssh rm box"} {
		_, err := f.s.Create(f.ctx, CreateParams{Prompt: msg})
		require.Error(t, err, msg)
		var e *Error
		require.ErrorAs(t, err, &e, msg)
		assert.Equal(t, RouteManaged, e.Code, msg)
	}
	// 只读的 /ssh list 与 /session 其它子命令照常
	_, err := f.s.Create(f.ctx, CreateParams{Prompt: "/ssh list"})
	assert.NoError(t, err)
}

// 助手对话的首条消息同样直接落库：拦下会换会话文件的内置斜杠命令。
func TestCreateCoordinatorRejectsManagedSlashPrompt(t *testing.T) {
	f := newFixture(t, Config{})
	_, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: "orb-coord", Prompt: "/move /tmp"})
	var e *Error
	require.ErrorAs(t, err, &e)
	assert.Equal(t, RouteManaged, e.Code)
}
