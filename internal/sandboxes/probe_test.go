package sandboxes

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// TestProbeCreate 覆盖 M39 验收沙箱的创建：network = none、零凭据（建参只有 provider、类型与网络）、purpose =
// restore_check、不属于任何线程、硬寿命 2h；owner orb 里的 agent 看不到也碰不到它。
func TestProbeCreate(t *testing.T) {
	e := newEnv(t, nil)
	sb, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err)
	assert.Equal(t, stateReady, sb.State)
	assert.Equal(t, PurposeRestoreCheck, sb.Purpose)
	assert.Empty(t, sb.OwnerThreadID)
	assert.Equal(t, e.owner, sb.OwnerOrbID)
	assert.Equal(t, "none", sb.Network)
	assert.Equal(t, "none", sb.CreatedNetwork)
	assert.Equal(t, "kvm", sb.Backend, "默认后端")
	assert.Equal(t, e.clk.Now().Add(2*time.Hour).UnixMilli(), sb.HardDeadline)
	assert.Nil(t, sb.TtlDeadline)
	assert.Equal(t, []string{"create:fc/medium/none"}, e.orbs.took())
	require.Len(t, e.orbs.created, 1)
	assert.Equal(t, orbs.CreateParams{Provider: provFC, Type: "medium", SandboxNetwork: orbs.SandboxNetNone}, e.orbs.created[0],
		"零凭据：不带项目、快照、Profile、GitHub 身份、自动化标记")
	assert.Empty(t, e.changed, "没有归属线程，不通知客户端")

	// agent 看不到也碰不到
	res, code := e.call("list", map[string]any{})
	require.Empty(t, code)
	assert.Empty(t, res.(map[string]any)["sandboxes"])
	_, code = e.call("destroy", map[string]any{"sandbox": sb.ID})
	assert.Equal(t, CodeNotFound, code, "destroy")
	_, code = e.call("extend", map[string]any{"sandbox": sb.ID, "ttlMinutes": 60})
	assert.Equal(t, CodeNotFound, code, "extend")
	_, code = e.call("exec", map[string]any{"sandbox": sb.ID, "command": "true"})
	assert.Equal(t, CodeNotFound, code)

	// DestroyProbe 只认验收沙箱
	agent := e.create(map[string]any{"network": "egress"})
	assert.Equal(t, PurposeAgent, agent.Purpose)
	err = e.s.DestroyProbe(e.ctx, agent.ID)
	require.Error(t, err)
	assert.Equal(t, CodeNotFound, streamErr(err).Code)
	assert.Equal(t, stateReady, e.row(agent.ID).State)
	require.NoError(t, e.s.DestroyProbe(e.ctx, sb.ID))
	row := e.row(sb.ID)
	assert.Equal(t, stateDestroying, row.State)
	assert.Equal(t, ReasonProbeDone, *row.DestroyReason)
	assert.Contains(t, e.orbs.took(), "delete:"+sb.OrbID)
	require.NoError(t, e.s.DestroyProbe(e.ctx, sb.ID), "已在销毁：直接成功")

	// 控制面启动时销毁上次留下的，不碰 agent 的
	left, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err)
	require.NoError(t, e.s.DestroyProbes(e.ctx))
	assert.Equal(t, stateDestroying, e.row(left.ID).State)
	assert.Equal(t, stateReady, e.row(agent.ID).State)

	// 硬寿命不超过 sandbox.max_lifetime
	e2 := newEnv(t, func(c *Config) { c.Sandbox.MaxLifetime = config.Duration(time.Hour) })
	sb2, err := e2.s.CreateProbe(e2.ctx, ProbeParams{OwnerOrbID: e2.owner, Backend: "docker"})
	require.NoError(t, err)
	assert.Equal(t, "docker", sb2.Backend)
	assert.Equal(t, e2.clk.Now().Add(time.Hour).UnixMilli(), sb2.HardDeadline)

	// 参数与开关
	_, err = e2.s.CreateProbe(e2.ctx, ProbeParams{OwnerOrbID: e2.owner, Backend: "lxc"})
	assert.Equal(t, CodeInvalid, streamErr(err).Code)
	_, err = e2.s.CreateProbe(e2.ctx, ProbeParams{OwnerOrbID: "orb-missing"})
	assert.Equal(t, CodeInvalid, streamErr(err).Code)
	e3 := newEnv(t, func(c *Config) { c.Sandbox.Enabled = false })
	_, err = e3.s.CreateProbe(e3.ctx, ProbeParams{OwnerOrbID: e3.owner})
	assert.Equal(t, CodeDisabled, streamErr(err).Code)
}

// TestProbeQuota：验收沙箱计入 max_total，不计 max_per_orb。
func TestProbeQuota(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Sandbox.MaxTotal = 3 })
	e.create(map[string]any{"network": "none"})
	e.create(map[string]any{"network": "none"})
	_, code := e.call("create", map[string]any{"network": "none"})
	require.Equal(t, CodeQuotaPerOrb, code)

	_, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err, "owner orb 的每台配额已满也能建验收沙箱")
	_, err = e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	assert.Equal(t, CodeQuotaTotal, streamErr(err).Code, "总量已满")
	other := e.orb(provDocker, "")
	otherThread := e.workThread(other)
	_, code, _ = e.callAs(other, otherThread, "create", map[string]any{"network": "none"})
	assert.Equal(t, CodeQuotaTotal, code, "验收沙箱占总量")
}

// TestProbeReap：验收沙箱不因线程归档 / 删除、也不因空闲被回收；到硬寿命被回收；owner orb 离场时被回收。
func TestProbeReap(t *testing.T) {
	e := newEnv(t, nil)
	sb, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err)
	agent := e.create(map[string]any{"network": "none"})

	// owner orb 上的线程归档：agent 沙箱销毁，验收沙箱不动
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET archived_at = 5 WHERE id = ?`, e.thread)
	require.NoError(t, err)
	e.s.ThreadRetired(e.thread, false)
	require.Eventually(t, func() bool { return e.row(agent.ID).State == stateDestroying }, 5*time.Second, 10*time.Millisecond)
	e.s.Reconcile(e.ctx)
	assert.Equal(t, stateReady, e.row(sb.ID).State, "不因线程归档被回收")

	// 线程删除、空闲远超 sandbox.idle（30 分钟）：仍不动
	_, err = e.st.DB.ExecContext(e.ctx, `DELETE FROM threads WHERE id = ?`, e.thread)
	require.NoError(t, err)
	e.s.ThreadRetired(e.thread, true)
	e.clk.Add(90 * time.Minute)
	e.s.Reconcile(e.ctx)
	assert.Equal(t, stateReady, e.row(sb.ID).State, "不因线程删除或空闲被回收")

	// 到硬寿命（2h）
	e.clk.Add(30 * time.Minute)
	e.s.Reconcile(e.ctx)
	row := e.row(sb.ID)
	assert.Equal(t, stateDestroying, row.State)
	assert.Equal(t, ReasonMaxLifetime, *row.DestroyReason)

	// owner orb 离场：事件与对账两条路径
	e.setState(e.owner, orbs.StateReady)
	byEvent, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err)
	ownerRow, err := e.st.Q.GetOrb(e.ctx, e.owner)
	require.NoError(t, err)
	e.s.onEvent(e.ctx, orbs.Event{OrbID: e.owner, Kind: orbs.EventState, To: orbs.StateStopped, Orb: ownerRow})
	assert.Equal(t, ReasonOwnerOrbGone, *e.row(byEvent.ID).DestroyReason)

	byReconcile, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	require.NoError(t, err)
	e.setState(e.owner, orbs.StateDeleted)
	e.s.Reconcile(e.ctx)
	assert.Equal(t, ReasonOwnerOrbGone, *e.row(byReconcile.ID).DestroyReason)
}

// TestProbeNotReady：就绪失败时已建出的验收沙箱随即销毁。
func TestProbeNotReady(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.CreateTimeout = 300 * time.Millisecond })
	e.orbs.onCreate = nil
	_, err := e.s.CreateProbe(e.ctx, ProbeParams{OwnerOrbID: e.owner})
	assert.Equal(t, CodeCreateTimeout, streamErr(err).Code)
	rows, err := e.st.Q.ListLiveSandboxes(e.ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, stateDestroying, rows[0].State)
	assert.Equal(t, PurposeRestoreCheck, rows[0].Purpose)
}

// TestProbeAvailable：M39 回收的预检。任一后端有在线、声明了沙箱能力的 provider 才可用；沙箱关闭时不可用。
func TestProbeAvailable(t *testing.T) {
	e := newEnv(t, nil)
	ok, err := e.s.ProbeAvailable(e.ctx)
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE providers SET lease_until = 1 WHERE name = ?`, provFC)
	require.NoError(t, err)
	ok, err = e.s.ProbeAvailable(e.ctx)
	require.NoError(t, err)
	assert.True(t, ok, "另一个后端仍可用")

	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE providers SET lease_until = 1`)
	require.NoError(t, err)
	ok, err = e.s.ProbeAvailable(e.ctx)
	require.NoError(t, err)
	assert.False(t, ok, "没有在线的 provider")

	e2 := newEnv(t, func(c *Config) { c.Sandbox.Enabled = false })
	ok, err = e2.s.ProbeAvailable(e2.ctx)
	require.NoError(t, err)
	assert.False(t, ok, "沙箱关闭")
}
