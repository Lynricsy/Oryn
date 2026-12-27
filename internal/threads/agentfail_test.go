package threads

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// errStartFailed 是测试里直接 markFailed 用的失败原因。
var errStartFailed = errors.New("agent.start failed")

// listedThread 从 List 结果里取出线程 id。
func listedThread(t *testing.T, f *fixture, id string) apigen.Thread {
	t.Helper()
	all, err := f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	for _, th := range all {
		if th.ID == id {
			return th
		}
	}
	t.Fatalf("线程 %s 不在列表里", id)
	return apigen.Thread{}
}

// 回归（M11b X27）：runner 拒绝线程的 cwd（agent.start 回 ctl 错误 dir_not_served）→ 线程进 error，
// GET / 列表 / index.patch 的 Thread.error 与状态事件都带 {agent_failed, "dir_not_served: …"}；
// 重试再失败时原因随之更新；agent 之后成功启动则原因消失。
func TestAgentStartFailureReason(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	sink := &indexSink{}
	f.s.SetSink(sink)
	obs := &recObserver{}
	f.s.AddObserver(obs)
	orb := f.orb("ready")
	th := f.thread(orb, StateProvisioning)
	th.mu.Lock()
	th.cwd = "/tmp/m11-a/esc"
	th.mu.Unlock()

	o.mu.Lock()
	o.startErr = &link.CtlError{Code: "dir_not_served", Message: `"/tmp/m11-a/esc" is not inside a directory served by this runner`}
	o.mu.Unlock()
	f.s.startAgent(f.ctx, th.id)
	want := &apigen.ThreadError{Kind: apigen.AgentFailed, Reason: `dir_not_served: "/tmp/m11-a/esc" is not inside a directory served by this runner`,
		Cause: new(apigen.DirNotServed), Detail: new("/tmp/m11-a/esc")}

	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, apigen.ThreadState(StateError), got.State)
	assert.Equal(t, want, got.Error, "GET 线程带 agent_failed 原因")
	assert.Equal(t, want, listedThread(t, f, th.id).Error, "列表同样带原因")
	ups := sink.snapshot()
	require.NotEmpty(t, ups)
	assert.Equal(t, want, ups[len(ups)-1].Error, "index.patch 带原因")
	states := obs.snapshot().states
	require.NotEmpty(t, states)
	last := states[len(states)-1]
	assert.Equal(t, StateError, last.State)
	assert.Equal(t, want.Reason, last.Reason, "状态事件带同样原因")
	assert.False(t, last.PromptError)

	// 重试再次失败、原因不同：状态不变（不再有状态事件），但 index.patch 推送新原因
	o.mu.Lock()
	o.startErr = &link.CtlError{Code: "dir_not_served", Message: "still not served"}
	o.mu.Unlock()
	nStates := len(obs.snapshot().states)
	f.s.startAgent(f.ctx, th.id)
	ups = sink.snapshot()
	assert.Equal(t, &apigen.ThreadError{Kind: apigen.AgentFailed, Reason: "dir_not_served: still not served", Cause: new(apigen.DirNotServed)}, ups[len(ups)-1].Error)
	assert.Len(t, obs.snapshot().states, nStates)

	// 重试成功：agent 就绪后线程离开 error，原因消失
	o.mu.Lock()
	o.startErr = nil
	o.mu.Unlock()
	f.s.startAgent(f.ctx, th.id)
	th.mu.Lock()
	th.agent = fakeAgent(16)
	th.mu.Unlock()
	raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "ready"})
	f.s.onAgentStatus(f.ctx, orb, raw)
	got, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.NotEqual(t, apigen.ThreadState(StateError), got.State)
	assert.Nil(t, got.Error)
	ups = sink.snapshot()
	assert.Nil(t, ups[len(ups)-1].Error)
	_, failed := f.s.agentFailReason(th.id)
	assert.False(t, failed, "成功启动后清掉失败原因")
}

// 回归：回收的维护唤醒在 orb 刚就绪时失败、随即让 orb 停机，线程服务处理就绪事件时维护标记已撤，照常发 agent.start，
// orbd 停机时作废它（failed: stopped while starting）。这不是启动失败：线程不进 error，下次唤醒照常启动。
// orb 仍在运行时同样的错误照常算启动失败。
func TestAgentStartCancelledByOrbStop(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	o.mu.Lock()
	o.startErr = &link.CtlError{Code: "failed", Message: "start agent: stopped while starting"}
	o.mu.Unlock()

	f.setOrbState(orb, "stopping")
	f.s.startAgent(f.ctx, th.id)
	_, failed := f.s.agentFailReason(th.id)
	assert.False(t, failed, "orb 停机作废的启动不记失败")
	th.mu.Lock()
	assert.False(t, th.failed)
	th.mu.Unlock()

	f.setOrbState(orb, "ready")
	f.s.startAgent(f.ctx, th.id)
	_, failed = f.s.agentFailReason(th.id)
	assert.True(t, failed, "orb 在运行时照常算启动失败")
}

// 回归：回收的维护唤醒里 orb 失败（连不上控制面，失败事件 detail.maintenance）不让线程报错，重启后从库里读同样如此；
// 主人之后唤醒、那次再失败时照常报 orb_failed。
func TestMaintenanceOrbFailureNotThreadError(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	fail := func(detail string) {
		t.Helper()
		f.setOrbState(orb, "failed")
		seq, err := f.st.Q.InsertOrbEventSeq(f.ctx, db.InsertOrbEventSeqParams{OrbID: orb, Ts: time.Now().UnixMilli(), FromState: "connecting", ToState: "failed", Detail: detail})
		require.NoError(t, err)
		f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orb, Kind: OrbEventState, From: "connecting", To: "failed", Seq: seq})
	}

	fail(`{"reason":"no hello within connect timeout","maintenance":true}`)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.NotEqual(t, apigen.ThreadState(StateError), got.State, "维护唤醒里的失败不报错")
	assert.Nil(t, got.Error)

	f.s.mu.Lock()
	delete(f.s.orbStates, orb)
	f.s.mu.Unlock()
	th.mu.Lock()
	assert.NotEqual(t, StateError, f.s.status(th), "缓存缺失时从库里读失败事件，同样不报错")
	th.mu.Unlock()

	fail(`{"reason":"no hello within connect timeout"}`)
	got, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, apigen.ThreadState(StateError), got.State, "主人唤醒后的失败照常报错")
	require.NotNil(t, got.Error)
	assert.Equal(t, apigen.OrbFailed, got.Error.Kind)
}

// orb 本身 failed 时仍报 orb_failed（优先于 agent_failed）。
func TestOrbFailureWinsOverAgentFailure(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateProvisioning)
	f.s.markFailed(f.ctx, th, errStartFailed)
	f.setOrbState(orb, "failed")
	f.s.applyOrbState(orb, "failed", 10, false)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, got.Error)
	assert.Equal(t, apigen.OrbFailed, got.Error.Kind)
	assert.Equal(t, got.Error, listedThread(t, f, th.id).Error, "批量读取时 orb_failed 也优先，缺少失败事件仍返回错误")
}

func TestFailReason(t *testing.T) {
	ce := &link.CtlError{Code: "dir_not_served", Message: "nope"}
	assert.Equal(t, "dir_not_served: nope", failReason(ce))
	assert.Equal(t, "dir_not_served: nope", failReason(fmt.Errorf("wrapped: %w", ce)), "包装过的 ctl 错误取 code: message")
	assert.Equal(t, "agent.start failed", failReason(errStartFailed))
}

// countCtlOrbs 记录 Ctl 查找次数：startAgent 在发 agent.start 前必先查 Ctl（与 ctx 是否已取消无关）。
type countCtlOrbs struct {
	*ctlOrbs
	lookups atomic.Int32
}

func (o *countCtlOrbs) Ctl(id string) (*link.Ctl, bool) {
	o.lookups.Add(1)
	return o.ctlOrbs.Ctl(id)
}

// failedFixture 建一个开了 WakeOnFocus 的服务和一条失败的线程：orbFailed 时 orb 为 failed，否则 orb ready、
// agent.start 回 dir_not_served 而线程 failed。
func failedFixture(t *testing.T, orbFailed bool) (*fixture, *countCtlOrbs, *thread) {
	t.Helper()
	f := newFixture(t, Config{WakeOnFocus: true})
	o := &countCtlOrbs{ctlOrbs: newCtlOrbs(t, f.orbs)}
	f.s.orbs = o
	if orbFailed {
		return f, o, f.thread(f.orb("failed"), StateError)
	}
	th := f.thread(f.orb("ready"), StateProvisioning)
	f.s.markFailed(f.ctx, th, &link.CtlError{Code: "dir_not_served", Message: "not served"})
	return f, o, th
}

// 回归（M11b X27 / X37）：打开线程页（focus）不自动重试失败——orb failed 时不唤醒（不入队 spawn），
// agent 没能启动时不重发 agent.start；失败只由显式重试恢复。
func TestFocusDoesNotRetryFailures(t *testing.T) {
	for name, orbFailed := range map[string]bool{"orb failed": true, "agent failed": false} {
		t.Run(name, func(t *testing.T) {
			f, o, th := failedFixture(t, orbFailed)
			f.s.Focus(f.ctx, "conn-1", th.id)
			f.s.Close() // 等 focus 可能发起的后台唤醒全部执行完
			assert.Empty(t, f.orbs.wakes, "focus 不唤醒失败的 orb")
			assert.Zero(t, o.lookups.Load(), "focus 不重新启动 agent")
		})
	}
}

// 显式重试（POST threads/{id}/wake，即失败横幅的「重试」）仍然恢复：orb failed → 唤醒 orb；
// agent 没能启动 → 重新 agent.start，成功就绪后 Thread.error 消失。
func TestExplicitWakeRetriesFailures(t *testing.T) {
	t.Run("orb failed", func(t *testing.T) {
		f, _, th := failedFixture(t, true)
		require.NoError(t, f.s.Wake(f.ctx, th.id))
		f.s.Close()
		require.Len(t, f.orbs.wakes, 1)
		assert.Equal(t, th.orbID, <-f.orbs.wakes)
	})
	t.Run("不可信线程", func(t *testing.T) {
		f, _, th := failedFixture(t, true)
		_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET untrusted = 1`)
		require.NoError(t, err)
		_, err = f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET untrusted = 1, automation = 1`)
		require.NoError(t, err)
		require.NoError(t, f.s.Wake(f.ctx, th.id))
		f.s.Close()
		require.Len(t, f.orbs.wakes, 1)
		assert.Equal(t, th.orbID, <-f.orbs.wakes, "唤醒原来那台，不另建")
		assert.Empty(t, f.orbs.createCalls())
		row, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		assert.True(t, row.Untrusted)
		orb, err := f.st.Q.GetOrb(f.ctx, th.orbID)
		require.NoError(t, err)
		assert.True(t, orb.Untrusted)
	})
	t.Run("agent failed", func(t *testing.T) {
		f, o, th := failedFixture(t, false)
		got, err := f.s.Get(f.ctx, th.id)
		require.NoError(t, err)
		require.NotNil(t, got.Error)
		assert.Equal(t, apigen.AgentFailed, got.Error.Kind)

		require.NoError(t, f.s.Wake(f.ctx, th.id))
		require.Equal(t, "agent.start", o.nextCall(t).method, "显式重试重新 agent.start")
		th.mu.Lock()
		th.agent = fakeAgent(16)
		th.mu.Unlock()
		raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "ready"})
		f.s.onAgentStatus(f.ctx, th.orbID, raw)
		got, err = f.s.Get(f.ctx, th.id)
		require.NoError(t, err)
		assert.NotEqual(t, apigen.ThreadState(StateError), got.State)
		assert.Nil(t, got.Error)
	})
}

// 重启用尽、一直没能就绪：Thread.error 归为启动超时，原文带上 orbd 给的原因与退出码供排查。
func TestStartExhaustedReportsWhy(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateProvisioning)
	left, code, tail := 0, 137, "bun: warning\norbd: agent init failed: timed out waiting for ready\n"
	raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited", ExitCode: &code, RestartsLeft: &left, StderrTail: &tail})
	f.s.onAgentStatus(f.ctx, th.orbID, raw)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, got.Error)
	assert.Equal(t, "agent exited before it was ready (exit code 137): timed out waiting for ready", got.Error.Reason)
	assert.Equal(t, apigen.AgentStartTimeout, *got.Error.Cause)
}
