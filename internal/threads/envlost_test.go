package threads

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// frameOf 返回 frames 里第一条含 substr 的。
func frameOf(frames []string, substr string) string {
	for _, f := range frames {
		if strings.Contains(f, substr) {
			return f
		}
	}
	return ""
}

func runningTagged(t *testing.T, f *fixture, tag string) (*thread, *recObserver) {
	t.Helper()
	th, a, o := readyThread(f)
	f.agentStatus(th, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp})
	cmd := deliverTagged(t, f, th, a, AutoMessage{Text: "scheduled run", Tag: tag})
	f.respond(th, cmd, true, `{"agentInvoked":true}`)
	f.frame(th, `{"type":"agent_start"}`)
	return th, o
}

// 环境被强杀后新 orbd 起了新进程，自动续跑关着：线程停在出错（agent_crashed），不显示成已完成。
func TestHardKillWithoutAutoResumeShowsError(t *testing.T) {
	f := newFixture(t, Config{})
	require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := f.st.Q.SetOwnerAgentAutoResume(f.ctx, 0)
	require.NoError(t, err)
	th, o := runningTagged(t, f, "srn_off")
	a := fakeAgent(64)
	f.relink(th, a, true)
	out := sent(a)
	assert.Empty(t, frameOf(out, "[Oryn auto-resume"))
	f.respond(th, frameOf(out, `"get_state"`), true, `{"isStreaming":false,"isSettled":true}`)
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, crashErrorReason, o.turnEvents()[0].Error)
	assert.Equal(t, StateError, f.s.status(th))
	require.NotNil(t, f.s.agentCrashError(th.id))
}

// 环境和控制面一起重启：只剩库里的「运行中」。转录里最后一轮没结束的续跑一次；已经结束的（只是带附件的消息在等环境）不续跑。
func TestBothRestartedResumesOnlyOpenTurn(t *testing.T) {
	open := `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"tc","name":"bash","arguments":{}}],"timestamp":2}}`
	done := `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}],"timestamp":2}}`
	paused := `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","stopReason":"stop","stopDetails":{"type":"pause_turn"},"content":[{"type":"text","text":"先看看"}],"timestamp":2}}`
	for _, c := range []struct {
		name, last, state string
		resumed           bool
	}{
		{"刚说完进度、还要接着做", paused, StateWorking, true},
		{"工具跑到一半", open, StateWorking, true},
		{"正在等主人回答", open, StateAwaitingInput, true},
		{"上一轮已结束", done, StateWorking, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), c.state)
			f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), c.last)
			require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{State: c.state, StateChangedAt: 1, ID: th.id}))
			f = f.restart()
			th, err := f.s.get(f.ctx, th.id)
			require.NoError(t, err)
			f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp})
			a := fakeAgent(64)
			f.restartAgent(th, a)
			out := sent(a)
			f.respond(th, frameOf(out, `"get_state"`), true, `{"isStreaming":false,"isSettled":true}`)
			resume := frameOf(out, "[Oryn auto-resume")
			if !c.resumed {
				assert.Empty(t, resume)
				assert.Equal(t, StateIdle, f.s.status(th))
				return
			}
			require.NotEmpty(t, resume)
			assert.Equal(t, StateWorking, f.s.status(th))
			// 同一个新进程的 starting 再报一次（换链）不再续跑
			f.respond(th, resume, true, `{"agentInvoked":true}`)
			f.frame(th, `{"type":"agent_start"}`)
			a2 := fakeAgent(64)
			f.relink(th, a2, false)
			assert.Empty(t, frameOf(sent(a2), "[Oryn auto-resume"))
		})
	}
}

// 控制面重启时协调对话正回答到一半：它的 agent 随之重启，起来后续跑一次。答完的、由 coord 自己重来的不续跑；已有主人的消息或恢复提示在等
// 的由它们接着做，别的自动消息不算。
func TestCoordinatorRestartResumesOpenTurn(t *testing.T) {
	reply := func(stop string) string {
		return `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","stopReason":"` + stop + `","content":[{"type":"text","text":"半句"}],"timestamp":2}}`
	}
	auto := func(tag string) func(*fixture, *thread) {
		return func(f *fixture, th *thread) {
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "通知", Tag: tag}, nil)
			require.NoError(f.t, err)
		}
	}
	for _, c := range []struct {
		name, last, tag string
		waiting         func(*fixture, *thread)
		resumed         bool
	}{
		{name: "强杀，还没开口", resumed: true},
		{name: "正常退出，回答被中止", last: reply("aborted"), resumed: true},
		{name: "已经答完", last: reply("stop")},
		{name: "主人停下的，只剩一张卡在等", last: strings.Replace(reply("aborted"), `"stopReason"`, `"errorMessage":"Interrupted by user","stopReason"`, 1)},
		{name: "工具让回合结束了", last: `{"type":"message","id":"a1","parentId":"u1","message":{"role":"toolResult","toolCallId":"t","toolName":"tell_owner","content":[],"details":{"orynEndTurn":true},"timestamp":2}}`},
		{name: "别的投递开的", tag: "itm_1", resumed: true},
		{name: "coord 自己重来的", tag: "own_1"},
		{name: "主人又发了一条", waiting: func(f *fixture, th *thread) { f.sendKeyed(th.id, "owner-key", promptText("接着说"), noReply) }},
		{name: "恢复提示在等", waiting: auto(RecoveryTagPrefix + "1")},
		{name: "别的自动消息在等", waiting: auto("itm_2"), resumed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.coordThread(f.orb("ready"), KindAssistant, StateWorking)
			lines := []string{msgLine("u1", "", "user", 1)}
			if c.last != "" {
				lines = append(lines, c.last)
			}
			f.appendLines(th, th.orbID, "s.jsonl", 0, lines...)
			if c.tag != "" {
				require.NoError(t, f.st.Q.InsertTaggedInput(f.ctx, db.InsertTaggedInputParams{ThreadID: th.id, Tag: c.tag, Sha: textSha("x"), WrittenAt: 1}))
			}
			require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{State: StateWorking, StateChangedAt: 1, ID: th.id}))
			f = f.restart()
			f.s.SetCoordinator(newFakeCoord())
			th, err := f.s.get(f.ctx, th.id)
			require.NoError(t, err)
			f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventState, From: "resuming", To: "ready", Seq: 9})
			if c.waiting != nil {
				c.waiting(f, th)
			}
			a := fakeAgent(64)
			f.restartAgent(th, a)
			want := 0
			if c.resumed {
				want = 1
			}
			assert.Len(t, sentOf(a, "[Oryn auto-resume"), want)
		})
	}
}

// 工具在跑时只有控制面重启：agent 还是原来那个，开始帧不会再来。补一帧，之后的输出才收得进来；结果入库后收掉。已有结果的不补。
func TestControlPlaneRestartReopensRunningTool(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateWorking)
	call := `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"t1","name":"bash","arguments":{"command":"ls"}},{"type":"toolCall","id":"t2","name":"bash","arguments":{"command":"sleep 60"}}],"timestamp":2}}`
	result := func(entry, parent, id string) string {
		return `{"type":"message","id":"` + entry + `","parentId":"` + parent + `","message":{"role":"toolResult","toolCallId":"` + id + `","toolName":"bash","content":[{"type":"text","text":"ok"}],"timestamp":3}}`
	}
	_, next := f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), call, result("r1", "a1", "t1"))
	require.NoError(t, f.st.Q.SetThreadState(f.ctx, db.SetThreadStateParams{State: StateWorking, StateChangedAt: 1, ID: th.id}))
	f = f.restart()
	th, err := f.s.get(f.ctx, th.id)
	require.NoError(t, err)
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventLinkUp})
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusStarting)
	f.agentStatus(th, "ready")
	f.respond(th, frameOf(sent(a), `"get_state"`), true, `{"isStreaming":true,"isSettled":false}`)
	f.frame(th, `{"type":"tool_execution_update","toolCallId":"t2","toolName":"bash","partialResult":{"content":[{"type":"text","text":"跑着"}]}}`)
	frames := func() []string {
		th.mu.Lock()
		defer th.mu.Unlock()
		var out []string
		for _, b := range th.live.LiveFrames() {
			out = append(out, string(b))
		}
		return out
	}
	got := frames()
	require.Len(t, got, 2)
	assert.JSONEq(t, `{"type":"tool_execution_start","toolCallId":"t2","toolName":"bash","args":{"command":"sleep 60"}}`, got[0])
	assert.Contains(t, got[1], "跑着")
	f.appendLines(th, th.orbID, "s.jsonl", next, result("r2", "r1", "t2"))
	assert.Empty(t, frames())
}

func TestOrbStopReleasesHeldWaiter(t *testing.T) {
	for _, stale := range []bool{false, true} {
		f, th, a, _ := heldScene(t)
		_, err := f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "answer-key"))
		require.NoError(t, err)
		r := f.s.heldAnswers.Load().pending(th.id, "ui-1")
		require.NotNil(t, r)
		require.NoError(t, f.st.Q.StopOrbHeldAnswers(f.ctx, db.StopOrbHeldAnswersParams{OrbID: &th.orbID, SettledAt: new(f.s.now())}))
		if stale {
			// 较新的状态已先到；旧事件不能改回缓存，但仍要让等回执的人看到停机事务的结局。
			f.s.applyOrbState(th.orbID, "ready", 10, false)
		}
		f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventState, From: "ready", To: "stopping", Seq: 9})
		select {
		case <-r.done:
		default:
			t.Fatalf("停机后仍在等待暂存回答，过时事件=%t", stale)
		}
		require.Zero(t, heldCount(a))
	}
}

// 环境被强行停掉或删掉、没有 exited：结算恰好一次，线程不再显示运行中，迟到的 exited 不再结算。
func TestOrbGoneSettlesOnce(t *testing.T) {
	for _, state := range []string{orbStateStopped, orbStateDeleted} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, o := runningTagged(t, f, "srn_gone")
			orbID := th.orbID
			th.mu.Lock()
			reply := make(chan json.RawMessage, 1)
			require.NoError(t, f.s.enqueueLocked(th, []byte(`{"type":"get_messages","id":"q1"}`), &pendingCmd{cmdType: "get_messages", id: "q1", reply: func(b json.RawMessage) { reply <- b }}))
			th.mu.Unlock()
			f.setOrbState(orbID, state)
			f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orbID, Kind: OrbEventState, From: "stopping", To: state, Seq: 9})
			require.Len(t, o.turnEvents(), 1)
			assert.Equal(t, TurnError, o.turnEvents()[0].Status)
			assert.Equal(t, StateIdle, f.s.status(th))
			select {
			case b := <-reply:
				assert.Contains(t, string(b), `"success":false`)
			default:
				t.Fatal("已发出的命令没有得到应答")
			}
			if state == orbStateStopped {
				p, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: new(0)})
				f.s.onAgentStatus(f.ctx, orbID, p)
				assert.Len(t, o.turnEvents(), 1)
				th.mu.Lock()
				assert.True(t, th.settled && !th.unsynced)
				th.mu.Unlock()
			}
		})
	}
}

// 环境失败：等结局的一方立即得到结果；重试后起来的是新进程，没做完的一轮续跑。
func TestOrbFailedThenRetryResumes(t *testing.T) {
	f := newFixture(t, Config{})
	th, o := runningTagged(t, f, "srn_fail")
	f.setOrbState(th.orbID, orbStateFailed)
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventState, From: "connecting", To: orbStateFailed, Seq: 9})
	require.Len(t, o.turnEvents(), 1)
	assert.Equal(t, StateError, f.s.status(th))
	f.setOrbState(th.orbID, orbStateReady)
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: th.orbID, Kind: OrbEventState, From: "resuming", To: orbStateReady, Seq: 10})
	a := fakeAgent(64)
	f.restartAgent(th, a)
	assert.NotEmpty(t, frameOf(sent(a), "[Oryn auto-resume"))
	assert.Len(t, o.turnEvents(), 1)
}

// /context 这类本地命令与被拒的 prompt 不开回合，Core 也不发 session_settled：问过 Core 静止了就能冻结；还有后台任务时不能。
func TestPromptWithoutTurnLetsOrbFreeze(t *testing.T) {
	for _, c := range []struct {
		name    string
		ok      bool
		state   string
		freezes bool
	}{
		{"本地命令", true, `{"isStreaming":false,"isSettled":true}`, true},
		{"被拒", false, `{"isStreaming":false,"isSettled":true}`, true},
		{"还有后台任务", true, `{"isStreaming":false,"isSettled":false}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, a, _ := readyThread(f)
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"/context"}`), nil))
			cmd := frameOf(sent(a), "/context")
			f.respond(th, cmd, c.ok, `{"agentInvoked":false}`)
			ask := frameOf(sent(a), `"get_state"`)
			require.NotEmpty(t, ask)
			f.respond(th, ask, true, c.state)
			assert.Equal(t, c.freezes, f.s.TryQuiesceIdle(th.orbID, func() bool { return true }))
		})
	}
}

// 本地命令的应答与静止查询之间又发了一条消息：查询的旧结果不能让正在开始的回合被当作静止。
func TestStaleSettledAnswerIgnoredAfterNewPrompt(t *testing.T) {
	f := newFixture(t, Config{})
	th, a, _ := readyThread(f)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"/context"}`), nil))
	f.respond(th, frameOf(sent(a), "/context"), true, `{"agentInvoked":false}`)
	ask := frameOf(sent(a), `"get_state"`)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"real work"}`), nil))
	f.respond(th, frameOf(sent(a), "real work"), true, `{"agentInvoked":true}`)
	f.respond(th, ask, true, `{"isStreaming":false,"isSettled":true}`)
	assert.False(t, f.s.TryQuiesceIdle(th.orbID, func() bool { return true }))
}

// 环境准备得久：带附件的消息和纯文字一样等到就绪，不按内部命令的时限放弃，次序不变。
func TestAttachmentWaitsForSlowEnvironment(t *testing.T) {
	f := newFixture(t, Config{CallTimeout: 50 * time.Millisecond})
	th := f.thread(f.orb("ready"), StateIdle)
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: "att_A", Path: "/doc"}}, nil
	}})
	reply := make(chan json.RawMessage, 2)
	send := func(line string) {
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(line), func(b json.RawMessage) { reply <- b }))
	}
	send(`{"type":"prompt","message":"with file","orynAttachments":["att_A"]}`)
	send(`{"type":"follow_up","message":"then text"}`)
	time.Sleep(400 * time.Millisecond)
	assert.Empty(t, reply, "还没就绪：不失败")
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	var got []string
	require.Eventually(t, func() bool {
		for _, s := range sent(a) {
			if strings.Contains(s, "with file") || strings.Contains(s, "then text") {
				got = append(got, s)
			}
		}
		return len(got) == 2
	}, 5*time.Second, 10*time.Millisecond)
	assert.Contains(t, got[0], "with file")
}
