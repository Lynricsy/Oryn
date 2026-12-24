package threads_test

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// M39 S7：跨 provider 热换（kind = transfer：quiesce → export → create_orb → import → probe → rebind → done）。

func (w *wsEnv) transfer(orbID string) threads.OrbSwap {
	w.t.Helper()
	v, err := w.s.SwapOrb(w.ctx, threads.SwapRequest{OrbID: orbID, Type: "medium", Provider: "other"})
	require.NoError(w.t, err)
	require.Equal(w.t, threads.SwapKindTransfer, v.Kind)
	require.Equal(w.t, w.other, v.TargetProvider)
	return v
}

// archiveGone 断言中转归档已释放：行 deleted、文件不在。文件在改绑提交之后才删（提交前删会在回滚时丢掉唯一的副本），
// 所以看到操作已完成时它可能还在，要等一下。
func (w *wsEnv) archiveGone(op db.SwapOp) {
	w.t.Helper()
	require.NotNil(w.t, op.ArchiveID)
	assert.Equal(w.t, wsarchive.StateDeleted, w.archive(*op.ArchiveID).State, "中转归档已释放")
	assert.Eventually(w.t, func() bool {
		_, err := os.Lstat(w.wa.Path(*op.ArchiveID))
		return errors.Is(err, os.ErrNotExist)
	}, 10*time.Second, 5*time.Millisecond, "中转归档的文件已删")
}

// 两 provider 上完成转移：两个线程（一个已归档）一起改绑到 other provider 上的新 orb；导出 / 导入各一次；Profile 与
// 出口经 HandOver 从旧 orb 移交；新 orb 沿用身份与全自动、不带快照、不认领预热池；中转归档释放；旧 orb 停机保留供回滚；
// OrbSwap.archiveId 在导出完成后给出；之后新 orb 上照常继续会话。
func TestSwapTransferHappyPath(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	require.NoError(t, w.s.Archive(w.ctx, b))
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE orbs SET automation = 1, github_identity = 'agent' WHERE id = ?`, x)
	require.NoError(t, err)

	v := w.transfer(x)
	assert.Nil(t, threads.SwapToAPI(v).ArchiveID, "导出完成前不给出 archiveId")
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	y := *done.ToOrbID
	assert.Equal(t, w.other, w.orb(y).ProviderID, "目标在另一个 provider")
	assert.Equal(t, "medium", w.orb(y).Type)
	assert.Equal(t, y, w.orbOf(a))
	assert.Equal(t, y, w.orbOf(b))
	assert.Equal(t, []string{x}, w.o.Exports())
	assert.Equal(t, []string{y}, w.o.Imports())
	assert.Equal(t, []string{x + ">" + y}, w.desk.Calls(), "改绑经 ProfileHandOver（同一事务）")
	w.archiveGone(done)
	view, err := w.s.SwapOf(w.ctx, y)
	require.NoError(t, err)
	if view != nil {
		assert.Equal(t, *done.ArchiveID, *threads.SwapToAPI(*view).ArchiveID)
	}
	rb, err := w.s.RollbackOf(w.ctx, y)
	require.NoError(t, err)
	require.NotNil(t, rb, "旧 orb 保留，可回滚")
	assert.Equal(t, x, rb.FromOrbID)
	assert.Equal(t, orbs.StateStopped, w.orb(x).State, "来源保存之后一直停机")
	w.sourceKept(x)

	cs := w.creates(v.ID)
	require.Len(t, cs, 1)
	assert.Equal(t, w.other, cs[0].ProviderID)
	assert.Equal(t, "agent", cs[0].GithubIdentity, "契约 10")
	assert.True(t, cs[0].Automation)
	assert.False(t, cs[0].Untrusted)
	assert.Empty(t, cs[0].SnapshotID, "跨 provider 不用来源快照")
	assert.Empty(t, cs[0].BrowserProfileID, "Profile 不在建 orb 时解析，改绑时移交")
	assert.Empty(t, w.o.ClaimPools())

	w.prompt(a, "on the other provider")
	w.deliveredOnce(a, "on the other provider")
}

// 桌面状态（共享契约 8、10、11）对跨 provider 热换同样成立：(a) 显式无 Profile → 新 orb 无 Profile、不走项目默认；
// (b) Q（只读）与出口覆盖原样移交；(d) 不可信 → 新 orb 不可信、身份同来源、无 Profile、不认领预热池。
func TestSwapTransferDesktopState(t *testing.T) {
	t.Run("a_explicit_none", func(t *testing.T) {
		w := newWSEnv(t)
		a := w.newThread("")
		x := w.orbOf(a)
		done := w.waitFinished(w.transfer(x).ID)
		require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
		d, ok := w.desktop(*done.ToOrbID)
		assert.True(t, !ok || d.ProfileID == nil, "新 orb 无 Profile")
		assert.Zero(t, w.prof.defaults(), "没有走项目默认分支")
	})
	t.Run("b_profile_readonly_and_override", func(t *testing.T) {
		w := newWSEnv(t)
		w.addProfile("bpf_Q")
		w.addProxy("bpx_X")
		a := w.newThread("")
		x := w.orbOf(a)
		w.bindDesktop(x, "bpf_Q", apigen.BrowserProfileModeReadonly, "bpx_X")
		done := w.waitFinished(w.transfer(x).ID)
		require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
		d, ok := w.desktop(*done.ToOrbID)
		require.True(t, ok)
		require.NotNil(t, d.ProfileID)
		assert.Equal(t, "bpf_Q", *d.ProfileID)
		assert.Equal(t, string(apigen.BrowserProfileModeReadonly), d.ProfileMode)
		require.NotNil(t, d.ProxyOverride)
		assert.Equal(t, "bpx_X", *d.ProxyOverride)
		assert.Zero(t, w.prof.defaults())
	})
	t.Run("d_untrusted", func(t *testing.T) {
		w := newWSEnv(t)
		a := w.newThread("")
		x := w.orbOf(a)
		w.markUntrusted(x)
		v := w.transfer(x)
		done := w.waitFinished(v.ID)
		require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
		y := w.orb(*done.ToOrbID)
		assert.True(t, y.Untrusted)
		assert.True(t, y.Automation)
		assert.Equal(t, "agent", y.GithubIdentity)
		d, ok := w.desktop(y.ID)
		assert.True(t, !ok || d.ProfileID == nil)
		cs := w.creates(v.ID)
		require.Len(t, cs, 1)
		assert.True(t, cs[0].Untrusted, "orbs.Create 收到 Untrusted：不选用项目快照")
		assert.Empty(t, w.o.ClaimPools(), "未认领预热池")
		assert.Zero(t, w.prof.defaults())
	})
}

// 每个阶段注入失败：线程留在旧 orb（仍可用）、目标 orb 被删、中转归档被删；超限 → quota_exceeded。
func TestSwapTransferFailures(t *testing.T) {
	cases := []struct {
		name, code string
		inject     func(w *wsEnv, a string)
	}{
		{"export", threads.SwapFailExport, func(w *wsEnv, _ string) { w.o.FailExport(errors.New("orbd crashed")) }},
		{"quota", threads.SwapFailQuota, func(w *wsEnv, _ string) { w.limit.Store(1) }},
		{"changed", threads.SwapFailIncomplete, func(w *wsEnv, _ string) {
			w.o.FailUnchanged(&orbs.IncompleteError{Report: apigen.WorkspaceArchiveReport{Version: 2, IssueCount: 1,
				Issues: []apigen.WorkspaceArchiveIssue{{Path: "/home/user/app.db", Reason: "changed"}}}})
		}},
		{"old format", threads.SwapFailIncomplete, func(w *wsEnv, _ string) { w.o.ExportVersion(1) }},
		{"old orbd", threads.SwapFailOrbdOutdated, func(w *wsEnv, _ string) { w.o.FailReady(orbs.ErrOrbdOutdated) }},
		{"create", threads.SwapFailCreate, func(w *wsEnv, _ string) { w.o.FailCreate(errors.New("no capacity")) }},
		{"import", threads.SwapFailImport, func(w *wsEnv, _ string) { w.o.FailImport(errors.New("disk full")) }},
		{"disk", threads.SwapFailDiskFull, func(w *wsEnv, _ string) { w.o.FailImport(wsarchive.ErrDiskFull) }},
		{"host disk", threads.SwapFailHostDiskFull, func(w *wsEnv, _ string) { w.o.FailImport(orbs.ErrHostDiskFull) }},
		{"host inodes", threads.SwapFailHostInodesFull, func(w *wsEnv, _ string) { w.o.FailImport(orbs.ErrHostInodesFull) }},
		{"probe", threads.SwapFailProbe, func(w *wsEnv, a string) { w.o.FailSwapProbe(a, "session_mismatch") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWSEnv(t)
			a := w.newThread("")
			x := w.orbOf(a)
			c.inject(w, a)
			v := w.transfer(x)
			op := w.waitFinished(v.ID)
			require.Equal(t, threads.SwapStageFailed, op.Stage)
			require.NotNil(t, op.ErrorCode)
			assert.Equal(t, c.code, *op.ErrorCode)
			assert.Equal(t, x, w.orbOf(a), "线程留在旧 orb")
			w.sourceKept(x)
			if op.ToOrbID != nil {
				assert.Contains(t, w.o.Deletes(), *op.ToOrbID, "目标 orb 被删")
			}
			if c.name == "changed" {
				assert.Contains(t, *op.Error, "/home/user/app.db", "说得出是哪个文件")
			}
			if !slices.Contains([]string{"import", "disk", "host disk", "host inodes", "probe"}, c.name) {
				assert.Empty(t, w.o.Imports())
			}
			w.archiveGone(op)
			if c.name == "quota" {
				assert.Equal(t, wsarchive.CodeQuotaExceeded, *w.archive(*op.ArchiveID).ErrorCode)
			}
			require.Eventually(t, func() bool { return w.orb(x).State == orbs.StateReady }, 10*time.Second, 10*time.Millisecond,
				"来源重新唤醒，服务照常起来")
			w.waitIdle(a) // 不进 error

			w.o.FailUnchanged(nil)
			w.o.ExportVersion(0)
			w.o.FailReady(nil)
			w.o.FailExport(nil)
			w.o.FailImport(nil)
			w.o.FailCreate(nil)
			w.o.FailSwapProbe(a, "")
			w.prompt(a, "still on the old orb")
			w.deliveredOnce(a, "still on the old orb")
			assert.Equal(t, x, w.orbOf(a))
		})
	}
}

// 来源已停机：quiesce 直接推进，export 先写归档行（维护标记）再唤醒来源（维护唤醒：来源就绪时不拉起任何 agent），
// 完成转移；之后在新 orb 上照常继续。
func TestSwapTransferStoppedSource(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	require.NoError(t, w.o.Pause(w.ctx, x, orbs.PauseStop))
	before := len(w.o.CallsTo(x))
	done := w.waitFinished(w.transfer(x).ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, *done.ToOrbID, w.orbOf(a))
	assert.Equal(t, *done.ToOrbID, w.orbOf(b))
	assert.Equal(t, []string{x}, w.o.Exports())
	assert.Contains(t, w.o.Wakes(), x, "导出前唤醒停机的来源")
	assert.NotContains(t, w.o.CallsTo(x)[before:], string(apigen.MethodAgentStart), "维护唤醒不在来源上拉起 agent")
	w.archiveGone(done)
	w.prompt(a, "after the stopped transfer")
	w.deliveredOnce(a, "after the stopped transfer")
}

// 来源先停机再唤醒保存，保存期间停在 connecting、不起 agent（服务同样由 ready 之前的 resume 启动）；目标导入完成之前不进
// ready，之后到改绑为止来源一直停机：两边都没有东西在保存、导入的同时改内容。
func TestSwapTransferQuiet(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	var atExport, atImport, srcAtImport string
	w.o.OnWorkspace(func(op, orbID string) {
		if op == "export" {
			atExport = w.orb(orbID).State
			return
		}
		atImport, srcAtImport = w.orb(orbID).State, w.orb(x).State
	})
	starts := len(w.o.Starts(a))
	done := w.waitFinished(w.transfer(x).ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, orbs.StateConnecting, atExport)
	assert.Equal(t, orbs.StateSettingUp, atImport)
	assert.Equal(t, orbs.StateStopped, srcAtImport)
	assert.Equal(t, orbs.StateStopped, w.orb(x).State)
	require.Eventually(t, func() bool { return len(w.o.Starts(a)) > starts }, 10*time.Second, 10*time.Millisecond)
	assert.Len(t, w.o.Starts(a), starts+1, "agent 只在新 orb 上起了一次")
}

// 转移中重启控制面（目标 orb 已建、还没就绪）：续作到 done，只导出一次、只建一台目标 orb，暂持的消息不丢不重。
func TestSwapTransferRestartResumes(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	w.o.Hold(true)
	v := w.transfer(x)
	op := w.waitOp(v.ID, "target created", func(op db.SwapOp) bool { return op.ToOrbID != nil })
	require.Equal(t, threads.SwapStageCreateOrb, op.Stage)
	require.NotNil(t, op.ArchiveID)
	view := threads.SwapToAPI(threads.OrbSwap{Kind: op.Kind, Stage: op.Stage, ArchiveID: *op.ArchiveID})
	require.NotNil(t, view.ArchiveID, "export 完成后给出 archiveId")
	w.prompt(a, "held across the restart")
	assert.True(t, w.held(a))

	w.restart()
	w.o.Hold(false)
	w.o.Release(*op.ToOrbID)
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, *op.ToOrbID, *done.ToOrbID)
	assert.Len(t, w.creates(v.ID), 1, "不建第二台")
	assert.Equal(t, []string{x}, w.o.Exports(), "不重新导出")
	assert.Equal(t, *done.ToOrbID, w.orbOf(a))
	w.deliveredOnce(a, "held across the restart")
	w.archiveGone(done)
}

// 控制面在更换途中升级：升级前导出的是旧格式，来源还在，不能拿这份不完整的换掉它。
func TestSwapTransferAcrossUpgrade(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	w.o.Hold(true)
	v := w.transfer(x)
	op := w.waitOp(v.ID, "target created", func(op db.SwapOp) bool { return op.ToOrbID != nil })
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE workspace_archives SET manifest = json_set(CAST(manifest AS TEXT), '$.version', 1) WHERE id = ?`, *op.ArchiveID)
	require.NoError(t, err)
	w.restart()
	w.o.Hold(false)
	w.o.Release(*op.ToOrbID)
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageFailed, done.Stage)
	assert.Equal(t, threads.SwapFailIncomplete, *done.ErrorCode)
	assert.Equal(t, x, w.orbOf(a))
	w.sourceKept(x)
	assert.Empty(t, w.o.Imports())
}

// 受理：未知 / 停用的 provider 与它没有的类型回 invalid；同类型在另一个 provider 上合法；来源有进行中的回收归档时
// orb_swapping。
func TestSwapTransferValidation(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	for _, r := range []threads.SwapRequest{
		{OrbID: x, Type: "medium", Provider: "nowhere"},
		{OrbID: x, Type: "huge", Provider: "other"},
	} {
		_, err := w.s.SwapOrb(w.ctx, r)
		assert.Equal(t, "invalid", errCodeOf(err), "%+v", r)
	}
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE providers SET disabled_at = 1 WHERE id = ?`, w.other)
	require.NoError(t, err)
	_, err = w.s.SwapOrb(w.ctx, threads.SwapRequest{OrbID: x, Type: "medium", Provider: "other"})
	assert.Equal(t, "invalid", errCodeOf(err))
	_, err = w.st.DB.ExecContext(w.ctx, `UPDATE providers SET disabled_at = NULL WHERE id = ?`, w.other)
	require.NoError(t, err)

	busy, err := w.wa.Begin(w.ctx, x, wsarchive.PurposeReclaim)
	require.NoError(t, err)
	_, err = w.s.SwapOrb(w.ctx, threads.SwapRequest{OrbID: x, Type: "medium", Provider: "other"})
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
	require.NoError(t, w.wa.Release(w.ctx, busy.ID))
	assert.False(t, slices.Contains(w.o.Exports(), x))
}
