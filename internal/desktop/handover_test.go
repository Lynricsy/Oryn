package desktop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M37 热换改绑：HandOver 把 Profile 绑定（原模式）、独占租约与桌面出口临时覆盖（跨计划契约 8）移交给新 orb，并与
// inTx 同一事务；事务失败时什么都不变、旧 orb 按原绑定重新装载。
func TestHandOver(t *testing.T) {
	t.Run("exclusive", func(t *testing.T) {
		e := newEnv(t)
		var mu sync.Mutex
		var changed []string
		e.svc.cfg.BindingChanged = func(_ context.Context, orbID string) {
			mu.Lock()
			changed = append(changed, orbID)
			mu.Unlock()
		}
		p := e.profile("work")
		from, to := e.orb("A"), e.orb("")
		e.bind(from, p, "")
		e.svc.BeforeReady(e.ctx, from)
		e.dirty(from, "logged-in")
		override := "bpx_" + ids.New("x")
		require.NoError(t, e.st.Q.SetOrbDesktopProxyOverride(e.ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: from, ProxyOverride: &override, Now: 1, Screen: "main"}))
		before := e.desk(from)

		ran := false
		require.NoError(t, e.svc.HandOver(e.ctx, from, to, func(q *db.Queries) error {
			ran = true
			// inTx 与移交同一事务：此刻新租约已在事务里取得
			pr, err := q.GetBrowserProfile(e.ctx, p)
			require.NoError(t, err)
			require.NotNil(t, pr.HolderOrbID)
			assert.Equal(t, to, *pr.HolderOrbID)
			return nil
		}))
		assert.True(t, ran)
		assert.Contains(t, e.fo.orbd(from).requests(), "GET /desktop/profile/export?mode=closed", "旧 orb 先关闭式保存")
		assert.EqualValues(t, 1, e.get(p).Revision)
		require.NotNil(t, e.get(p).HolderOrbID)
		assert.Equal(t, to, *e.get(p).HolderOrbID, "租约在新 orb")
		after := e.desk(to)
		require.NotNil(t, after.ProfileID)
		assert.Equal(t, p, *after.ProfileID)
		assert.Equal(t, before.ProfileMode, after.ProfileMode, "Profile 绑定模式相同")
		require.NotNil(t, after.ProxyOverride)
		assert.Equal(t, *before.ProxyOverride, *after.ProxyOverride, "proxy_override 原样带到新 orb")
		assert.Nil(t, e.desk(from).ProfileID, "旧 orb 不再绑定")
		lastReq := last(e.fo.orbd(to).requests())
		assert.True(t, strings.HasPrefix(lastReq, "PUT /desktop/profile?") && strings.Contains(lastReq, p), "新 orb 装载 Profile，实际 %q", lastReq)
		mu.Lock()
		assert.Equal(t, []string{to}, changed, "通知新 orb 的出口重新下发")
		mu.Unlock()
	})
	t.Run("readonly_and_override_direct", func(t *testing.T) {
		e := newEnv(t)
		p := e.profile("shared")
		holder, from, to := e.orb("H"), e.orb("A"), e.orb("")
		e.bind(holder, p, "")
		e.svc.BeforeReady(e.ctx, holder)
		e.bind(from, p, apigen.BrowserProfileModeReadonly)
		direct := ""
		require.NoError(t, e.st.Q.SetOrbDesktopProxyOverride(e.ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: from, ProxyOverride: &direct, Now: 1, Screen: "main"}))
		require.NoError(t, e.svc.HandOver(e.ctx, from, to, func(*db.Queries) error { return nil }))
		after := e.desk(to)
		require.NotNil(t, after.ProfileID)
		assert.Equal(t, accessReadonly, after.ProfileMode, "只读绑定原样复制")
		require.NotNil(t, after.ProxyOverride)
		assert.Equal(t, "", *after.ProxyOverride, "临时直连同样带过去")
		assert.Equal(t, holder, *e.get(p).HolderOrbID, "只读不涉及租约")
		assert.NotContains(t, e.fo.orbd(from).requests(), "GET /desktop/profile/export?mode=closed")
	})
	t.Run("tx_fails", func(t *testing.T) {
		e := newEnv(t)
		p := e.profile("work")
		from, to := e.orb("A"), e.orb("")
		e.bind(from, p, "")
		e.svc.BeforeReady(e.ctx, from)
		e.dirty(from, "v1")
		override := "bpx_keep"
		require.NoError(t, e.st.Q.SetOrbDesktopProxyOverride(e.ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: from, ProxyOverride: &override, Now: 1, Screen: "main"}))
		boom := errors.New("threads changed")
		err := e.svc.HandOver(e.ctx, from, to, func(*db.Queries) error { return boom })
		require.ErrorIs(t, err, boom)
		require.NotNil(t, e.get(p).HolderOrbID)
		assert.Equal(t, from, *e.get(p).HolderOrbID, "租约仍在旧 orb")
		assert.Equal(t, p, *e.desk(from).ProfileID, "旧绑定不变")
		_, ok, err := e.svc.getDesktop(e.ctx, mainKey(to))
		require.NoError(t, err)
		assert.False(t, ok, "新 orb 没有任何桌面状态")
		lastReq := last(e.fo.orbd(from).requests())
		assert.True(t, strings.HasPrefix(lastReq, "PUT /desktop/profile?") && strings.Contains(lastReq, p), "按原绑定重新装载，实际 %q", lastReq)
	})
	t.Run("no_desktop_row", func(t *testing.T) {
		e := newEnv(t)
		from, to := e.orb("A"), e.orb("")
		ran := false
		require.NoError(t, e.svc.HandOver(e.ctx, from, to, func(*db.Queries) error { ran = true; return nil }))
		assert.True(t, ran)
		_, ok, err := e.svc.getDesktop(e.ctx, mainKey(to))
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Empty(t, e.fo.orbd(to).requests())
	})
}

// 搬迁进行中不能改 orb 的 Profile 绑定（orb_swapping），且不关旧浏览器。
func TestHandOverSetOrbProfileBlockedWhileSwapping(t *testing.T) {
	e := newEnv(t)
	p1, p2 := e.profile("one"), e.profile("two")
	a := e.orb("A")
	e.bind(a, p1, "")
	e.svc.BeforeReady(e.ctx, a)
	snap := ids.Snapshot()
	require.NoError(t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: ids.New("swp"), Kind: "snapshot", Stage: "quiesce", FromOrbID: &a,
		SnapshotID: &snap, TargetProvider: e.provID, TargetType: "large", RequestedBy: "owner", Now: 1}))
	err := e.svc.SetOrbProfile(e.ctx, a, "", p2, "")
	var de *Error
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "orb_swapping", de.Code)
	assert.Equal(t, p1, *e.desk(a).ProfileID)
	assert.NotContains(t, e.fo.orbd(a).requests(), "GET /desktop/profile/export?mode=closed")
}
