package threads_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// M37 S6：热换状态机（swap.go）在 threadstest harness 上的端到端测试——真实 link、真实 fakeomp 进程与 tailer。

func swapFakeomp(t *testing.T) string {
	t.Helper()
	bin, err := threadstest.FakeOmp()
	require.NoError(t, err)
	return bin
}

func TestMain(m *testing.M) { os.Exit(threadstest.Main(m)) }

// swapTypes 是测试 provider 的类型表（harness 建的 orb 都是 medium）。
const swapTypes = `[{"name":"medium","cpus":4,"memoryMB":8192},{"name":"large","cpus":8,"memoryMB":16384}]`

// recHandOver 是没有桌面服务时的 ProfileHandOver：记录调用后在一个事务里执行 inTx。block 非 nil 时提交后先关闭
// committed，再阻塞到 block 关闭才返回（模拟 Profile 在新 orb 上装载得慢）。
type recHandOver struct {
	st    *store.Store
	mu    sync.Mutex
	calls []string

	block     chan struct{}
	committed chan struct{}
}

func (r *recHandOver) HandOver(ctx context.Context, from, to string, inTx func(q *db.Queries) error) error {
	r.mu.Lock()
	r.calls = append(r.calls, from+">"+to)
	block, committed := r.block, r.committed
	r.mu.Unlock()
	if err := r.st.Tx(ctx, inTx); err != nil || block == nil {
		return err
	}
	close(committed)
	<-block
	return nil
}

func (r *recHandOver) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

type swapEnv struct {
	waitsResize func(orbID string) // 热换在等配置调整做完
	t           *testing.T
	ctx         context.Context
	st          *store.Store
	o           *threadstest.Orbs
	s           *threads.Service
	cfg         threads.Config
	ho          *recHandOver
	// M39：wsa 非 nil 时装配给线程服务（恢复与跨 provider 热换）；profiles、reclaimer 非 nil 时同样装配；hand 非 nil 时代替 ho。
	wsa       threads.WorkspaceArchives
	profiles  threads.Profiles
	reclaimer threads.Reclaimer
	hand      threads.ProfileHandOver
}

func newSwapEnv(t *testing.T, mod func(*threads.Config)) *swapEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st := storetest.Open(t, ctx, filepath.Join(dir, "data"))
	t.Cleanup(func() { _ = st.Close() })
	o, err := threadstest.NewOrbs(st, swapFakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=1")
	require.NoError(t, err)
	t.Cleanup(o.Close)
	_, err = st.DB.ExecContext(ctx, `UPDATE providers SET orb_types = ?`, swapTypes)
	require.NoError(t, err)
	cfg := threads.Config{DataDir: filepath.Join(dir, "data"), Swap: threads.SwapConfig{RetainOld: time.Hour, ProbeTimeout: time.Minute}}
	if mod != nil {
		mod(&cfg)
	}
	e := &swapEnv{t: t, ctx: ctx, st: st, o: o, cfg: cfg, ho: &recHandOver{st: st}}
	e.start()
	return e
}

func (e *swapEnv) start() {
	e.s = threads.New(e.cfg, e.st, e.o)
	if e.hand != nil {
		e.s.SetHandOver(e.hand)
	} else {
		e.s.SetHandOver(e.ho)
	}
	if e.profiles != nil {
		e.s.SetProfiles(e.profiles)
	}
	if e.wsa != nil {
		e.s.SetWorkspaceArchives(e.wsa)
	}
	if e.reclaimer != nil {
		e.s.SetReclaimer(e.reclaimer)
	}
	if e.waitsResize != nil {
		e.s.OnSwapWaitsResizeForTest(e.waitsResize)
	}
	require.NoError(e.t, e.s.StartSwaps())
	e.t.Cleanup(e.s.Close)
}

// restart 模拟控制面重启：旧服务关闭，新服务读同一库并续作。
func (e *swapEnv) restart() {
	e.s.Close()
	e.o.Rebind()
	e.start()
}

// thread 建一个线程（orbID 为空时新建 orb），等首个回合结束、转录入库。
func (e *swapEnv) thread(orbID string) string {
	e.t.Helper()
	th, err := e.s.Create(e.ctx, threads.CreateParams{Prompt: "hello", OrbID: orbID})
	require.NoError(e.t, err)
	e.waitText(th.ID, "hello")
	e.waitIdle(th.ID)
	return th.ID
}

func (e *swapEnv) waitIdle(id string) {
	e.t.Helper()
	require.EventuallyWithT(e.t, func(c *assert.CollectT) { // 失败时说得出停在哪个状态
		r, err := e.st.Q.GetThread(e.ctx, id)
		require.NoError(c, err)
		assert.Equal(c, threads.StateIdle, r.State)
	}, 10*time.Second, 10*time.Millisecond, "thread %s not idle", id)
}

// waitText 等线程的转录里出现含 text 的条目（入库即说明 agent 在那台 orb 上处理了它）。
func (e *swapEnv) waitText(id, text string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		var n int
		err := e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM entries WHERE thread_id = ? AND type = 'message' AND CAST(payload AS TEXT) LIKE ?`,
			id, "%"+text+"%").Scan(&n)
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond, "thread %s has no entry with %q", id, text)
}

func (e *swapEnv) orbOf(id string) string {
	e.t.Helper()
	r, err := e.st.Q.GetThread(e.ctx, id)
	require.NoError(e.t, err)
	require.NotNil(e.t, r.OrbID)
	return *r.OrbID
}

func (e *swapEnv) orb(id string) db.Orb {
	e.t.Helper()
	o, err := e.st.Q.GetOrb(e.ctx, id)
	require.NoError(e.t, err)
	return o
}

func (e *swapEnv) op(id string) db.SwapOp {
	e.t.Helper()
	op, err := e.st.Q.GetSwapOp(e.ctx, id)
	require.NoError(e.t, err)
	return op
}

func (e *swapEnv) waitOp(id string, what string, cond func(db.SwapOp) bool) db.SwapOp {
	e.t.Helper()
	var op db.SwapOp
	require.Eventually(e.t, func() bool {
		var err error
		op, err = e.st.Q.GetSwapOp(e.ctx, id)
		return err == nil && cond(op)
	}, 15*time.Second, 10*time.Millisecond, "swap %s: %s (stage %s)", id, what, op.Stage)
	return op
}

func (e *swapEnv) waitFinished(id string) db.SwapOp {
	e.t.Helper()
	return e.waitOp(id, "finished", func(op db.SwapOp) bool { return op.FinishedAt != nil })
}

func (e *swapEnv) prompt(id, text string) {
	e.t.Helper()
	f, _ := json.Marshal(map[string]string{"type": "prompt", "message": text})
	require.NoError(e.t, e.s.Command(e.ctx, id, f, nil))
}

// targets 返回以 orbID 为快照来源新建的 orb（harness 的 snapshot_of 记来源 orb）。
func (e *swapEnv) targets(orbID string) []string {
	e.t.Helper()
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT id FROM orbs WHERE snapshot_of = ? ORDER BY created_at`, orbID)
	require.NoError(e.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		require.NoError(e.t, rows.Scan(&id))
		out = append(out, id)
	}
	return out
}

func (e *swapEnv) swap(orbID, typ string) threads.OrbSwap {
	e.t.Helper()
	v, err := e.s.SwapOrb(e.ctx, threads.SwapRequest{OrbID: orbID, Type: typ})
	require.NoError(e.t, err)
	return v
}

// sourceKept 断言来源 orb 从未被删除（没有进入 deleting）。
func (e *swapEnv) sourceKept(orbID string) {
	e.t.Helper()
	assert.NotContains(e.t, e.o.Deletes(), orbID, "来源 orb 不得删除")
	st := e.orb(orbID).State
	assert.NotEqual(e.t, orbs.StateDeleting, st)
	assert.NotEqual(e.t, "deleted", st)
}

func errCodeOf(err error) string {
	var te *threads.Error
	if errors.As(err, &te) {
		return te.Code
	}
	return ""
}

// 正常路径：两个线程（一个已归档）一起改绑到新类型的 orb，CAS 改绑 2 行；新 orb 沿用 GitHub 身份、全自动与不可信标记
// （跨计划契约 10）；未过期的公开分享复制过去；旧 orb 冻结保留，到期后被 DeleteUnused；改绑后在新 orb 上继续会话。
// keptCopies 给 orb 记三份没推送代码的留存：仓库还在的、已经不见了的、不见了但放回过的。
func keptCopies(t *testing.T, st *store.Store, orb string) {
	t.Helper()
	_, err := st.DB.ExecContext(t.Context(), `INSERT INTO kept_repos (id, orb_id, path, tag, meta, saved_at, gone_at, restored_to) VALUES
		(?1 || '-live', ?1, 'live', '1', x'00', 1, NULL, NULL), (?1 || '-gone', ?1, 'gone', '1', x'00', 1, 2, NULL), (?1 || '-back', ?1, 'back', '1', x'00', 1, 2, ?1)`, orb)
	require.NoError(t, err)
}

func keptOn(t *testing.T, st *store.Store, orb string) []string {
	t.Helper()
	rows, err := st.Q.ListKeptRepos(t.Context(), orb)
	require.NoError(t, err)
	out := []string{}
	for _, r := range rows {
		out = append(out, r.Path)
	}
	return out
}

func TestSwapHappyPath(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	b := e.thread(x)
	_, err := e.s.Patch(e.ctx, b, threadsPatchArchived())
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET automation = 1, github_identity = 'agent', untrusted = 1 WHERE id = ?`, x)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	require.NoError(t, e.st.Q.UpsertPortalShare(e.ctx, db.UpsertPortalShareParams{OrbID: x, Port: 3000, CreatedAt: now, ExpiresAt: now + time.Hour.Milliseconds()}))
	require.NoError(t, e.st.Q.UpsertPortalShare(e.ctx, db.UpsertPortalShareParams{OrbID: x, Port: 3001, CreatedAt: now - 10, ExpiresAt: now - 1}))
	keptCopies(t, e.st, x)
	startsB := len(e.o.Starts(b))
	sink := &orbPushes{}
	e.s.SetSink(sink)

	v := e.swap(x, "large")
	assert.Equal(t, threads.SwapKindSnapshot, v.Kind)
	assert.Equal(t, threads.SwapStageQuiesce, v.Stage)
	assert.True(t, v.Cancellable)
	assert.ElementsMatch(t, []string{a, b}, v.ThreadIDs, "受理时这台 orb 上的全部线程（含已归档）")
	assert.Equal(t, x, v.FromOrbID)

	op := e.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	assert.Equal(t, y, e.orbOf(a))
	assert.Equal(t, y, e.orbOf(b), "已归档线程一起改绑")
	assert.Equal(t, []string{"gone"}, keptOn(t, e.st, y), "早就不在盘上的仓库，留存跟着线程走")
	n, err := e.st.Q.CountOtherThreadsByOrb(e.ctx, db.CountOtherThreadsByOrbParams{OrbID: x})
	require.NoError(t, err)
	assert.Zero(t, n, "旧 orb 上不再有线程")
	assert.Equal(t, []string{x + ">" + y}, e.ho.Calls(), "改绑经 ProfileHandOver（同一事务）")
	assert.Equal(t, []string{x}, e.o.Snapshots())
	assert.Equal(t, []string{*op.SnapshotID}, e.o.SnapshotIDs(), "用受理时落库的快照 id")

	// 推送（S8 前端依赖）：阶段变化时两台 orb 都推，视图带 swap；改绑后来源没有 swap 与线程，目标带 rollback 与改绑后的线程
	stages := map[string][]string{}
	for _, o := range sink.all() {
		if o.Swap != nil && o.Swap.ID == v.ID {
			stages[o.ID] = append(stages[o.ID], string(o.Swap.Stage))
		}
	}
	assert.Contains(t, stages[x], threads.SwapStageQuiesce)
	assert.Contains(t, stages[x], threads.SwapStageRebind)
	assert.Contains(t, stages[y], threads.SwapStageProbe, "目标 orb 同样推送阶段")
	assert.Contains(t, stages[y], threads.SwapStageRebind)
	require.Eventually(t, func() bool {
		dst := sink.last(y)
		return dst.Rollback != nil && len(dst.ThreadIds) == 2
	}, 5*time.Second, 10*time.Millisecond, "改绑后推送目标 orb")
	src, dst := sink.last(x), sink.last(y)
	assert.Nil(t, src.Swap)
	assert.Empty(t, src.ThreadIds)
	assert.Nil(t, dst.Swap)
	assert.Equal(t, x, dst.Rollback.FromOrbID)
	assert.ElementsMatch(t, []string{a, b}, dst.ThreadIds, "目标带改绑后的线程")
	to := e.orb(y)
	assert.Equal(t, "large", to.Type)
	assert.True(t, to.Automation, "沿用来源的全自动标记")
	assert.Equal(t, "agent", to.GithubIdentity, "沿用来源的 GitHub 身份")
	assert.True(t, to.Untrusted, "不可信来源热换后新 orb 仍不可信（契约 10）")
	assert.Equal(t, *op.SnapshotID, to.Image, "只用这台 orb 自己的快照（契约 11）")
	shares, err := e.st.Q.ListPortalSharesByOrb(e.ctx, y)
	require.NoError(t, err)
	require.Len(t, shares, 1, "只复制未过期的公开分享")
	assert.EqualValues(t, 3000, shares[0].Port)
	assert.Equal(t, now+time.Hour.Milliseconds(), shares[0].ExpiresAt)

	require.NotNil(t, op.RetainUntil)
	assert.InDelta(t, time.Now().Add(time.Hour).UnixMilli(), *op.RetainUntil, float64(time.Minute.Milliseconds()))
	require.Eventually(t, func() bool { return slices.Contains(e.o.Pauses(), x+" freeze") }, 5*time.Second, 10*time.Millisecond, "旧 orb 被冻结")
	require.Eventually(t, func() bool { return e.orb(x).State == orbs.StateFrozen }, 5*time.Second, 10*time.Millisecond, "旧 orb 冻结保留")
	sw, err := e.s.SwapOf(e.ctx, x)
	require.NoError(t, err)
	assert.Nil(t, sw, "搬迁已结束")
	rb, err := e.s.RollbackOf(e.ctx, y)
	require.NoError(t, err)
	require.NotNil(t, rb)
	assert.Equal(t, x, rb.FromOrbID)

	// 会话在新 orb 上续上；已归档的线程不主动启动 agent
	e.prompt(a, "after swap")
	e.waitText(a, "after swap")
	assert.Len(t, e.o.Starts(b), startsB, "归档线程不在新 orb 上启动")

	// 保留期到期：旧 orb 交给 DeleteUnused
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE swap_ops SET retain_until = 1 WHERE id = ?`, v.ID)
	require.NoError(t, err)
	e.s.RetainSweepForTest(e.ctx)
	assert.Contains(t, e.o.Deletes(), x)
	assert.NotNil(t, e.op(v.ID).FromReleasedAt)
	rb, err = e.s.RollbackOf(e.ctx, y)
	require.NoError(t, err)
	assert.Nil(t, rb, "旧 orb 已回收：没有回滚")
	assert.NotContains(t, e.o.Deletes(), y)
}

func threadsPatchArchived() (p apigen.ThreadPatch) {
	v := true
	p.Archived = &v
	return p
}

// 每个阶段注入失败：目标 orb 被删、线程 orb_id 不变、来源 orb 从未进入删除；探测失败时暂持的消息回到旧 orb 并下发。
func TestSwapFailures(t *testing.T) {
	t.Run("snapshot", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.FailSnapshots(errors.New("disk full"))
		op := e.waitFinished(e.swap(x, "large").ID)
		assert.Equal(t, threads.SwapStageFailed, op.Stage)
		assert.Equal(t, threads.SwapFailSnapshot, *op.ErrorCode)
		assert.Contains(t, *op.Error, "disk full")
		assert.Nil(t, op.ToOrbID)
		assert.Empty(t, e.targets(x))
		assert.Equal(t, x, e.orbOf(a))
		e.sourceKept(x)
	})
	t.Run("create_orb", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.FailCreate(errors.New("provider offline"))
		op := e.waitFinished(e.swap(x, "large").ID)
		assert.Equal(t, threads.SwapFailCreate, *op.ErrorCode)
		assert.Empty(t, e.targets(x))
		assert.Equal(t, x, e.orbOf(a))
		e.sourceKept(x)
	})
	t.Run("target_failed", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.Hold(true)
		v := e.swap(x, "large")
		op := e.waitOp(v.ID, "target created", func(op db.SwapOp) bool { return op.ToOrbID != nil })
		e.o.Fail(*op.ToOrbID)
		op = e.waitFinished(v.ID)
		assert.Equal(t, threads.SwapFailCreate, *op.ErrorCode)
		assert.Contains(t, e.o.Deletes(), *op.ToOrbID, "目标 orb 被删")
		assert.Equal(t, x, e.orbOf(a))
		e.sourceKept(x)
	})
	t.Run("probe_returns_held", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		arrived, release := e.o.GateCall("swap.probe")
		e.o.FailSwapProbe(a, "open_failed")
		v := e.swap(x, "large")
		<-arrived
		e.prompt(a, "held during swap")
		row, err := e.st.Q.GetThread(e.ctx, a)
		require.NoError(t, err)
		assert.Contains(t, string(row.StartupFrames), "held during swap", "搬迁中的消息暂持在库里")
		release()
		op := e.waitFinished(v.ID)
		assert.Equal(t, threads.SwapFailProbe, *op.ErrorCode)
		assert.Contains(t, *op.Error, a)
		assert.Contains(t, *op.Error, "open_failed")
		assert.Contains(t, e.o.Deletes(), *op.ToOrbID, "目标 orb 被删")
		assert.Equal(t, x, e.orbOf(a))
		e.waitText(a, "held during swap")
		e.sourceKept(x)
	})
	t.Run("threads_changed", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		c := e.thread("")
		arrived, release := e.o.GateCall("swap.probe")
		v := e.swap(x, "large")
		<-arrived
		// 受理之后挂上来源 orb 的线程（建线程入口已被 orb_swapping 挡住，这里直接改库模拟漏网的写）
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET orb_id = ? WHERE id = ?`, x, c)
		require.NoError(t, err)
		release()
		op := e.waitFinished(v.ID)
		assert.Equal(t, threads.SwapFailThreadsChanged, *op.ErrorCode)
		assert.Contains(t, *op.Error, c)
		assert.Contains(t, e.o.Deletes(), *op.ToOrbID)
		assert.Equal(t, x, e.orbOf(a), "CAS 整体回滚：原有线程不动")
		assert.Equal(t, x, e.orbOf(c))
		e.sourceKept(x)
	})
}

// 每个阶段之后重启控制面：新服务读同一库续作到 done，且不建第二台目标 orb。
func TestSwapRestartResumes(t *testing.T) {
	check := func(e *swapEnv, id, a, x string) {
		e.t.Helper()
		op := e.waitFinished(id)
		require.Equal(e.t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		assert.Equal(e.t, []string{*op.ToOrbID}, e.targets(x), "只有一台目标 orb")
		assert.Equal(e.t, *op.ToOrbID, e.orbOf(a))
		e.sourceKept(x)
	}
	t.Run("quiesce", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.s.Close()
		id, snap := ids.New("swp"), ids.Snapshot()
		require.NoError(t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: id, Kind: threads.SwapKindSnapshot, Stage: threads.SwapStageQuiesce,
			FromOrbID: &x, SnapshotID: &snap, TargetProvider: e.orb(x).ProviderID, TargetType: "large", RequestedBy: "owner", Now: time.Now().UnixMilli()}))
		require.NoError(t, e.st.Q.AddSwapOpThread(e.ctx, db.AddSwapOpThreadParams{OpID: id, ThreadID: a}))
		e.o.Rebind()
		e.start()
		check(e, id, a, x)
	})
	t.Run("snapshot", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.GateSnapshots(true)
		v := e.swap(x, "large")
		require.Eventually(t, func() bool { return len(e.o.Snapshots()) == 1 }, 10*time.Second, 10*time.Millisecond)
		assert.Equal(t, threads.SwapStageSnapshot, e.op(v.ID).Stage)
		e.o.GateSnapshots(false)
		e.restart()
		check(e, v.ID, a, x)
		ids := e.o.SnapshotIDs()
		require.Len(t, ids, 2)
		assert.Equal(t, ids[0], ids[1], "续作沿用同一个快照 id")
	})
	t.Run("create_orb", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.Hold(true)
		v := e.swap(x, "large")
		op := e.waitOp(v.ID, "target created", func(op db.SwapOp) bool { return op.ToOrbID != nil })
		assert.Equal(t, threads.SwapStageCreateOrb, op.Stage)
		e.restart()
		e.o.Hold(false)
		e.o.Release(*op.ToOrbID)
		check(e, v.ID, a, x)
	})
	t.Run("probe", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		arrived, release := e.o.GateCall("swap.probe")
		v := e.swap(x, "large")
		<-arrived
		assert.Equal(t, threads.SwapStageProbe, e.op(v.ID).Stage)
		e.restart()
		release()
		check(e, v.ID, a, x)
	})
	t.Run("rebind", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		arrived, release := e.o.GateCall("agent.stop")
		v := e.swap(x, "large")
		<-arrived
		assert.Equal(t, threads.SwapStageRebind, e.op(v.ID).Stage)
		e.restart()
		assert.Equal(t, threads.SwapStageRebind, e.op(v.ID).Stage, "关闭时改绑事务没有提交")
		release()
		check(e, v.ID, a, x)
	})
}

// 等待静止阶段可取消（暂持的消息回到旧 orb 并下发）；快照之后取消得 swap_not_cancellable；等待超时 → quiesce_timeout。
func TestSwapCancelAndQuiesceTimeout(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		require.NoError(t, e.s.BlockQuiesceForTest(e.ctx, a, true))
		v := e.swap(x, "large")
		e.prompt(a, "while waiting")
		time.Sleep(100 * time.Millisecond)
		assert.Equal(t, threads.SwapStageQuiesce, e.op(v.ID).Stage, "线程不静止：停在等待静止")
		sw, err := e.s.SwapOf(e.ctx, x)
		require.NoError(t, err)
		require.NotNil(t, sw)
		assert.True(t, sw.Cancellable)
		got, err := e.s.CancelSwap(e.ctx, x)
		require.NoError(t, err)
		assert.Equal(t, threads.SwapStageCancelled, got.Stage)
		assert.False(t, got.Cancellable)
		require.NoError(t, e.s.BlockQuiesceForTest(e.ctx, a, false))
		e.waitText(a, "while waiting")
		assert.Empty(t, e.o.Snapshots(), "取消发生在快照之前")
		assert.Equal(t, x, e.orbOf(a))
		_, err = e.s.CancelSwap(e.ctx, x)
		assert.Equal(t, threads.CodeSwapNotCancellable, errCodeOf(err), "没有未结束的搬迁")
	})
	t.Run("after_snapshot", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		e.o.GateSnapshots(true)
		v := e.swap(x, "large")
		require.Eventually(t, func() bool { return len(e.o.Snapshots()) == 1 }, 10*time.Second, 10*time.Millisecond)
		_, err := e.s.CancelSwap(e.ctx, x)
		assert.Equal(t, threads.CodeSwapNotCancellable, errCodeOf(err))
		assert.Equal(t, threads.SwapStageSnapshot, e.op(v.ID).Stage)
	})
	t.Run("quiesce_timeout", func(t *testing.T) {
		e := newSwapEnv(t, func(c *threads.Config) { c.Swap.QuiesceTimeout = 300 * time.Millisecond })
		a := e.thread("")
		x := e.orbOf(a)
		require.NoError(t, e.s.BlockQuiesceForTest(e.ctx, a, true))
		op := e.waitFinished(e.swap(x, "large").ID)
		assert.Equal(t, threads.SwapStageFailed, op.Stage)
		assert.Equal(t, threads.SwapFailQuiesceTimeout, *op.ErrorCode)
		assert.Empty(t, e.o.Snapshots())
		assert.Equal(t, x, e.orbOf(a))
	})
}

// 回滚：保留期内回滚成功，旧 orb 重新持有线程、换来的 orb 立即回收；换后在新 orb 上有过新回合时探测拒绝回滚。
func TestSwapRollback(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		first := e.waitFinished(e.swap(x, "large").ID)
		require.Equal(t, threads.SwapStageDone, first.Stage, "error: %v", first.Error)
		y := *first.ToOrbID
		e.waitIdle(a)

		v, err := e.s.RollbackSwap(e.ctx, y, "owner")
		require.NoError(t, err)
		assert.Equal(t, threads.SwapKindRollback, v.Kind)
		assert.Equal(t, y, v.FromOrbID)
		assert.Equal(t, x, v.ToOrbID)
		op := e.waitFinished(v.ID)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		assert.Equal(t, x, e.orbOf(a), "旧 orb 重新持有线程")
		assert.Equal(t, []string{y}, e.targets(x), "回滚不新建 orb")
		require.NotNil(t, op.RetainUntil)
		assert.LessOrEqual(t, *op.RetainUntil, time.Now().UnixMilli(), "换来的 orb 立即可回收")
		assert.NotNil(t, e.op(first.ID).FromReleasedAt, "被回滚的热换不再保留旧 orb")
		rb, err := e.s.RollbackOf(e.ctx, y)
		require.NoError(t, err)
		assert.Nil(t, rb)
		require.Eventually(t, func() bool { return slices.Contains(e.o.Pauses(), y+" freeze") }, 5*time.Second, 10*time.Millisecond)
		e.s.RetainSweepForTest(e.ctx)
		assert.Contains(t, e.o.Deletes(), y)
		assert.NotContains(t, e.o.Deletes(), x)
		// 回滚完成后线程回到旧 orb：ThreadSwappedAway(x, a) 仍为真，但内存与库里的 orb 一致，闸门照常放行
		e.prompt(a, "back home")
		e.waitText(a, "back home")
		row, err := e.st.Q.GetThread(e.ctx, a)
		require.NoError(t, err)
		assert.NotContains(t, string(row.StartupFrames), `"orynHeld":true`, "没有被暂持")
	})
	// omp 停机时往旧盘的会话里记一行，在新 orb 上一启动又记一行：两边长短不同，但没有新消息，照样能回去
	t.Run("bookkeeping only", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		log := func(orb, id, pad string) {
			t.Helper()
			files, err := filepath.Glob(filepath.Join(e.o.Home(orb), ".oryn", "threads", a, "*.jsonl"))
			require.NoError(t, err)
			require.Len(t, files, 1)
			f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
			require.NoError(t, err)
			_, err = fmt.Fprintf(f, `{"type":"custom","id":%q,"parentId":null,"timestamp":%q,"customType":"session","data":%q}`+"\n",
				id, time.Now().UTC().Format(time.RFC3339Nano), pad)
			require.NoError(t, err)
			require.NoError(t, f.Close())
		}
		has := func(id string) bool {
			var n int
			require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT count(*) FROM entries WHERE thread_id = ? AND entry_id = ?`, a, id).Scan(&n))
			return n == 1
		}
		first := e.waitFinished(e.swap(x, "large").ID)
		require.Equal(t, threads.SwapStageDone, first.Stage, "error: %v", first.Error)
		y := *first.ToOrbID
		e.waitIdle(a)
		log(x, "exit0001", strings.Repeat("x", 90))
		log(y, "actv0001", "")
		require.Eventually(t, func() bool { return has("actv0001") }, 10*time.Second, 10*time.Millisecond)

		v, err := e.s.RollbackSwap(e.ctx, y, "owner")
		require.NoError(t, err)
		op := e.waitFinished(v.ID)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		e.prompt(a, "back home")
		e.waitText(a, "back home")
	})
	t.Run("diverged", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		first := e.waitFinished(e.swap(x, "large").ID)
		require.Equal(t, threads.SwapStageDone, first.Stage, "error: %v", first.Error)
		y := *first.ToOrbID
		e.prompt(a, "new turn on the new orb")
		e.waitText(a, "new turn on the new orb")
		e.waitIdle(a)
		pauses := len(e.o.Pauses())

		v, err := e.s.RollbackSwap(e.ctx, y, "")
		require.NoError(t, err)
		op := e.waitFinished(v.ID)
		assert.Equal(t, threads.SwapStageFailed, op.Stage)
		assert.Equal(t, threads.SwapFailProbe, *op.ErrorCode)
		assert.Contains(t, *op.Error, "new messages since the move")
		assert.Equal(t, y, e.orbOf(a), "线程留在新 orb")
		assert.NotContains(t, e.o.Deletes(), x, "回滚失败不删保留的旧 orb")
		assert.Contains(t, e.o.Pauses()[pauses:], x+" freeze", "唤醒的旧 orb 重新冻结")
		rb, err := e.s.RollbackOf(e.ctx, y)
		require.NoError(t, err)
		assert.NotNil(t, rb, "保留期内仍可再试")
	})
	t.Run("unreachable", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		x := e.orbOf(a)
		first := e.waitFinished(e.swap(x, "large").ID)
		require.Equal(t, threads.SwapStageDone, first.Stage, "error: %v", first.Error)
		y := *first.ToOrbID
		e.waitIdle(a)

		require.Eventually(t, func() bool {
			o, err := e.st.Q.GetOrb(e.ctx, x)
			return err == nil && o.State == "frozen"
		}, 5*time.Second, 10*time.Millisecond, "被换下的 orb 先冻结")

		// 旧 orb 所在的 Docker 一直连不上：唤醒任务反复推迟，不会以失败结束
		e.o.HoldWake(x)
		old, err := e.st.Q.GetOrb(e.ctx, x)
		require.NoError(t, err)
		e.o.SetState(x, "waking")
		_, err = e.st.DB.ExecContext(e.ctx, `INSERT INTO jobs (id, provider_id, orb_id, op, error, created_at) VALUES ('job_wait', ?, ?, 'spawn', 'orb_unavailable: runtime_unreachable: down', 1)`, old.ProviderID, x)
		require.NoError(t, err)
		v, err := e.s.RollbackSwap(e.ctx, y, "owner")
		require.NoError(t, err)
		e.prompt(a, "sent while rolling back")
		op := e.waitFinished(v.ID)
		assert.Equal(t, threads.SwapStageFailed, op.Stage)
		assert.Contains(t, *op.Error, "runtime_unreachable")
		assert.Equal(t, y, e.orbOf(a), "线程留在新 orb")
		assert.NotContains(t, e.o.Deletes(), x)
		e.waitText(a, "sent while rolling back")
	})
	t.Run("none", func(t *testing.T) {
		e := newSwapEnv(t, nil)
		a := e.thread("")
		_, err := e.s.RollbackSwap(e.ctx, e.orbOf(a), "owner")
		assert.Equal(t, threads.CodeSwapNoRollback, errCodeOf(err))
	})
}

// 受理校验与搬迁期间的互斥。
func TestSwapValidationAndExclusion(t *testing.T) {
	e := newSwapEnv(t, nil)
	var provID string
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT id FROM providers WHERE name = 'test'`).Scan(&provID))
	special := func(mod func(*db.CreateOrbParams)) string {
		id := ids.Orb()
		p := db.CreateOrbParams{ID: id, ProviderID: provID, Type: "medium", State: "ready", StateChangedAt: 1, TokenHash: ids.Hash(id), CreatedAt: 1}
		mod(&p)
		require.NoError(t, e.st.Q.CreateOrb(e.ctx, p))
		return id
	}
	_, runner, err := e.o.AddRunner("r", nil, nil)
	require.NoError(t, err)
	for name, id := range map[string]string{
		"runner":      runner,
		"box":         special(func(p *db.CreateOrbParams) { p.Box = new(int64(1)) }),
		"computer":    special(func(p *db.CreateOrbParams) { p.Computer = new(int64(1)) }),
		"coordinator": special(func(p *db.CreateOrbParams) { p.Coordinator = true }),
		"sandbox":     special(func(p *db.CreateOrbParams) { p.SandboxNetwork = new("none") }),
		"pool":        special(func(p *db.CreateOrbParams) { p.PoolState = new("ready") }),
		"requested":   special(func(p *db.CreateOrbParams) { p.State = "requested" }),
		"no_threads":  special(func(*db.CreateOrbParams) {}),
	} {
		_, err := e.s.SwapOrb(e.ctx, threads.SwapRequest{OrbID: id, Type: "large"})
		assert.Equal(t, threads.CodeSwapUnsupported, errCodeOf(err), name)
	}

	a := e.thread("")
	x := e.orbOf(a)
	for _, c := range []struct {
		req  threads.SwapRequest
		code string
	}{
		{threads.SwapRequest{OrbID: x, Type: "medium"}, threads.CodeSwapSameType},
		{threads.SwapRequest{OrbID: x, Type: "huge"}, "invalid"},
		{threads.SwapRequest{OrbID: x}, "invalid"},
		{threads.SwapRequest{OrbID: x, Type: "large", Provider: "elsewhere"}, threads.CodeSwapCrossProvider},
		{threads.SwapRequest{OrbID: x, Type: "large", RequestedBy: "robot"}, "invalid"},
		{threads.SwapRequest{OrbID: "orb_missing", Type: "large"}, "not_found"},
	} {
		_, err := e.s.SwapOrb(e.ctx, c.req)
		assert.Equal(t, c.code, errCodeOf(err), "%+v", c.req)
	}
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET fork_op = ? WHERE id = ?`, []byte(`{"stage":"fork","src":"T-x"}`), a)
	require.NoError(t, err)
	_, err = e.s.SwapOrb(e.ctx, threads.SwapRequest{OrbID: x, Type: "large"})
	assert.Equal(t, threads.CodeSwapForkPending, errCodeOf(err))
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET fork_op = NULL WHERE id = ?`, a)
	require.NoError(t, err)

	// 搬迁进行中：再次受理、fork、在来源上建线程都被挡住
	e.o.GateSnapshots(true)
	v, err := e.s.SwapOrb(e.ctx, threads.SwapRequest{OrbID: x, Type: "large", Provider: "test", RequestedBy: "assistant"})
	require.NoError(t, err, "provider 写来源自己的名字可以")
	assert.Equal(t, "assistant", v.RequestedBy)
	_, err = e.s.SwapOrb(e.ctx, threads.SwapRequest{OrbID: x, Type: "large"})
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
	_, err = e.s.Fork(e.ctx, a, nil, "share")
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
	_, err = e.s.Fork(e.ctx, a, nil, "copy")
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
	_, err = e.s.Create(e.ctx, threads.CreateParams{Prompt: "x", OrbID: x})
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
}

// 不认识的 kind / stage（更新的版本写的行）被 recoverSwaps 跳过且不被修改。
func TestSwapRecoverSkipsUnknown(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	b := e.thread("")
	z := e.orbOf(b)
	e.s.Close()
	rows := map[string][2]string{}
	// M39 起 transfer / export 是已知值：用仍然未知的 kind，以及 snapshot 不认识的 import 阶段
	for orb, ks := range map[string][2]string{x: {"future_kind", "export"}, z: {threads.SwapKindSnapshot, "import"}} {
		id, snap := ids.New("swp"), ids.Snapshot()
		require.NoError(t, e.st.Q.CreateSwapOp(e.ctx, db.CreateSwapOpParams{ID: id, Kind: ks[0], Stage: ks[1], FromOrbID: &orb,
			SnapshotID: &snap, TargetProvider: "p", TargetType: "large", RequestedBy: "owner", Now: 42}))
		rows[id] = ks
	}
	e.o.Rebind()
	e.start()
	time.Sleep(300 * time.Millisecond)
	for id, ks := range rows {
		op := e.op(id)
		assert.Equal(t, ks[1], op.Stage)
		assert.EqualValues(t, 42, op.UpdatedAt, "不改动")
		assert.Nil(t, op.FinishedAt)
	}
	assert.Empty(t, e.o.Snapshots())
}

// 改绑事务已提交、Profile 还在新 orb 上装载（rebound 尚未交接内存路由）的窗口里：搬迁已是 done，但消息类命令仍须暂持、
// 其余命令回 orb_swapping，旧 orb 上的 agent 与 ctl 什么都收不到、旧 orb 不被唤醒；交接后暂持的消息只在新 orb 上下发一次。
// 回滚完成后线程回到旧 orb，闸门不能一直关着（TestSwapRollback/ok 的 "back home" 同样覆盖）。
func TestSwapRebindWindowHolds(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	release := make(chan struct{})
	e.ho.mu.Lock()
	e.ho.block, e.ho.committed = release, make(chan struct{})
	committed := e.ho.committed
	e.ho.mu.Unlock()

	v := e.swap(x, "large")
	select {
	case <-committed:
	case <-time.After(15 * time.Second):
		t.Fatal("改绑事务没有提交")
	}
	op := e.op(v.ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "窗口内搬迁已是 done")
	y := *op.ToOrbID
	require.Equal(t, y, e.orbOf(a), "库已改绑")
	calls, starts := len(e.o.Calls()), len(e.o.Starts(a))

	e.prompt(a, "inside the rebind window")
	err := e.s.Command(e.ctx, a, json.RawMessage(`{"type":"bash","command":"ls"}`), nil)
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err), "非暂持类命令回 orb_swapping")
	row, err := e.st.Q.GetThread(e.ctx, a)
	require.NoError(t, err)
	assert.Contains(t, string(row.StartupFrames), `"orynHeld":true`, "消息进了暂持")
	assert.Contains(t, string(row.StartupFrames), "inside the rebind window")
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, calls, len(e.o.Calls()), "旧 orb 没收到 ctl（没有唤醒、没有 agent.start）")
	assert.Len(t, e.o.Starts(a), starts)
	assert.Zero(t, e.userMessages(a, "inside the rebind window"), "旧 orb 的 agent 没收到消息")
	assert.NotContains(t, e.o.Pauses(), x+" freeze", "交接前不冻结旧 orb")

	close(release)
	e.waitText(a, "inside the rebind window")
	require.Eventually(t, func() bool { return slices.Contains(e.o.Pauses(), x+" freeze") }, 5*time.Second, 10*time.Millisecond)
	e.waitIdle(a)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, 1, e.userMessages(a, "inside the rebind window"), "交接后只下发一次")
	assert.Greater(t, len(e.o.Starts(a)), starts, "在新 orb 上启动 agent")
	assert.Equal(t, y, e.orbOf(a))
	row, err = e.st.Q.GetThread(e.ctx, a)
	require.NoError(t, err)
	assert.NotContains(t, string(row.StartupFrames), `"orynHeld":true`, "暂持已放出")

	// 窗口之外闸门照常打开
	e.prompt(a, "after the window")
	e.waitText(a, "after the window")
}

// userMessages 数线程转录里含 text 的 user 消息条目。
func (e *swapEnv) userMessages(id, text string) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM entries WHERE thread_id = ? AND type = 'message'
		AND json_extract(payload, '$.message.role') = 'user' AND CAST(payload AS TEXT) LIKE ?`, id, "%"+text+"%").Scan(&n))
	return n
}

// orbPushes 记录推送的 orb（Sink.Orb），其余事件丢弃。
type orbPushes struct {
	threads.NopSink
	mu   sync.Mutex
	orbs []apigen.Orb
}

func (p *orbPushes) Orb(o apigen.Orb) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.orbs = append(p.orbs, o)
}

func (p *orbPushes) all() []apigen.Orb {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]apigen.Orb(nil), p.orbs...)
}

// last 返回最近一次推送的 id 那台 orb（没有时为零值）。
func (p *orbPushes) last(id string) apigen.Orb {
	all := p.all()
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].ID == id {
			return all[i]
		}
	}
	return apigen.Orb{}
}
