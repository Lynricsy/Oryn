package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestRecoveryCoreBackoff(t *testing.T) {
	f := newFixture(t, Config{RecoveryQuota: quota.New(quota.Config{})})
	th, _, _ := readyThread(f)
	f.frame(th, `{"type":"agent_start"}`)
	_, end := f.appendLines(th, th.orbID, "m.jsonl", 0, msgLine("u", "", "user", 1), recoveryFailure)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.Nil(t, got.Recovery, "Core 自己还在退避，不能宣布在等额度")
	f.appendLines(th, th.orbID, "m.jsonl", end, `{"type":"message","id":"ok","parentId":"failed","message":{"role":"assistant","stopReason":"stop"}}`)
	_, err = f.st.Reader().GetThreadRecovery(f.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryMetadata(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	for _, tc := range []struct {
		name, fields string
		want         retryTail
	}{
		{"顾问状态", `"type":"custom_message","customType":"advisor-status"`, retryNeedsNoReplay},
		{"顾问", `"type":"custom_message","customType":"advisor"`, retryNeedsNoReplay},
		{"后台", `"type":"custom_message","customType":"async-result"`, retryNeedsNoReplay},
		{"模型", `"type":"model_change"`, retryNeedsNoReplay},
		{"思考", `"type":"thinking_level_change"`, retryNeedsNoReplay},
		{"系统记录", `"type":"custom","customType":"date-cwd-reminder"`, retryNeedsNoReplay},
		{"未知", `"type":"future_entry"`, retryUnknown},
		{"扩展消息", `"type":"custom_message","customType":"new-extension"`, retryUnknown},
		{"分支重置", `"type":"reset_boundary"`, retryUnknown},
		// ParseLine 强制把文件头写进 __session__ 合成槽，不能成为叶子。
		{"文件头不进入父链", `"type":"session"`, retryNeedsNoReplay},
		{"标题槽", `"type":"title"`, retryUnknown},
		{"用量", `"type":"model_usage"`, retryNeedsNoReplay},
		{"服务档位", `"type":"service_tier_change"`, retryNeedsNoReplay},
		{"预设", `"type":"model_preset"`, retryNeedsNoReplay},
		{"采样", `"type":"sampling_change"`, retryNeedsNoReplay},
		{"标签", `"type":"label"`, retryNeedsNoReplay},
		{"标题", `"type":"title_change"`, retryNeedsNoReplay},
		{"提示注入", `"type":"ttsr_injection"`, retryNeedsNoReplay},
		{"初始化", `"type":"session_init"`, retryNeedsNoReplay},
		{"模式", `"type":"mode_change"`, retryNeedsNoReplay},
		{"凭据固定", `"type":"credential_pin"`, retryNeedsNoReplay},
		{"压缩", `"type":"compaction"`, retryNeedsNoReplay},
		{"分支摘要", `"type":"branch_summary"`, retryNeedsNoReplay},
		{"辅助投递", `"type":"message","message":{"role":"custom","customType":"async-notify"}`, retryNeedsNoReplay},
		{"开发提醒", `"type":"message","message":{"role":"developer"}`, retryNeedsNoReplay},
		{"附加文件", `"type":"message","message":{"role":"fileMention"}`, retryNeedsNoReplay},
		{"扩展", `"type":"message","message":{"role":"hookMessage"}`, retryNeedsNoReplay},
		{"压缩投影", `"type":"message","message":{"role":"compactionSummary"}`, retryNeedsNoReplay},
		{"分支投影", `"type":"message","message":{"role":"branchSummary"}`, retryNeedsNoReplay},
		{"手动命令", `"type":"message","message":{"role":"bashExecution"}`, retryUnknown},
		{"手动脚本", `"type":"message","message":{"role":"pythonExecution"}`, retryUnknown},
		{"不进上下文的命令", `"type":"message","message":{"role":"bashExecution","excludeFromContext":true}`, retryNeedsNoReplay},
		{"用户消息", `"type":"custom_message","customType":"skill-prompt","attribution":"user"`, retryUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := f.thread(orb, StateIdle)
			f.appendLines(th, orb, "main.jsonl", 0, msgLine("start", "", "user", 1),
				`{"type":"message","id":"a","parentId":"start","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"call"}]}}`,
				`{"type":"message","id":"u","parentId":"a","message":{"role":"toolResult","toolCallId":"call","isError":true}}`, recoveryFailure,
				fmt.Sprintf(`{"id":"meta","parentId":"failed",%s}`, tc.fields))
			tail, err := recoveryTail(f.ctx, f.st.Reader(), db.ThreadRecovery{ThreadID: th.id, EntryID: "failed", File: "main.jsonl"})
			require.NoError(t, err)
			require.Equal(t, tc.want, tail)
		})
	}
}

// 只有模拟 orbd 的冲刷应答、额度读数和钟；落库、认领及 agent 流都走真实线程服务。
type recoveryOrbs struct{ *stubOrbs }

func (o recoveryOrbs) FlushEntries(context.Context, string, string) (bool, error) { return true, nil }

type recoveryLab struct {
	*fixture
	w      *recoveryWorker
	now    int64
	budget apigen.BudgetStatus
}

func newRecoveryLab(t *testing.T) *recoveryLab {
	l := &recoveryLab{now: time.Now().UnixMilli()}
	qs := quota.New(quota.Config{Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
		acct := apigen.ProviderLoginAccount{Type: "oauth", Quota: &apigen.ProviderLoginQuota{FetchedAt: time.Now().UnixMilli() + 1000, Limits: []apigen.ProviderLoginLimit{{UsedFraction: new(0.1)}}}}
		return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "lab", Accounts: []apigen.ProviderLoginAccount{acct}}}}, nil
	}})
	l.fixture = newFixture(t, Config{RecoveryQuota: qs})
	l.s.Close()
	l.s = New(l.s.cfg, l.st, recoveryOrbs{l.orbs})
	t.Cleanup(l.s.Close)
	l.w = &recoveryWorker{s: l.s, now: func() int64 { return l.now }, budget: func(context.Context) (apigen.BudgetStatus, error) { return l.budget, nil }}
	return l
}
func (l *recoveryLab) waiting() (*thread, *agentConn, db.ThreadRecovery) {
	th, a, _ := readyThread(l.fixture)
	l.appendLines(th, th.orbID, "main.jsonl", 0, msgLine("u", "", "user", 1), `{"type":"message","id":"failed","parentId":"u","message":{"role":"assistant","stopReason":"error"}}`)
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET provider='lab',model='m',phase='waiting',reason='quota',since=?,resume_at=?,due_at=? WHERE thread_id=?`, l.now-3600000, l.now, l.now, th.id)
	require.NoError(l.t, err)
	return th, a, l.load(th)
}
func (l *recoveryLab) load(th *thread) db.ThreadRecovery {
	l.t.Helper()
	r, err := l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.NoError(l.t, err)
	return r
}
func (w *recoveryWorker) step(ctx context.Context, id string) error {
	r, err := w.prepareFor(ctx, id, "")
	if r == nil || err != nil {
		return err
	}
	return w.dispatch(ctx, *r)
}
func (l *recoveryLab) step(th *thread) { l.t.Helper(); require.NoError(l.t, l.w.step(l.ctx, th.id)) }
func (l *recoveryLab) snapshot(th *thread, a *agentConn, state string) []string {
	l.t.Helper()
	done := make(chan error, 1)
	go func() { done <- l.w.step(l.ctx, th.id) }()
	select {
	case b := <-a.out:
		typ, _, _ := frameHeader(b)
		require.Equal(l.t, "get_state", typ)
		l.respond(th, string(b), true, state)
	case err := <-done:
		l.t.Fatalf("未核对 Core：%v", err)
	case <-time.After(2 * time.Second):
		l.t.Fatal("没有收到 get_state")
	}
	select {
	case err := <-done:
		require.NoError(l.t, err)
	case <-time.After(2 * time.Second):
		l.t.Fatal("投递未完成")
	}
	return sent(a)
}

const readyRecoveryState = `{"isSettled":true,"isStreaming":false,"supportsRetryWithoutToolReplay":true}`

func (l *recoveryLab) dispatch(th *thread, a *agentConn) string {
	l.t.Helper()
	frames := l.snapshot(th, a, readyRecoveryState)
	require.Len(l.t, frames, 1)
	var out struct {
		Type, OrynKey string
		ReplayTools   *bool
	}
	require.NoError(l.t, json.Unmarshal([]byte(frames[0]), &out))
	require.Equal(l.t, "retry", out.Type)
	require.Equal(l.t, new(false), out.ReplayTools)
	return out.OrynKey
}

func TestRecoveryClockAndRedelivery(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, r := l.waiting()
	l.now -= 1000
	l.step(th)
	require.Empty(t, sent(a))
	l.now += 2000
	key := l.dispatch(th, a)
	require.NotEmpty(t, key)
	logged := l.load(th)
	require.NotNil(t, logged.SentAt)
	require.EqualValues(t, 1, logged.Attempt)
	l.now -= 5000
	l.step(th)
	require.Empty(t, sent(a))
	// 两次断开都丢失控制面的内存，保留同一数据库和未前进的真实会话。
	for i := range 2 {
		l.s.Close()
		l.s = New(l.s.cfg, l.st, recoveryOrbs{l.orbs})
		t.Cleanup(l.s.Close)
		l.w.s = l.s
		var err error
		th, err = l.s.get(l.ctx, r.ThreadID)
		require.NoError(t, err)
		a = fakeAgent(8)
		attach(th, a, apigen.AgentStatusReady)
		l.now += 120000
		if i == 0 {
			require.Equal(t, key, l.dispatch(th, a))
			require.NotNil(t, l.load(th).ResentAt)
		} else {
			require.Empty(t, l.snapshot(th, a, readyRecoveryState))
			require.Equal(t, "delivery_unknown", l.load(th).Reason)
		}
	}
}

func TestRecoveryAdmission(t *testing.T) {
	for _, reason := range []string{"budget", "archived", "manual_stop", "timeout"} {
		t.Run(reason, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			switch reason {
			case "budget":
				l.budget.Budget.Enabled = true
				l.budget.Month.Level = apigen.BudgetLevelOver
			case "archived":
				_, err := l.st.DB.Exec(`UPDATE threads SET archived_at=1 WHERE id=?`, th.id)
				require.NoError(t, err)
			case "manual_stop":
				_, err := l.st.DB.Exec(`INSERT INTO orb_events(orb_id,ts,from_state,to_state,detail) VALUES (?,?,'ready','stopping','{"reason":"manual"}')`, th.orbID, r.Since+1)
				require.NoError(t, err)
			case "timeout":
				l.now += recoveryHorizon.Milliseconds()
			}
			l.step(th)
			require.Empty(t, sent(a))
			require.Equal(t, reason, l.load(th).Reason)
			require.Nil(t, l.load(th).DueAt)
		})
	}
}

func TestRecoveryRecheckAtDeadline(t *testing.T) {
	for _, reason := range []string{"unreadable", "signed_out", "unknown", "exhausted"} {
		t.Run(reason, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			next := time.Now().Add(2 * time.Hour).UnixMilli()
			acct := apigen.RelayQuotaAccount{Key: "one", Name: "private"}
			read := apigen.RelayQuotaReading{}
			switch reason {
			case "unreadable":
				acct.NoReading = new(true)
				read.Error = &apigen.RelayQuotaError{Code: apigen.RelayErrUnauthorized}
			case "signed_out":
				acct.Error = new(apigen.RelayQuotaLoginExpired)
			case "exhausted":
				acct.Windows = []apigen.RelayQuotaWindow{{UsedFraction: new(1.0), ResetsAt: &next}}
			case "unknown":
				read.Error = &apigen.RelayQuotaError{Code: apigen.RelayErrTimeout}
			}
			read.Accounts = []apigen.RelayQuotaAccount{acct}
			l.s.cfg.RecoveryQuota = quota.New(quota.Config{Relay: func(context.Context, string, bool) (apigen.RelayQuota, bool, error) {
				return apigen.RelayQuota{Provider: "lab", Reading: read, Bindings: apigen.RelayQuotaBindings{"one": {"*"}}}, true, nil
			}})
			if reason == "unreadable" {
				l.dispatch(th, a)
				base, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: r.File})
				require.NoError(t, err)
				l.appendLines(th, th.orbID, r.File, base.ByteOffset, `{"type":"message","id":"second","parentId":"failed","message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":429}}`)
				require.Eventually(t, func() bool { return l.load(th).Reason == "unreadable" }, 2*time.Second, 5*time.Millisecond)
				require.Contains(t, recoverySummary(l.load(th)).Actions, apigen.RecoverySettings)
				return
			}
			l.step(th)
			require.Empty(t, sent(a))
			after := l.load(th)
			switch reason {
			case "signed_out":
				require.Equal(t, "signed_out", after.Reason)
				require.Nil(t, after.DueAt)
				require.Contains(t, recoverySummary(after).Actions, apigen.RecoveryLogin)
			case "exhausted":
				require.Equal(t, &next, after.DueAt)
				require.Zero(t, after.Attempt)
			case "unknown":
				require.Equal(t, r.ResumeAt, after.ResumeAt)
				require.Greater(t, *after.DueAt, l.now)
				require.Equal(t, after.CheckAt, after.DueAt)
			}
		})
	}
}

func TestRecoveryFirstFlight(t *testing.T) {
	l := newRecoveryLab(t)
	var threads []*thread
	var agents []*agentConn
	for range 4 {
		th, a, _ := l.waiting()
		threads = append(threads, th)
		agents = append(agents, a)
	}
	l.dispatch(threads[0], agents[0])
	l.step(threads[1])
	require.Equal(t, "queued", l.load(threads[1]).Phase)
	th := threads[0]
	base, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: "main.jsonl"})
	require.NoError(t, err)
	l.appendLines(th, th.orbID, "main.jsonl", base.ByteOffset, `{"type":"message","id":"ok","parentId":"failed","message":{"role":"assistant","stopReason":"toolUse"}}`)
	l.now += 5000
	l.dispatch(threads[1], agents[1])
	l.dispatch(threads[2], agents[2])
	l.step(threads[3])
	require.Empty(t, sent(agents[3]))
	require.Equal(t, "queued", l.load(threads[3]).Phase)
}

func TestRecoveryLeafBatch(t *testing.T) {
	const jump = `{"type":"custom","customType":"oryn-leaf","id":"mark","parentId":"failed","activeLeafId":"u"}`
	const fail = `{"type":"message","id":"again","parentId":"u","message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":429}}`
	for _, split := range []bool{false, true} {
		t.Run(fmt.Sprintf("拆批=%t", split), func(t *testing.T) {
			l := newRecoveryLab(t)
			th, _, r := l.waiting()
			l.frame(th, `{"type":"agent_start"}`)
			c, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: r.File})
			require.NoError(t, err)
			if split {
				_, end := l.appendLines(th, th.orbID, r.File, c.ByteOffset, jump)
				_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
				l.appendLines(th, th.orbID, r.File, end, fail)
			} else {
				l.appendLines(th, th.orbID, r.File, c.ByteOffset, jump, fail)
			}
			require.Equal(t, "again", l.load(th).EntryID)
		})
	}
}

func TestRecoveryAnswered(t *testing.T) {
	for _, tc := range []string{"稍后到期", "等主人", "静止已追平", "忙碌不空转"} {
		t.Run(tc, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			l.dispatch(th, a)
			c, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: r.File})
			require.NoError(t, err)
			l.appendLines(th, th.orbID, r.File, c.ByteOffset, `{"type":"message","id":"q","parentId":"failed","message":{"role":"assistant","stopReason":"toolUse"}}`)
			l.now += time.Minute.Milliseconds()
			switch tc {
			case "稍后到期":
				next, b, _ := l.waiting()
				l.dispatch(next, b)
			case "等主人":
				th.mu.Lock()
				th.state = StateAwaitingInput
				th.live.working = true
				th.mu.Unlock()
				l.step(th)
				_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
				require.Empty(t, sent(a))
			case "静止已追平":
				require.Empty(t, l.snapshot(th, a, readyRecoveryState))
				_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
			case "忙碌不空转":
				l.frame(th, `{"type":"agent_start"}`)
				l.step(th)
				require.GreaterOrEqual(t, *l.load(th).DueAt-l.now, (30 * time.Second).Milliseconds())
			}
		})
	}
}

func (l *recoveryLab) runScheduler() {
	ctx, cancel := context.WithCancel(l.ctx)
	done := make(chan struct{})
	go func() { defer close(done); l.w.run(ctx) }()
	l.t.Cleanup(func() { cancel(); <-done })
}

func TestRecoveryIsolateProviders(t *testing.T) {
	for _, n := range []int{1, 40} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			l := newRecoveryLab(t)
			for range n {
				l.waiting()
			}
			_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET provider='slow',since=since-1,due_at=due_at-1,phase='queued'`)
			require.NoError(t, err)
			fast, _, _ := l.waiting()
			slowEntered, fastEntered := make(chan struct{}, 1), make(chan struct{}, 1)
			l.s.cfg.RecoveryQuota = quota.New(quota.Config{Relay: func(ctx context.Context, p string, _ bool) (apigen.RelayQuota, bool, error) {
				if p == "slow" {
					select {
					case slowEntered <- struct{}{}:
					default:
					}
					<-ctx.Done()
				} else {
					select {
					case fastEntered <- struct{}{}:
					default:
					}
				}
				return apigen.RelayQuota{}, false, errors.New("读数暂缺")
			}})
			l.runScheduler()
			for _, ch := range []chan struct{}{slowEntered, fastEntered} {
				select {
				case <-ch:
				case <-time.After(time.Second):
					t.Fatal("另一供应商不应等待慢请求完成", fast.id)
				}
			}
		})
	}
}

func TestRecoveryOneReadingPerBatch(t *testing.T) {
	l := newRecoveryLab(t)
	var threads []*thread
	for range 4 {
		th, _, _ := l.waiting()
		threads = append(threads, th)
	}
	var reads atomic.Int32
	l.s.cfg.RecoveryQuota = quota.New(quota.Config{Relay: func(context.Context, string, bool) (apigen.RelayQuota, bool, error) {
		reads.Add(1)
		return apigen.RelayQuota{}, false, errors.New("读数暂缺")
	}})
	l.runScheduler()
	require.Eventually(t, func() bool {
		for _, th := range threads {
			if *l.load(th).DueAt <= l.now {
				return false
			}
		}
		return true
	}, time.Second, 5*time.Millisecond)
	require.EqualValues(t, 1, reads.Load())
}

func TestRecoveryNoSlot(t *testing.T) {
	l := newRecoveryLab(t)
	first, a, _ := l.waiting()
	l.dispatch(first, a)
	next, b, _ := l.waiting()
	var budgets, quotas int
	l.w.budget = func(context.Context) (apigen.BudgetStatus, error) { budgets++; return apigen.BudgetStatus{}, nil }
	l.s.cfg.RecoveryQuota = quota.New(quota.Config{Relay: func(context.Context, string, bool) (apigen.RelayQuota, bool, error) {
		quotas++
		return apigen.RelayQuota{}, false, errors.New("不应请求")
	}})
	l.step(next)
	require.Zero(t, quotas)
	require.Zero(t, budgets)
	require.Empty(t, sent(b))
	require.Equal(t, "queued", l.load(next).Phase)
}

func TestRecoveryOldestFirst(t *testing.T) {
	l := newRecoveryLab(t)
	older, a, _ := l.waiting()
	newer, b, _ := l.waiting()
	_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET since=since-1000 WHERE thread_id=?`, older.id)
	require.NoError(t, err)
	_, err = l.st.DB.Exec(`UPDATE thread_recoveries SET due_at=due_at-100 WHERE thread_id=?`, newer.id)
	require.NoError(t, err)
	l.runScheduler()
	select {
	case <-a.out:
	case <-b.out:
		t.Fatal("刚推迟过扫描时间的老任务仍应先试")
	case <-time.After(time.Second):
		t.Fatal("没有投递")
	}
}

func TestRecoveryWakeAttempts(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, _ := l.waiting()
	l.orbs.wakeErr = orbs.ErrRunnerOffline
	for i, d := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 0} {
		l.setOrbState(th.orbID, "stopped")
		l.s.applyOrbState(th.orbID, "stopped", int64(i+1000), false)
		l.step(th)
		r := l.load(th)
		require.EqualValues(t, i+1, r.WakeAttempts)
		require.Zero(t, r.Attempt)
		if d > 0 {
			require.Equal(t, new(l.now+d.Milliseconds()), r.DueAt)
			l.now = *r.DueAt
		}
	}
	require.Equal(t, "stopped", l.load(th).Phase)
	require.Equal(t, "runner_offline", *l.load(th).WakeReason)
}

func TestRecoveryRetryRetreatAndLimits(t *testing.T) {
	for _, tc := range []struct {
		name        string
		attempt     int
		age, since  time.Duration
		progress    bool
		wantAttempt int
		reason      string
	}{
		{"再次用完继承起点", 1, time.Minute, time.Hour, false, 1, "quota_unknown"},
		{"三轮停", 3, time.Minute, time.Hour, true, 3, "attempt_limit"},
		{"总共一天停", 2, time.Minute, 25 * time.Hour, false, 2, "timeout"},
		{"半小时后没有进展仍延续", 2, 31 * time.Minute, time.Hour, false, 2, "quota_unknown"},
		{"半小时后有进展算新轮", 2, 31 * time.Minute, time.Hour, true, 0, "quota_unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, _, _ := l.waiting()
			other, _, _ := l.waiting()
			since := l.now - tc.since.Milliseconds()
			_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET sent_at=?,since=?,attempt=?,phase='resuming' WHERE thread_id=?`, l.now-tc.age.Milliseconds(), since, tc.attempt, th.id)
			require.NoError(t, err)
			l.frame(th, `{"type":"agent_start"}`)
			base, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: "main.jsonl"})
			require.NoError(t, err)
			_, end := l.appendLines(th, th.orbID, "main.jsonl", base.ByteOffset, `{"type":"custom","customType":"oryn-leaf","id":"mark","parentId":"failed","activeLeafId":"u"}`)
			kept := l.load(th)
			require.NotNil(t, kept.SentAt)
			require.Equal(t, "started", kept.Progress)
			parent := "u"
			if tc.progress {
				_, end = l.appendLines(th, th.orbID, "main.jsonl", end, `{"type":"message","id":"step","parentId":"u","message":{"role":"assistant","stopReason":"toolUse"}}`, `{"type":"message","id":"result","parentId":"step","message":{"role":"toolResult","isError":false}}`)
				require.Equal(t, "answered", l.load(th).Progress)
				parent = "result"
			}
			l.appendLines(th, th.orbID, "main.jsonl", end, fmt.Sprintf(`{"type":"message","id":"again","parentId":%q,"message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":429}}`, parent))
			row := l.load(th)
			require.Equal(t, "again", row.EntryID)
			require.Equal(t, tc.reason, row.Reason)
			require.EqualValues(t, tc.wantAttempt, row.Attempt)
			if tc.reason == "attempt_limit" {
				require.Equal(t, "attempt_limit", l.load(other).Reason)
				require.NotNil(t, row.ResumeAt)
				require.Equal(t, l.load(other).ResumeAt, row.ResumeAt, "最后一条和被它停下的同组只能产生一条提醒")
				require.Nil(t, l.load(other).DueAt)
			}
			if tc.wantAttempt > 0 {
				require.Equal(t, since, row.Since)
				require.True(t, row.Serial)
			} else {
				require.Greater(t, row.Since, since)
			}
			if row.Phase == "stopped" {
				require.Nil(t, row.DueAt)
			}
		})
	}
}

func TestRecoveryWakeAndClockEdges(t *testing.T) {
	for _, st := range []string{"stopped", "frozen"} {
		t.Run(st, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			l.setOrbState(th.orbID, st)
			l.s.applyOrbState(th.orbID, st, 1000, false)
			l.orbs.beforeWakeIf = func(orb string) {
				_, err := l.st.DB.Exec(`INSERT INTO orb_events(orb_id,ts,from_state,to_state,detail) VALUES (?,?,'ready','stopping','{"reason":"manual"}')`, orb, r.Since+1)
				require.NoError(t, err)
			}
			l.step(th)
			require.Empty(t, sent(a))
			require.Empty(t, l.orbs.wakes)
			require.Equal(t, "manual_stop", l.load(th).Reason)
		})
	}
	t.Run("核查期间回拨", func(t *testing.T) {
		l := newRecoveryLab(t)
		th, a, r := l.waiting()
		l.w.budget = func(context.Context) (apigen.BudgetStatus, error) { l.now -= 10000; return apigen.BudgetStatus{}, nil }
		l.step(th)
		require.Empty(t, sent(a))
		require.Equal(t, r.Revision, l.load(th).Revision)
	})
	t.Run("重启前已受理且仍在跑", func(t *testing.T) {
		l := newRecoveryLab(t)
		th, a, _ := l.waiting()
		l.dispatch(th, a)
		l.now += 120000
		require.Empty(t, l.snapshot(th, a, `{"isSettled":false,"isStreaming":true}`))
		require.Equal(t, "started", l.load(th).Progress)
		l.now += 120000
		require.Empty(t, l.snapshot(th, a, readyRecoveryState))
		require.Nil(t, l.load(th).ResentAt)
	})
}

func TestRecoveryFirstFlightThenSuccess(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, _ := l.waiting()
	l.dispatch(th, a)
	base, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: "main.jsonl"})
	require.NoError(t, err)
	l.appendLines(th, th.orbID, "main.jsonl", base.ByteOffset, `{"type":"message","id":"answer","parentId":"failed","message":{"role":"assistant","stopReason":"stop"}}`)
	l.now += 120000
	l.step(th)
	require.Empty(t, sent(a))
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryTakeover(t *testing.T) {
	for _, frame := range []string{
		`{"type":"prompt","message":"new"}`, `{"type":"steer","message":"add"}`, `{"type":"follow_up","message":"later"}`,
		`{"type":"retry"}`, `{"type":"switch_leaf","entryId":"u"}`, `{"type":"navigate_tree","targetId":"u"}`,
		`{"type":"set_model","provider":"lab","modelId":"other"}`, `{"type":"set_model_role","role":"fast","modelId":"lab/other"}`, `{"type":"cycle_model"}`,
		`{"type":"apply_model_preset","name":"fast"}`, `{"type":"clear_model_preset"}`,
		`{"type":"oryn_select_model","role":"fast"}`, `{"type":"oryn_select_model","provider":"lab","modelId":"other"}`,
	} {
		t.Run(frame, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.waiting()
			done := make(chan error, 1)
			go func() { done <- l.w.step(l.ctx, th.id) }()
			check := recvFrame(t, a)
			require.Equal(t, []string{"get_state"}, typesOf([]string{check}))
			require.NoError(t, l.s.Command(l.ctx, th.id, []byte(frame), noReply))
			l.respond(th, check, true, readyRecoveryState)
			require.NoError(t, <-done)
			require.Equal(t, typesOf([]string{frame}), typesOf(sent(a)))
			_, err := l.st.Reader().GetThreadRecovery(l.ctx, th.id)
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestRecoveryStopAtDeadline(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, initial := l.waiting()
	done := make(chan error, 1)
	go func() { done <- l.w.step(l.ctx, th.id) }()
	check := recvFrame(t, a)
	require.Equal(t, []string{"get_state"}, typesOf([]string{check}))
	current := l.load(th)
	require.Greater(t, current.Revision, initial.Revision)
	require.Error(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: initial.ID, Revision: initial.Revision}))
	require.NoError(t, l.s.StopWaitingRecovery(l.ctx, th.id, apigen.StopThreadRecoveryRequest{ID: current.ID, Revision: current.Revision}))
	l.respond(th, check, true, readyRecoveryState)
	require.NoError(t, <-done)
	require.Empty(t, sent(a))
	_, err := l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryStopBound(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, _ := l.waiting()
	g := &stopFixture{fixture: l.fixture, th: th, a: a}
	g.coreTurn("fresh")
	err := l.s.Command(l.ctx, th.id, []byte(`{"type":"abort","orynTurn":"stale"}`), noReply)
	require.Equal(t, CodeTurnChanged, stopCode(err))
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Empty(t, sent(a))
	require.NoError(t, l.s.Command(l.ctx, th.id, g.abort(), noReply))
	require.Contains(t, recvFrame(t, a), `"orynTurn":"fresh"`)
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryUnarchive(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, r := l.waiting()
	_, err := l.st.DB.Exec(`CREATE TRIGGER reject_archive BEFORE UPDATE OF archived_at ON threads BEGIN SELECT RAISE(ABORT,'archive failed'); END`)
	require.NoError(t, err)
	_, err = l.s.Patch(l.ctx, th.id, apigen.ThreadPatch{Archived: new(true)})
	require.ErrorContains(t, err, "archive failed")
	require.Equal(t, r.ID, l.load(th).ID)
	_, err = l.st.DB.Exec(`DROP TRIGGER reject_archive`)
	require.NoError(t, err)
	for _, archive := range []bool{true, false} {
		_, err = l.s.Patch(l.ctx, th.id, apigen.ThreadPatch{Archived: &archive})
		require.NoError(t, err)
	}
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestRecoveryOneClaim(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, r := l.waiting()
	var wg sync.WaitGroup
	got := make(chan bool, 2)
	for range 2 {
		wg.Go(func() {
			row := r
			ok, err := l.w.claim(l.ctx, &row)
			if err != nil {
				t.Error(err)
			}
			got <- ok
		})
	}
	wg.Wait()
	require.NotEqual(t, <-got, <-got)
	l.s.Close()
	off := New(Config{}, l.st, l.orbs)
	t.Cleanup(off.Close)
	require.NoError(t, off.StartRecovery(l.ctx, nil))
	_, err := l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.True(t, errors.Is(err, sql.ErrNoRows))
}
