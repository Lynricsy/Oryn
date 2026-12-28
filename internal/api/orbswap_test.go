package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// M37 S7：orb 热换的三个接口（swapOrb / cancelOrbSwap / rollbackOrbSwap）与 Orb.swap / Orb.rollback 的接线。
// 状态机本身在 internal/threads 的 TestSwap* 里测；这里用 threadstest harness 跑通一次真实热换，其余状态直接写 swap_ops。

// apiSwapTypes 是测试 provider 的类型表（harness 建的 orb 都是 medium）。
const apiSwapTypes = `[{"name":"medium","cpus":4,"memoryMB":8192},{"name":"large","cpus":8,"memoryMB":16384}]`

type swapAPIEnv struct {
	*threadsEnv
	ctx context.Context
	o   *threadstest.Orbs
	in  *api.Internal
}

// newSwapAPIEnv 起 threads（真实 harness orb 与 fakeomp）+ orbs（只读库：GET orbs）的 REST 栈。不调 StartSwaps：
// 直接写进库的搬迁行不会被恢复循环推进。
func newSwapAPIEnv(t *testing.T) *swapAPIEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	o, err := threadstest.NewOrbs(st, fakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=1")
	require.NoError(t, err)
	_, err = st.DB.ExecContext(ctx, `UPDATE providers SET orb_types = ?`, apiSwapTypes)
	require.NoError(t, err)
	svc := threads.New(threads.Config{DataDir: filepath.Join(dir, "data"),
		Swap: threads.SwapConfig{RetainOld: time.Hour, ProbeTimeout: time.Minute}}, st, o)
	orbSvc := orbs.New(orbs.Config{
		Idle:      config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(time.Hour)},
		PublicURL: "http://x", TokenKey: make([]byte, 32),
	}, st, jobs.New(st), nil, nil)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Threads = &api.ThreadsDeps{Service: svc}
	s.Orbs = &api.OrbsDeps{Service: orbSvc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		o.Close()
		svc.Close()
		orbSvc.Close()
		_ = st.Close()
	})
	return &swapAPIEnv{threadsEnv: &threadsEnv{t: t, st: st, svc: svc, srv: srv, dir: dir}, ctx: ctx, o: o, in: api.NewInternal(s)}
}

// thread 在 orbID（空 = 新建）上建一个线程，等首个回合结束，返回线程与它的 orb。
func (e *swapAPIEnv) thread(orbID string) (string, string) {
	e.t.Helper()
	th, err := e.svc.Create(e.ctx, threads.CreateParams{Prompt: "hello", OrbID: orbID})
	require.NoError(e.t, err)
	var row db.Thread
	require.Eventually(e.t, func() bool {
		row, err = e.st.Q.GetThread(e.ctx, th.ID)
		return err == nil && row.State == threads.StateIdle && row.OrbID != nil
	}, 10*time.Second, 10*time.Millisecond, "thread %s not idle", th.ID)
	return th.ID, *row.OrbID
}

// getOrb 读 GET /api/v1/orbs/{id}，同时返回原始 JSON。
func (e *swapAPIEnv) getOrb(id string) (apigen.Orb, map[string]any) {
	e.t.Helper()
	code, body := e.do("GET", "/api/v1/orbs/"+id, nil)
	require.Equal(e.t, 200, code, string(body))
	var o apigen.Orb
	require.NoError(e.t, json.Unmarshal(body, &o))
	var raw map[string]any
	require.NoError(e.t, json.Unmarshal(body, &raw))
	return o, raw
}

// listed 返回 GET /api/v1/orbs 里 id 那一台。
func (e *swapAPIEnv) listed(id string) apigen.Orb {
	e.t.Helper()
	code, body := e.do("GET", "/api/v1/orbs", nil)
	require.Equal(e.t, 200, code, string(body))
	var list apigen.OrbList
	require.NoError(e.t, json.Unmarshal(body, &list))
	for _, o := range list.Orbs {
		if o.ID == id {
			return o
		}
	}
	e.t.Fatalf("orb %s not listed", id)
	return apigen.Orb{}
}

// insertOp 直接写一条搬迁行（from 为来源；finished 为 nil 表示未结束）。
func (e *swapAPIEnv) insertOp(from, stage string, created int64, finished *int64, errCode string) string {
	e.t.Helper()
	id := ids.New("swp")
	snap := ids.Snapshot()
	require.NoError(e.t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: id, Kind: threads.SwapKindSnapshot, Stage: threads.SwapStageQuiesce,
		FromOrbID: &from, SnapshotID: &snap, TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: created}))
	if finished != nil {
		var code, msg *string
		if errCode != "" {
			code, msg = &errCode, new("boom")
		}
		n, err := e.st.Q.FinishSwapOp(e.ctx, db.FinishSwapOpParams{ID: id, FromStage: threads.SwapStageQuiesce, Stage: stage, ErrorCode: code, Error: msg, Now: *finished})
		require.NoError(e.t, err)
		require.EqualValues(e.t, 1, n)
	}
	return id
}

// 三个接口的成功路径：受理 202（requestedBy 不对外、toOrbId 省略）、搬迁中 Orb.swap、完成后目标带 Orb.rollback、
// 回滚受理 202；取消 200。
func TestSwapAPI(t *testing.T) {
	e := newSwapAPIEnv(t)
	a, x := e.thread("")

	// 占着一次写入：搬迁停在等待静止，应答里一定是第一个阶段
	_, writeDone, err := e.o.BeginThreadWrite(e.ctx, x, a)
	require.NoError(t, err)
	code, body := e.do("POST", "/api/v1/orbs/"+x+"/swap", map[string]any{"type": "large"})
	require.Equal(t, 202, code, string(body))
	var sw apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &sw))
	assert.Equal(t, apigen.OrbSwapKindSnapshot, sw.Kind)
	assert.Equal(t, apigen.OrbSwapStageQuiesce, sw.Stage)
	assert.Equal(t, x, sw.FromOrbID)
	assert.Equal(t, "large", sw.TargetType)
	assert.Equal(t, []string{a}, sw.ThreadIds)
	assert.True(t, sw.Cancellable)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(body, &raw))
	assert.NotContains(t, raw, "requestedBy", "发起方不对外")
	assert.NotContains(t, raw, "toOrbId", "目标还没建出来")
	assert.NotContains(t, raw, "errorCode")
	assert.NotContains(t, raw, "error")
	op, err := e.st.Q.GetSwapOp(e.ctx, sw.ID)
	require.NoError(t, err)
	assert.Equal(t, "owner", op.RequestedBy)
	writeDone()

	// 完成：来源不再带 swap，目标带 rollback 与改绑后的线程
	require.Eventually(t, func() bool {
		op, err = e.st.Q.GetSwapOp(e.ctx, sw.ID)
		return err == nil && op.FinishedAt != nil
	}, 15*time.Second, 10*time.Millisecond)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	src, _ := e.getOrb(x)
	assert.Nil(t, src.Swap, "完成的搬迁不再挂在来源上")
	assert.Nil(t, src.Rollback)
	assert.Empty(t, src.ThreadIds)
	dst, _ := e.getOrb(y)
	assert.Nil(t, dst.Swap)
	require.NotNil(t, dst.Rollback)
	assert.Equal(t, x, dst.Rollback.FromOrbID)
	assert.Equal(t, *op.RetainUntil, dst.Rollback.Until)
	assert.Equal(t, []string{a}, dst.ThreadIds)
	// harness 的 snapshot_of 记来源 orb；真实服务记快照 id（orbs.insertOrb），按真实形态改写后看 snapshotKind
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET snapshot_of = ? WHERE id = ?`, *op.SnapshotID, y)
	require.NoError(t, err)
	dst, _ = e.getOrb(y)
	require.NotNil(t, dst.SnapshotKind)
	assert.Equal(t, apigen.OrbSnapshotKindSwap, *dst.SnapshotKind, "热换的快照")
	assert.Equal(t, dst.Rollback, e.listed(y).Rollback, "列表同样带 rollback")

	// 回滚受理
	code, body = e.do("POST", "/api/v1/orbs/"+y+"/swap/rollback", nil)
	require.Equal(t, 202, code, string(body))
	var rb apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &rb))
	assert.Equal(t, apigen.OrbSwapKindRollback, rb.Kind)
	assert.Equal(t, y, rb.FromOrbID)
	require.NotNil(t, rb.ToOrbID)
	assert.Equal(t, x, *rb.ToOrbID)

	// 取消：另一台 orb 上停在等待静止的搬迁（直接写的行，不被推进）
	_, z := e.thread("")
	id := e.insertOp(z, "", time.Now().UnixMilli(), nil, "")
	code, body = e.do("DELETE", "/api/v1/orbs/"+z+"/swap", nil)
	require.Equal(t, 200, code, string(body))
	var cs apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &cs))
	assert.Equal(t, id, cs.ID)
	assert.Equal(t, apigen.OrbSwapStageCancelled, cs.Stage)
	assert.False(t, cs.Cancellable)
	require.NotNil(t, cs.FinishedAt)
}

// 各错误码的 HTTP 状态。
func TestSwapAPIErrors(t *testing.T) {
	e := newSwapAPIEnv(t)
	a, x := e.thread("")
	empty, err := e.o.Create(e.ctx, threads.OrbCreate{})
	require.NoError(t, err)

	cases := []struct {
		name, method, path string
		body               any
		status             int
		code               string
	}{
		{"unknown type", "POST", "/api/v1/orbs/" + x + "/swap", map[string]any{"type": "huge"}, 400, "invalid"},
		{"same type", "POST", "/api/v1/orbs/" + x + "/swap", map[string]any{"type": "medium"}, 400, threads.CodeSwapSameType},
		{"cross provider", "POST", "/api/v1/orbs/" + x + "/swap", map[string]any{"type": "large", "provider": "prov_other"}, 400, threads.CodeSwapCrossProvider},
		{"no threads", "POST", "/api/v1/orbs/" + empty.ID + "/swap", map[string]any{"type": "large"}, 400, threads.CodeSwapUnsupported},
		{"missing orb", "POST", "/api/v1/orbs/orb-missing/swap", map[string]any{"type": "large"}, 404, "not_found"},
		{"nothing to cancel", "DELETE", "/api/v1/orbs/" + x + "/swap", nil, 409, threads.CodeSwapNotCancellable},
		{"nothing to roll back", "POST", "/api/v1/orbs/" + x + "/swap/rollback", nil, 409, threads.CodeSwapNoRollback},
	}
	for _, c := range cases {
		code, body := e.do(c.method, c.path, c.body)
		assert.Equal(t, c.status, code, "%s: %s", c.name, body)
		assert.Equal(t, c.code, errCode(body), c.name)
	}

	// 线程的 fork 还没完成
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET fork_op = ? WHERE id = ?`, []byte(`{"stage":"fork","src":"T-x"}`), a)
	require.NoError(t, err)
	code, body := e.do("POST", "/api/v1/orbs/"+x+"/swap", map[string]any{"type": "large"})
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, threads.CodeSwapForkPending, errCode(body))
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET fork_op = NULL WHERE id = ?`, a)
	require.NoError(t, err)

	// 搬迁中再受理；取消已过等待静止的搬迁
	id := e.insertOp(x, "", time.Now().UnixMilli(), nil, "")
	code, body = e.do("POST", "/api/v1/orbs/"+x+"/swap", map[string]any{"type": "large"})
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, threads.CodeOrbSwapping, errCode(body))
	_, err = e.st.Q.SetSwapOpStage(e.ctx, db.SetSwapOpStageParams{ID: id, FromStage: threads.SwapStageQuiesce, Stage: threads.SwapStageSnapshot, Now: time.Now().UnixMilli()})
	require.NoError(t, err)
	code, body = e.do("DELETE", "/api/v1/orbs/"+x+"/swap", nil)
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, threads.CodeSwapNotCancellable, errCode(body))
}

// Orb.swap：搬迁中带（含列表）；失败的搬迁在 1 小时内留在来源上，超过 1 小时或之后有更新的搬迁就不带。
func TestSwapOrbView(t *testing.T) {
	e := newSwapAPIEnv(t)
	_, x := e.thread("")
	now := time.Now().UnixMilli()

	o, raw := e.getOrb(x)
	assert.Nil(t, o.Swap)
	assert.NotContains(t, raw, "swap")
	assert.NotContains(t, raw, "rollback")

	// 搬迁中
	id := e.insertOp(x, "", now, nil, "")
	o, raw = e.getOrb(x)
	require.NotNil(t, o.Swap)
	assert.Equal(t, id, o.Swap.ID)
	assert.Equal(t, apigen.OrbSwapStageQuiesce, o.Swap.Stage)
	assert.True(t, o.Swap.Cancellable)
	assert.NotContains(t, raw["swap"], "requestedBy")
	require.NotNil(t, e.listed(x).Swap, "列表同样带 swap")
	assert.Equal(t, id, e.listed(x).Swap.ID)

	// 失败，1 小时内：带 failed 的 swap
	fin := now - 10*time.Minute.Milliseconds()
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE swap_ops SET stage = 'failed', error_code = 'probe_failed', error = 'T-x: cursor_beyond_eof', finished_at = ? WHERE id = ?`, fin, id)
	require.NoError(t, err)
	o, _ = e.getOrb(x)
	require.NotNil(t, o.Swap)
	assert.Equal(t, apigen.OrbSwapStageFailed, o.Swap.Stage)
	require.NotNil(t, o.Swap.ErrorCode)
	assert.Equal(t, "probe_failed", *o.Swap.ErrorCode)
	assert.False(t, o.Swap.Cancellable)
	require.NotNil(t, e.listed(x).Swap)

	// 超过 1 小时：不带
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE swap_ops SET created_at = ?, finished_at = ? WHERE id = ?`, now-3*time.Hour.Milliseconds(), now-2*time.Hour.Milliseconds(), id)
	require.NoError(t, err)
	o, _ = e.getOrb(x)
	assert.Nil(t, o.Swap, "失败超过 1 小时")

	// 1 小时内失败，但之后有一次更新的（已取消的）搬迁：不带
	_, y := e.thread("")
	failed := e.insertOp(y, threads.SwapStageFailed, now-20*time.Minute.Milliseconds(), &fin, "snapshot_failed")
	o, _ = e.getOrb(y)
	require.NotNil(t, o.Swap)
	assert.Equal(t, failed, o.Swap.ID)
	cancelledAt := now - time.Minute.Milliseconds()
	e.insertOp(y, threads.SwapStageCancelled, now-5*time.Minute.Milliseconds(), &cancelledAt, "")
	o, _ = e.getOrb(y)
	assert.Nil(t, o.Swap, "之后有更新的搬迁")
	assert.Nil(t, e.listed(y).Swap)
}

// 全局助手经进程内入口发起的热换与回滚记 requestedBy = assistant。
func TestSwapAPIAssistant(t *testing.T) {
	e := newSwapAPIEnv(t)
	_, x := e.thread("")
	status, _, body, _ := e.in.Do(e.ctx, "T-assistant", "POST", "/api/v1/orbs/"+x+"/swap", "application/json", []byte(`{"type":"large"}`), 1<<20)
	require.Equal(t, 202, status, string(body))
	var sw apigen.OrbSwap
	require.NoError(t, json.Unmarshal(body, &sw))
	op, err := e.st.Q.GetSwapOp(e.ctx, sw.ID)
	require.NoError(t, err)
	assert.Equal(t, "assistant", op.RequestedBy)

	require.Eventually(t, func() bool {
		op, err = e.st.Q.GetSwapOp(e.ctx, sw.ID)
		return err == nil && op.FinishedAt != nil
	}, 15*time.Second, 10*time.Millisecond)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	status, _, body, _ = e.in.Do(e.ctx, "T-assistant", "POST", "/api/v1/orbs/"+*op.ToOrbID+"/swap/rollback", "", nil, 1<<20)
	require.Equal(t, 202, status, string(body))
	require.NoError(t, json.Unmarshal(body, &sw))
	op, err = e.st.Q.GetSwapOp(e.ctx, sw.ID)
	require.NoError(t, err)
	assert.Equal(t, threads.SwapKindRollback, op.Kind)
	assert.Equal(t, "assistant", op.RequestedBy)
}
