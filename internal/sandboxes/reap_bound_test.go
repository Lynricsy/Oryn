package sandboxes

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// D4：一台沙箱的 /sandbox/jobs 挂住不应答，对账只等探测期限，其余沙箱的空闲回收与硬期限照常推进。
func TestReconcileStuckProbeDoesNotBlockOthers(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.ProbeTimeout = 300 * time.Millisecond
		c.Sandbox.MaxPerOrb = 4
	})
	stuck := e.create(map[string]any{"network": "none"})
	idle := e.create(map[string]any{"network": "none"})
	life := e.create(map[string]any{"network": "none", "idleMinutes": 240})
	e.orbs.handle(stuck.OrbID, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // link 在线、流不应答：只有调用方取消才结束
	}))
	e.orbs.handle(idle.OrbID, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(apigen.OrbSandboxJobList{Jobs: []apigen.OrbSandboxJob{}})
	}))
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE sandboxes SET hard_deadline = ? WHERE id = ?`, e.clk.Now().Add(31*time.Minute).UnixMilli(), life.ID)
	require.NoError(t, err)

	e.clk.Add(31 * time.Minute)
	start := time.Now()
	e.s.Reconcile(e.ctx)
	assert.Less(t, time.Since(start), 3*time.Second, "对账只等探测期限")
	assert.Equal(t, ReasonMaxLifetime, *e.row(life.ID).DestroyReason, "硬期限不等探测")
	assert.Equal(t, ReasonIdle, *e.row(idle.ID).DestroyReason, "应答的空闲沙箱被回收")
	assert.Equal(t, stateReady, e.row(stuck.ID).State, "不应答的那台本轮跳过")
}

// D5：provider 删除持续失败（沙箱 orb 落到 failed）时，对账按持久化退避重试，不每轮都重新提交；退避记在行上。
func TestDestroyRetryBackoff(t *testing.T) {
	e := newEnv(t, nil)
	sb := e.create(map[string]any{"network": "none"})
	require.NoError(t, e.s.Destroy(e.ctx, sb.ID))
	e.orbs.took()
	fail := func() { e.setState(sb.OrbID, orbs.StateFailed) } // 删除任务用尽重试

	fail()
	e.s.Reconcile(e.ctx)
	assert.Equal(t, []string{"delete:" + sb.OrbID}, e.orbs.took(), "第一次重试")
	row := e.row(sb.ID)
	assert.EqualValues(t, 1, row.DestroyAttempts)
	require.NotNil(t, row.DestroyRetryAt)
	assert.Equal(t, e.clk.Now().Add(time.Minute).UnixMilli(), *row.DestroyRetryAt)

	fail()
	e.clk.Add(30 * time.Second)
	e.s.Reconcile(e.ctx)
	assert.Empty(t, e.orbs.took(), "退避期内不重试")

	e.clk.Add(31 * time.Second)
	e.s.Reconcile(e.ctx)
	assert.Equal(t, []string{"delete:" + sb.OrbID}, e.orbs.took(), "退避到期再试")
	row = e.row(sb.ID)
	assert.EqualValues(t, 2, row.DestroyAttempts)
	assert.Equal(t, e.clk.Now().Add(2*time.Minute).UnixMilli(), *row.DestroyRetryAt, "退避翻倍")
	assert.Equal(t, stateDestroying, row.State, "provider 确认之前一直占配额")

	assert.Equal(t, time.Hour, destroyRetryDelay(20), "封顶 1 小时")
}
