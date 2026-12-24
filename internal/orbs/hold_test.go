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
