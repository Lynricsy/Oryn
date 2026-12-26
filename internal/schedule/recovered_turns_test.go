package schedule

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// realOutcomes 投递用假线程，回合结局用真实线程服务从同一个库里找。
type realOutcomes struct {
	*fakeThreads
	real *threads.Service
}

func (r realOutcomes) RecoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(string) bool, since int64) (threads.TurnEvent, bool, error) {
	return r.real.RecoveredOutcomeMatch(ctx, threadID, tag, match, since)
}

// recoveredRuns 是控制面重启之后的调度器：运行已投出、写出记录在库里，内存里的标签没有了。
type recoveredRuns struct {
	*fixture
	th2 realOutcomes
	at  int64
}

func newRecoveredRuns(t *testing.T) *recoveredRuns {
	f := newFixture(t)
	dir := t.TempDir()
	o, err := tt.NewOrbs(f.st, "", filepath.Join(dir, "orbs"))
	require.NoError(t, err)
	t.Cleanup(o.Close)
	ts := threads.New(threads.Config{DataDir: dir}, f.st, o)
	t.Cleanup(ts.Close)
	return &recoveredRuns{fixture: f, th2: realOutcomes{f.th, ts}}
}

// wrote 在线程上加一次已写给 agent 的运行，返回运行 id 与投递的正文。
func (r *recoveredRuns) wrote(scheduleID, threadID, name string) (runID, text string) {
	r.t.Helper()
	runID, now := ids.New("srn"), ms(r.clock.Now())
	require.NoError(r.t, r.st.Q.InsertScheduleRun(r.ctx, db.InsertScheduleRunParams{ID: runID, ScheduleID: scheduleID, ThreadID: &threadID,
		Trigger: triggerSchedule, ScheduledFor: now, StartedAt: now, Status: runRunning}))
	text = header(fireParams{sc: db.Schedule{Name: name, Timezone: "UTC"}, run: 1, scheduledFor: now, trigger: triggerSchedule}, time.UTC) + "\ncheck"
	require.NoError(r.t, tt.Written(r.ctx, r.st, threadID, runID, text))
	return runID, text
}

// restart 起一个新的调度器：从库里恢复没结束的运行。
func (r *recoveredRuns) restart() {
	r.t.Helper()
	r.s = New(Config{Now: r.clock.Now, AfterFunc: r.timers.AfterFunc, DeliverTimeout: deliverTimeout}, r.st, r.th2, r.orbs, r.n)
	r.s.recover(r.ctx)
}

func (r *recoveredRuns) happens(threadID, state string, steps ...tt.Step) {
	r.t.Helper()
	r.at += 100
	require.NoError(r.t, tt.Append(r.ctx, r.st, threadID, ms(r.clock.Now())+r.at, steps...))
	r.s.StateChanged(threads.StateEvent{ThreadID: threadID, Prev: threads.StateWorking, State: state, PromptError: state == threads.StateError})
	r.s.EntriesAppended(threadID)
	r.s.loopMu.Lock()
	r.s.processEvents(r.ctx)
	r.s.loopMu.Unlock()
}

// ended 断言运行以 status / reason 结束，且不挡下一次触发。
func (r *recoveredRuns) ended(runID, status, reason string) {
	r.t.Helper()
	run := r.run(runID)
	assert.Equal(r.t, status, run.Status)
	assert.Equal(r.t, reason, deref(run.Error))
	next, err := r.s.RunNow(r.ctx, run.ScheduleID)
	require.NoError(r.t, err)
	assert.NotEqual(r.t, runSkipped, r.run(next.ID).Status, "下一次运行不被挡住")
}

// 一次运行的回合中断、没有结束记录，重启后无关的回合成功或失败：这次运行记 outcome_unknown，不取后一回合的结果。
func TestRecoveredRunInterrupted(t *testing.T) {
	part := tt.Reply("A-PART", "toolUse", "")
	for state, reply := range map[string]tt.Step{
		threads.StateIdle:  tt.Reply("B-TEXT", "stop", ""),
		threads.StateError: tt.Reply("B-TEXT", "error", "B-ERR"),
	} {
		r := newRecoveredRuns(t)
		th := r.thread()
		id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
		r.restart()
		r.happens(th, state, tt.User(text), part)
		assert.Equal(t, runRunning, r.run(id).Status, "条目可能还没到齐，不下结论")
		r.happens(th, state, tt.User("owner's own"), reply)
		r.ended(id, runFailed, "outcome_unknown")

		// 重启时后一回合已经跑完
		r = newRecoveredRuns(t)
		th = r.thread()
		id, text = r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
		require.NoError(t, tt.Append(r.ctx, r.st, th, ms(r.clock.Now()), tt.User(text), part, tt.User("owner's own"), reply))
		r.exec(`UPDATE threads SET state = ? WHERE id = ?`, state, th)
		r.restart()
		r.ended(id, runFailed, "outcome_unknown")
	}

	// 之后没有别的回合：等满上限也要结束，不一直占着
	r := newRecoveredRuns(t)
	th := r.thread()
	id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
	r.restart()
	r.happens(th, threads.StateIdle, tt.User(text), part)
	require.Equal(t, 1, r.timers.Fire(recoverSettleTimeout))
	r.s.loopMu.Lock()
	r.s.processEvents(r.ctx)
	r.s.loopMu.Unlock()
	r.ended(id, runFailed, "outcome_unknown")
}

// 之后是主人运行的技能，成功或失败：同样不取它的结果。
func TestRecoveredRunInterruptedBySkill(t *testing.T) {
	for state, reply := range map[string]tt.Step{
		threads.StateIdle:  tt.Reply("B-TEXT", "stop", ""),
		threads.StateError: tt.Reply("B-TEXT", "error", "B-ERR"),
	} {
		r := newRecoveredRuns(t)
		th := r.thread()
		id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
		r.restart()
		r.happens(th, state, tt.User(text), tt.Reply("A-PART", "toolUse", ""), tt.Skill(false), reply)
		r.ended(id, runFailed, "outcome_unknown")
	}
}

// 到了兜底时限却读库失败：不当作没有结束记录，过一会儿再查，按真正的结局结算。
func TestRecoveredRunLookupFails(t *testing.T) {
	r := newRecoveredRuns(t)
	th := r.thread()
	id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
	r.restart()
	timeout := func(d time.Duration) {
		t.Helper()
		require.Equal(t, 1, r.timers.Fire(d))
		r.s.loopMu.Lock()
		r.s.processEvents(r.ctx)
		r.s.loopMu.Unlock()
	}
	r.exec(`ALTER TABLE tagged_inputs RENAME TO tagged_inputs_gone`)
	r.happens(th, threads.StateIdle, tt.User(text), tt.Reply("A-FINAL", "stop", ""))
	timeout(recoverSettleTimeout)
	assert.Equal(t, runRunning, r.run(id).Status)
	r.exec(`ALTER TABLE tagged_inputs_gone RENAME TO tagged_inputs`)
	timeout(recoverRetryDelay)
	r.ended(id, runCompleted, "")
}

// 到了兜底时限、会话记录还没追平（正在补同步）：继续等，追平后按真正的结局结算。
func TestRecoveredRunWaitsForSync(t *testing.T) {
	r := newRecoveredRuns(t)
	th := r.thread()
	id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
	r.restart()
	r.happens(th, threads.StateIdle, tt.User(text))
	r.th.behind.Store(true)
	for _, d := range []time.Duration{recoverSettleTimeout, recoverRetryDelay, recoverRetryDelay} {
		require.Equal(t, 1, r.timers.Fire(d))
		r.s.loopMu.Lock()
		r.s.processEvents(r.ctx)
		r.s.loopMu.Unlock()
		require.Equal(t, runRunning, r.run(id).Status)
	}
	r.th.behind.Store(false)
	r.happens(th, threads.StateIdle, tt.Reply("A-FINAL", "stop", ""))
	r.ended(id, runCompleted, "")
}

// 回合中有主人插话、或崩溃后被自动续跑接上：仍是这次运行的，取最终结果。
func TestRecoveredRunSameTurn(t *testing.T) {
	part := tt.Reply("A-PART", "toolUse", "")
	for _, rest := range [][]tt.Step{
		{part, tt.Steer("owner's hint"), tt.Reply("A-FINAL", "stop", "")},
		{part, tt.Crash(), tt.Reply("", "aborted", "exited"), tt.Custom("session_activation"), tt.Resume(), tt.Reply("A-FINAL", "stop", "")},
	} {
		r := newRecoveredRuns(t)
		th := r.thread()
		id, text := r.wrote(r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID, th, "n")
		r.restart()
		r.happens(th, threads.StateIdle, append([]tt.Step{tt.User(text)}, append(rest, tt.User("later"), tt.Reply("B-TEXT", "error", "B-ERR"))...)...)
		finished := r.run(id).FinishedAt
		require.NotNil(t, finished)
		r.happens(th, threads.StateIdle, tt.User("even later"), tt.Reply("C", "error", "C-ERR"))
		assert.Equal(t, finished, r.run(id).FinishedAt, "只结算一次")
		r.ended(id, runCompleted, "")
	}
}

// 同一线程、同一秒的两次运行（头行只写到秒）：按各自的写出记录认，各取各的结果。
func TestRecoveredRunsSameSecond(t *testing.T) {
	r := newRecoveredRuns(t)
	th := r.thread()
	a := r.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "check"}).ID
	b := r.putNew(Input{Name: "b", Kind: KindEvery, Every: "1h", Prompt: "check"}).ID
	idA, textA := r.wrote(a, th, "a")
	idB, textB := r.wrote(b, th, "b")
	r.restart()
	r.happens(th, threads.StateIdle, tt.User(textA), tt.Reply("A", "stop", ""), tt.User(textB), tt.Reply("B", "error", "B-ERR"))
	assert.Equal(t, runCompleted, r.run(idA).Status)
	assert.Equal(t, runFailed, r.run(idB).Status)
	assert.Equal(t, "B-ERR", deref(r.run(idB).Error))
}
