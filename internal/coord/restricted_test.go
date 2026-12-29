package coord

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M26 步骤 1.4：研究发现进主线与受限的一段。

func restrictedFinding(title string) research.Finding {
	return research.Finding{RunID: "rsr_1", Pipeline: research.PipelineWeb, Title: title, Summary: "S1",
		Sources: []apigen.ResearchSource{{URL: "https://example.com/a", Title: "A"}}, ThreadID: "T-src", Restricted: true}
}

func countCalls(calls []string, method string) int {
	n := 0
	for _, c := range calls {
		if c == method {
			n++
		}
	}
	return n
}

// waitSent 触发重查（最后一个定时器，没有就直接 flushInbox），直到主线收到一条收件消息。只在主线 agent 停下或接上之后
// 触发：真实的重查间隔是 mainModeRetry，不会在一次启动、停止的途中反复来（那种情形见 TestRestrictedSlowStart）。
func waitSent(t *testing.T, e *env, fa *fakeAfter, sent chan string) string {
	t.Helper()
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if _, known := e.th.AgentVariant(e.ctx, main.ID); known || e.th.AgentCold(e.ctx, main.ID) {
			if !fa.fireLast() {
				e.c.flushInbox(e.ctx)
			}
		}
		select {
		case text := <-sent:
			return text
		case <-time.After(20 * time.Millisecond):
		}
	}
	v, known := e.th.AgentVariant(e.ctx, main.ID)
	row, _ := e.th.Get(e.ctx, main.ID)
	t.Fatalf("主线没有收到收件消息：变体 %q（已知 %v）、冷 %v、状态 %s、待投 %d、ctl 请求 %v",
		v, known, e.th.AgentCold(e.ctx, main.ID), row.State, e.pendingInbox(), e.orbs.Calls())
	return ""
}

// stoppedAfterStart 报告第 n 次 agent.start 之后有没有 agent.stop。
func stoppedAfterStart(calls []string, n int) bool {
	for i, c := range calls {
		if c == "agent.start" {
			if n--; n == 0 {
				return slices.Contains(calls[i+1:], "agent.stop")
			}
		}
	}
	return false
}

// 受限收件只投给 orbd 报回 main_restricted 的主线 agent：完整表的 agent 先停、以受限变体重启后才投；该回合结束后
// 主线恢复完整工具表。
func TestRestrictedDeliversOnlyToRestrictedAgent(t *testing.T) {
	e := newEnv(t, false)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	sent := make(chan string, 8)
	e.c.sentInbox = func(_, text string) { sent <- text }
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		v, known := e.th.AgentVariant(e.ctx, main.ID)
		return known && v == ""
	}, 10*time.Second, 20*time.Millisecond, "主线以完整表起来")

	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	require.True(t, fa.fireLast(), "合并定时器")
	select {
	case got := <-sent:
		t.Fatalf("完整表的主线不得收到受限收件：%s", got)
	default:
	}
	assert.Equal(t, 1, e.pendingInbox())

	text := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(text, researchHeader+" 1 finding(s).\n"), text)
	starts := e.orbs.Starts(main.ID)
	require.GreaterOrEqual(t, len(starts), 2)
	last := starts[len(starts)-1]
	require.NotNil(t, last.Variant)
	assert.Equal(t, apigen.AgentVariantMainRestricted, *last.Variant)
	assert.Nil(t, last.Web)
	assert.Nil(t, last.McpToken)
	assert.GreaterOrEqual(t, countCalls(e.orbs.Calls(), "agent.stop"), 1, "完整表的 agent 先停")
	// 对在跑的进程重复 agent.start 是幂等的：受限的那一代可以收到不止一次，但它之前的一代都是完整表，之后不再有完整表
	first := slices.IndexFunc(starts, func(s apigen.LinkCtlAgentStartParams) bool { return s.Variant != nil })
	assert.Positive(t, first, "先以完整表起来")
	for _, s := range starts[first:] {
		assert.NotNil(t, s.Variant, "受限投递之前没有再以完整表启动；ctl 请求 %v", e.orbs.Calls())
	}
	assert.Zero(t, e.pendingInbox())

	require.Eventually(t, func() bool {
		prof, err := e.c.AgentProfile(e.ctx, main.ID)
		return err == nil && prof.Variant == "" && stoppedAfterStart(e.orbs.Calls(), len(starts))
	}, 15*time.Second, 50*time.Millisecond, "回合结束后恢复完整表，受限的 agent 在静止后停掉")
	prof, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Contains(t, toolNames(prof.Tools), ToolCreateThread)
	assert.True(t, prof.Web)
}

// 完整表的 agent 停不下来（agent.stop 卡住）时变体未知：反复重试也不投递；停下后才以受限变体投递。
func TestRestrictedWaitsForStop(t *testing.T) {
	e := newEnv(t, false)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	sent := make(chan string, 8)
	e.c.sentInbox = func(_, text string) { sent <- text }
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		_, known := e.th.AgentVariant(e.ctx, main.ID)
		return known
	}, 10*time.Second, 20*time.Millisecond)

	arrived, release := e.orbs.GateCall("agent.stop")
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	require.True(t, fa.fireLast())
	<-arrived
	for range 5 {
		if !fa.fireLast() {
			e.c.flushInbox(e.ctx)
		}
		select {
		case got := <-sent:
			t.Fatalf("停止在途时不得投递：%s", got)
		case <-time.After(50 * time.Millisecond):
		}
	}
	assert.Equal(t, 1, e.pendingInbox())
	release()
	text := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(text, researchHeader), text)
	starts := e.orbs.Starts(main.ID)
	require.NotNil(t, starts[len(starts)-1].Variant)
}

// 受限 agent 启动得比重查间隔慢（协调宿主繁忙、文件库同步较久）时，重查不得把正在启动的它又停掉：否则每次重查都从头
// 再来，收件一直投不出去。
func TestRestrictedSlowStart(t *testing.T) {
	e := newEnv(t, false)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	sent := make(chan string, 8)
	e.c.sentInbox = func(_, text string) { sent <- text }
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		_, known := e.th.AgentVariant(e.ctx, main.ID)
		return known
	}, 10*time.Second, 20*time.Millisecond)

	arrived, release := e.orbs.GateStart(string(apigen.AgentVariantMainRestricted))
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	// 完整表的 agent 停下之后，由重查（或停止期间排进来的命令）拉起受限的；一直重查到启动在途
	deadline := time.After(15 * time.Second)
	for waiting := true; waiting; {
		fa.fireLast()
		select {
		case <-arrived:
			waiting = false
		case <-deadline:
			t.Fatal("受限的 agent 没有开始启动")
		case <-time.After(5 * time.Millisecond):
		}
	}
	before := len(e.orbs.Calls())
	for range 3 {
		require.True(t, fa.fireLast(), "启动在途时仍按间隔重查")
	}
	// 已报 ready、流还没接上时也一样
	ready, attach := e.orbs.GateStream()
	release()
	select {
	case <-ready:
	case <-time.After(15 * time.Second):
		t.Fatalf("受限的 agent 没有报 ready：%v", e.orbs.Calls())
	}
	require.Eventually(t, func() bool {
		var status apigen.AgentStatus
		err := e.th.Subscribe(e.ctx, main.ID, func(snap threads.Snapshot) { status = snap.Agent.Status })
		return err == nil && status == apigen.AgentStatusReady
	}, 10*time.Second, 5*time.Millisecond)
	for range 3 {
		require.True(t, fa.fireLast(), "接流之前仍按间隔重查")
	}
	attach()
	text := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(text, researchHeader), text)
	after := e.orbs.Calls()[before:]
	assert.Zero(t, countCalls(after, "agent.stop"), "启动中的受限 agent 没有再被停掉：%v", after)
	assert.Zero(t, countCalls(after, "agent.start"), "也没有重新启动：%v", after)
	starts := e.orbs.Starts(main.ID)
	last := starts[len(starts)-1]
	require.NotNil(t, last.Variant)
	assert.Equal(t, apigen.AgentVariantMainRestricted, *last.Variant)
}

func TestRestrictedRejectsWriteTools(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	call := func(name string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant,
			Variant: research.VariantMainRestricted, CallID: "h", ToolCallID: "tc", Name: name, Args: json.RawMessage(`{}`)})
	}
	errText(t, call(ToolCreateThread), CodeNotAvailable)
	errText(t, call(ToolOryn), CodeNotAvailable)
	assert.False(t, call(ToolListThreads).IsError)

	// 受限的 Profile：只读工具加 tell_owner，不联网、没有 MCP 凭据
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = true
	e.c.mu.Unlock()
	prof, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Equal(t, research.VariantMainRestricted, prof.Variant)
	assert.False(t, prof.Web)
	assert.Empty(t, prof.MCPToken)
	for _, n := range toolNames(prof.Tools) {
		assert.True(t, restrictedMainTools[n], n)
	}
	assert.Contains(t, toolNames(prof.Tools), ToolTellOwner)
	assert.Contains(t, prof.SystemPrompt, "## Limited turn")
	assert.Contains(t, prof.SystemPrompt, "Web access is turned off")
}

// 受限投递的回合结束后，主线下一次启动取完整的 Profile。
func TestRestrictedEndsAfterTaggedTurn(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	e.c.mu.Lock()
	e.c.botMainLocked("").restrict.want = true
	e.c.botMainLocked("").restrict.inflight = map[string]*restrictedSend{"k1": {since: e.clk.Now()}}
	e.c.mu.Unlock()
	e.c.TurnEnded(threads.TurnEvent{ThreadID: main.ID, Tag: "inr_other", Status: threads.TurnCompleted})
	prof, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Equal(t, research.VariantMainRestricted, prof.Variant, "别的标签不结束")

	e.c.TurnEnded(threads.TurnEvent{ThreadID: main.ID, Tag: inboxTagPrefix + "k1", Status: threads.TurnCompleted})
	prof, err = e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Empty(t, prof.Variant)
	assert.Contains(t, toolNames(prof.Tools), ToolCreateThread)
}

// 保险：受限消息一直排着（agent 起不来），库里始终是待投；超过 mainRestrictMax 后撤回、不再等应答（下次 flush 重投），
// 占位清空。
func TestRestrictedValveCancelsQueued(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	rows, err := e.st.Q.ListPendingAssistantInbox(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	bm := e.c.botMain("")
	sending := func() bool {
		bm.sendMu.Lock()
		defer bm.sendMu.Unlock()
		return bm.inbox.sending[rows[0].ID]
	}
	text := "[Oryn research findings · automatic] 1 finding(s)."
	bm.sendMu.Lock()
	bm.markSending(rows, true)
	bm.sendMu.Unlock()
	cancel, err := e.th.Deliver(e.ctx, main.ID, threads.AutoMessage{Text: text, Tag: inboxTagPrefix + "k1"}, e.c.inboxAck(bm, main.ID, rows, text))
	require.NoError(t, err)
	e.c.mu.Lock()
	bm.restrict.want = true
	bm.restrict.inflight = map[string]*restrictedSend{"k1": {cancel: cancel, rows: []string{rows[0].ID}, since: e.clk.Now()}}
	e.c.mu.Unlock()
	require.Equal(t, 1, e.pendingInbox(), "agent 没接受：库里仍是待投")
	require.True(t, sending())

	e.clk.Add(mainRestrictMax + time.Minute)
	e.c.retryInbox(e.ctx)
	assert.False(t, sending(), "撤回后不再等应答")
	assert.Equal(t, 1, e.pendingInbox())
	e.c.flushInbox(e.ctx) // 合并定时器到点
	e.c.mu.Lock()
	assert.Empty(t, bm.restrict.inflight)
	e.c.mu.Unlock()
	prof, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Equal(t, research.VariantMainRestricted, prof.Variant, "又有待投的受限收件：仍取受限 Profile")
}

// warmMain 等测试宿主就绪后才创建主线，否则创建自带的唤醒可能另起一个 fake orbd（同 newConfirmEnv）。
func warmMain(t *testing.T, e *env) apigen.Thread {
	t.Helper()
	require.Eventually(t, func() bool {
		orb, err := e.st.Q.GetOrb(e.ctx, e.coordOrb)
		return err == nil && orb.State == orbs.StateReady
	}, 5*time.Second, 10*time.Millisecond)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		v, known := e.th.AgentVariant(e.ctx, main.ID)
		settled, err := e.th.TurnSettled(e.ctx, main.ID)
		return known && v == "" && err == nil && settled && e.row(main.ID).State == threads.StateIdle
	}, 10*time.Second, 5*time.Millisecond)
	return main
}

// coldMain 模拟分段休息，不能假设 EnsureMain 返回时还没开始唤醒。
func coldMain(t *testing.T, e *env) apigen.Thread {
	t.Helper()
	main := warmMain(t, e)
	e.th.RefreshAgent(e.ctx, main.ID)
	require.Eventually(t, func() bool {
		return e.th.AgentCold(e.ctx, main.ID)
	}, 10*time.Second, 5*time.Millisecond, "主线处于分段休息后的冷状态")
	return main
}

// CO2-02：主线冷（分段休息后没有 agent）时，同一合并窗口先有受限研究发现、后有普通定时结果。受限切换开始后（此后主线的
// 任何一次启动都取受限 Profile），普通结果不得排进队列交给受限的 agent：受限发现先由受限 agent 收下，普通结果在受限的
// 一段结束后由完整工具表的 agent 收下。
func TestRestrictedSwitchHoldsAutomation(t *testing.T) {
	e := newEnv(t, false)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	type accepted struct {
		text, variant string
		known         bool
	}
	sent := make(chan accepted, 8)
	e.c.sentInbox = func(mainID, text string) {
		// agent 接受时在跑的就是收下这条消息的 agent
		v, known := e.th.AgentVariant(e.ctx, mainID)
		sent <- accepted{text, v, known}
	}
	coldMain(t, e)

	id := e.workRow()
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "nightly", ThreadID: id, Outcome: "completed", Text: "please update notes"})
	require.True(t, fa.fireInbox(), "合并定时器")
	var got []accepted
	deadline := time.Now().Add(30 * time.Second)
	for len(got) < 2 && time.Now().Before(deadline) {
		// 只触发收件与等变体的重查定时器；主线的静止定时器不触发，免得收下消息的 agent 被提前停掉
		if !fa.fireLastOf(inboxDebounce, mainModeRetry) {
			e.c.flushInbox(e.ctx)
		}
		select {
		case a := <-sent:
			got = append(got, a)
		case <-time.After(100 * time.Millisecond):
		}
	}
	require.Len(t, got, 2, "两条收件都应被主线收下")
	assert.True(t, strings.HasPrefix(got[0].text, researchHeader), "受限发现先投：%s", got[0].text)
	assert.Equal(t, research.VariantMainRestricted, got[0].variant)
	assert.True(t, strings.HasPrefix(got[1].text, inboxStatusHeader), got[1].text)
	assert.Contains(t, got[1].text, "please update notes")
	assert.True(t, got[1].known)
	assert.Empty(t, got[1].variant, "普通定时结果被受限主线 agent 收下")
	assert.Zero(t, e.pendingInbox())
}

// 定时结果与不受限的研究发现分成两条自动消息，头行不同；研究消息的 JSON 键名是 title、summary、threadId。
func TestResearchInboxBatchesSeparately(t *testing.T) {
	e, fa, sent := inboxEnv(t)
	id := e.workRow()
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "nightly", ThreadID: id, Outcome: "completed", Text: "ok"})
	e.c.PostFinding(e.ctx, research.Finding{RunID: "rsr_2", Pipeline: research.PipelineInternal, Title: "Conflict", Summary: "A vs B",
		ThreadID: id, Threads: []string{id}})
	require.True(t, fa.fireInbox())
	first := <-sent
	assert.True(t, strings.HasPrefix(first, inboxStatusHeader+" 1 result(s).\n"), first)
	require.True(t, fa.fireInbox(), "还有剩余：再排一次")
	second := <-sent
	assert.True(t, strings.HasPrefix(second, researchHeader+" 1 finding(s).\n"), second)
	start, end := strings.Index(second, "{"), strings.LastIndex(second, "}")
	var v struct {
		Findings []map[string]any `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(second[start:end+1]), &v))
	require.Len(t, v.Findings, 1)
	keys := make([]string, 0, len(v.Findings[0]))
	for k := range v.Findings[0] {
		keys = append(keys, k)
	}
	for _, k := range []string{"title", "summary", "threadId"} {
		assert.True(t, slices.Contains(keys, k), k)
	}
	assert.Zero(t, e.pendingInbox())
}

// M31：入站 Webhook 驱动的定时运行结果（HandOff.Restricted）同样只投给受限的主线 agent，按运行结果的格式成文。
func TestRestrictedScheduleResultGoesToRestrictedAgent(t *testing.T) {
	e := newEnv(t, false)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	sent := make(chan string, 8)
	e.c.sentInbox = func(_, text string) { sent <- text }
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		v, known := e.th.AgentVariant(e.ctx, main.ID)
		return known && v == ""
	}, 10*time.Second, 20*time.Millisecond, "主线以完整表起来")

	id := e.workRow()
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "alerts", ThreadID: id,
		Outcome: "completed", Text: "disk full on web1", Restricted: true})
	require.True(t, fa.fireLast(), "合并定时器")
	select {
	case got := <-sent:
		t.Fatalf("完整表的主线不得收到受限收件：%s", got)
	default:
	}

	text := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(text, inboxStatusHeader+" 1 result(s).\n"), text)
	assert.Contains(t, text, "disk full on web1")
	starts := e.orbs.Starts(main.ID)
	require.NotEmpty(t, starts)
	last := starts[len(starts)-1]
	require.NotNil(t, last.Variant)
	assert.Equal(t, apigen.AgentVariantMainRestricted, *last.Variant)
	assert.Zero(t, e.pendingInbox())
}
