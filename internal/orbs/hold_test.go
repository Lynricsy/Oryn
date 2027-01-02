package orbs

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (h *harness) sql(q string, args ...any) {
	h.t.Helper()
	_, err := h.st.DB.ExecContext(context.Background(), q, args...)
	require.NoError(h.t, err)
}

// 保存工作区而唤醒的 orb 连上之后停在 connecting：不发 resume.run（resume 脚本与受管服务都由它启动），连接超时、周期对账与
// link 重连都不改变这一点；保存失败后可以从 connecting 停机；取消保存后 Resume 接着走到 ready。
func TestHoldSourceNoResume(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, func(c *Config) { c.ConnectTimeout = 200 * time.Millisecond; c.EvalInterval = 20 * time.Millisecond })
	o, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(o.ID, StateReady, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, o.ID, PauseStop))
	h.waitState(o.ID, StateStopped, 10*time.Second)

	hold := func() {
		h.sql(`INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, started_at)
			VALUES ('wsa_A', ?, ?, 'medium', 'reclaim', 'exporting', 1)`, o.ID, o.ProviderID)
	}
	state := func() string {
		cur, err := h.svc.Get(ctx, o.ID)
		require.NoError(t, err)
		return cur.State
	}
	linked := func() bool { l := h.svc.currentLink(o.ID); return l != nil && l.helloSeen() }
	hold()
	before := len(drv.orbd(o.ID).methods())
	require.NoError(t, h.svc.Wake(ctx, o.ID))
	require.Eventually(t, linked, 10*time.Second, 5*time.Millisecond)
	time.Sleep(600 * time.Millisecond) // 三倍连接超时、多轮对账
	assert.Equal(t, StateConnecting, state(), "连上之后停住，也不因为连接超时失败")
	assert.NotContains(t, drv.orbd(o.ID).methods()[before:], "resume.run")

	// 保存失败：从 connecting 停机
	require.NoError(t, h.svc.StopForArchive(ctx, o.ID))
	h.waitState(o.ID, StateStopped, 10*time.Second)

	// 再来一次，这次主人要用：保存取消后接着走完
	require.NoError(t, h.svc.Wake(ctx, o.ID))
	require.Eventually(t, linked, 10*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	require.Equal(t, StateConnecting, state())
	h.sql(`UPDATE workspace_archives SET state = 'failed' WHERE id = 'wsa_A'`)
	h.svc.Resume(o.ID)
	h.waitState(o.ID, StateReady, 10*time.Second)
	assert.Contains(t, drv.orbd(o.ID).methods(), "resume.run")
}

// 等着导入工作区的目标 orb：先只跑 setup（deferResume），停下来等导入；搬迁离开 import 之后才 resume.run、进入 ready。
func TestHoldTargetAwaitsImport(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate, FeatureSetupDeferResume}, true, nil)
	ctx := context.Background()
	e.sql(`INSERT INTO swap_ops (id, kind, stage, target_provider, target_type, requested_by, created_at, updated_at)
		VALUES ('swp_A', 'restore', 'create_orb', '', '', 'owner', 1, 1)`)
	o, err := e.svc.Create(ctx, CreateParams{SwapOp: "swp_A"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return e.svc.AwaitingImport(o.ID) }, 10*time.Second, 5*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, StateSettingUp, mustOrb(t, e, o.ID).State)
	assert.Equal(t, []string{"setup.run"}, e.drv.orbd(o.ID).methods())
	assert.True(t, *e.setupCalls(o.ID)[0].DeferResume)

	e.sql(`UPDATE swap_ops SET stage = 'import' WHERE id = 'swp_A'`)
	time.Sleep(200 * time.Millisecond)
	assert.True(t, e.svc.AwaitingImport(o.ID), "导入期间仍然等着")

	// link 断开（控制面重启、网络抖动）后重新停在同一处
	e.drv.orbd(o.ID).disconnect()
	require.Eventually(t, func() bool { return !e.svc.AwaitingImport(o.ID) }, 10*time.Second, time.Millisecond)
	require.NoError(t, e.drv.orbd(o.ID).connect())
	require.Eventually(t, func() bool { return e.svc.AwaitingImport(o.ID) }, 10*time.Second, 5*time.Millisecond)
	assert.False(t, slices.Contains(e.drv.orbd(o.ID).methods(), "resume.run"))

	e.sql(`UPDATE swap_ops SET stage = 'probe' WHERE id = 'swp_A'`)
	e.waitState(o.ID, StateReady, 10*time.Second)
	ms := e.drv.orbd(o.ID).methods()
	assert.Equal(t, "resume.run", ms[len(ms)-1])
}

func TestOwnerStopCancelsRecovery(t *testing.T) {
	for _, from := range []string{StateReady, StateFrozen, StateStopped} {
		t.Run(from, func(t *testing.T) {
			b := newBare(t, nil)
			o, other := b.orb(from, 1), b.orb(StateReady, 1)
			_, err := b.st.DB.Exec(`INSERT INTO threads(id,orb_id,state_changed_at,session_dir,created_at,updated_at)
				VALUES ('a',?,1,'a',1,1),('b',?,1,'b',1,1)`, o.ID, other.ID)
			require.NoError(t, err)
			_, err = b.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
				SELECT id,'r'||id,'m','failed','lab','m','waiting','quota',1,2 FROM threads WHERE id IN ('a','b')`)
			require.NoError(t, err)
			require.NoError(t, b.svc.PauseByOwner(t.Context(), o.ID, PauseStop))
			var remaining string
			require.NoError(t, b.st.DB.QueryRow(`SELECT group_concat(thread_id) FROM thread_recoveries`).Scan(&remaining))
			require.Equal(t, "b", remaining)
		})
	}
}

func TestOwnerStopSettlesOrbHeldAnswers(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, from, mode string
		owner, stop      bool
	}{
		{"ready", StateReady, PauseStop, true, true},
		{"frozen", StateFrozen, PauseStop, true, true},
		{"freeze", StateReady, PauseFreeze, true, false},
		{"system", StateReady, PauseStop, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBare(t, nil)
			o, other := b.orb(tc.from, 1), b.orb(StateReady, 1)
			_, err := b.st.DB.Exec(`INSERT INTO threads(id,orb_id,state_changed_at,session_dir,created_at,updated_at)
				VALUES ('a',?,1,'a',1,1),('b',?,1,'b',1,1),('c',?,1,'c',1,1)`, o.ID, o.ID, other.ID)
			require.NoError(t, err)
			_, err = b.st.DB.Exec(`INSERT INTO held_answers(id,thread_id,kind,request_id,key,state,body_enc,held_at,send_at,settled_at) VALUES
				('a','a','ui','1','a','held',x'01',1,3001,NULL),
				('b','b','question','2','b','held',x'02',1,3001,NULL),
				('c','c','ui','3','c','held',x'03',1,3001,NULL),
				('sending','a','ui','4','d','sending',x'04',1,2,NULL),
				('sent','a','ui','5','e','sent',NULL,1,2,3)`)
			require.NoError(t, err)
			_, err = b.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
				VALUES ('a','r','m','failed','lab','m','waiting','quota',1,2)`)
			require.NoError(t, err)
			get := func(id string) db.HeldAnswer {
				r, err := b.st.Q.GetHeldAnswer(ctx, id)
				require.NoError(t, err)
				return r
			}
			before := []db.HeldAnswer{get("a"), get("b"), get("c"), get("sending"), get("sent")}
			pause := b.svc.Pause
			if tc.owner {
				pause = b.svc.PauseByOwner
			}
			if tc.stop {
				_, err = b.st.DB.Exec(`CREATE TRIGGER fail_stop BEFORE INSERT ON orb_events BEGIN SELECT RAISE(ABORT,'stop failed'); END`)
				require.NoError(t, err)
				require.ErrorContains(t, pause(ctx, o.ID, tc.mode), "stop failed")
				require.Equal(t, tc.from, b.state(o.ID))
				require.Equal(t, before[0], get("a"))
				_, err = b.st.Reader().GetThreadRecovery(ctx, "a")
				require.NoError(t, err, "停机回滚不能撤销等待")
				_, err = b.st.DB.Exec(`DROP TRIGGER fail_stop`)
				require.NoError(t, err)
			}
			require.NoError(t, pause(ctx, o.ID, tc.mode))
			var pending bool
			require.NoError(t, b.st.DB.QueryRow(`SELECT EXISTS (SELECT 1 FROM thread_recoveries WHERE thread_id='a')`).Scan(&pending))
			require.Equal(t, !tc.stop, pending)
			cur, err := b.st.Q.GetOrb(ctx, o.ID)
			require.NoError(t, err)
			for _, want := range before {
				if tc.stop && want.ThreadID != "c" && want.State == "held" {
					want.State, want.BodyEnc, want.Reason, want.SettledAt = "failed", nil, new("stopped"), &cur.StateChangedAt
				}
				assert.Equal(t, want, get(want.ID), want.ID)
			}
		})
	}
}

// 续投重启前的消息时只有主人自己停的 orb 才不叫醒：保存工作区与系统发起的停机都不算。
func TestOnlyManualPauseCountsAsOwner(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, newFakeDriver(), nil, nil)
	o, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		stop func() error
		want bool
	}{
		{"保存工作区", func() error { return h.svc.StopForArchive(ctx, o.ID) }, false},
		{"系统停机", func() error { return h.svc.Pause(ctx, o.ID, PauseStop) }, false},
		{"主人停机", func() error { return h.svc.PauseByOwner(ctx, o.ID, PauseStop) }, true},
	} {
		h.waitState(o.ID, StateReady, 10*time.Second)
		require.NoError(t, tc.stop(), tc.name)
		h.waitState(o.ID, StateStopped, 10*time.Second)
		paused, err := h.svc.st.Q.OrbPausedByOwnerSince(ctx, db.OrbPausedByOwnerSinceParams{OrbID: o.ID, Since: 0})
		require.NoError(t, err)
		assert.Equal(t, tc.want, paused, tc.name)
		require.NoError(t, h.svc.Wake(ctx, o.ID))
	}
}
