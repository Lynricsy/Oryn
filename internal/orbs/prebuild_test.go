package orbs

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ---- M35 夹具：假基线来源与开启预构建的 M11a 环境 ----

const (
	sha1 = "c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1"
	sha2 = "c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2c2"
	sha3 = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
)

// fakeBaseline 是可控的基线来源：每个项目一个基线读数；incompatible 里的「old>new」判为不兼容。
type fakeBaseline struct {
	mu           sync.Mutex
	sha          map[string]string
	readAt       map[string]int64 // 0 = 读取时的当前时间
	incompatible map[string]bool
	kicks        map[string]int
}

func newFakeBaseline() *fakeBaseline {
	return &fakeBaseline{sha: map[string]string{}, readAt: map[string]int64{}, incompatible: map[string]bool{}, kicks: map[string]int{}}
}

func (b *fakeBaseline) set(prj, sha string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sha[prj] = sha
}

func (b *fakeBaseline) setReadAt(prj string, at int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.readAt[prj] = at
}

func (b *fakeBaseline) breakCompat(old, new string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.incompatible[old+">"+new] = true
}

func (b *fakeBaseline) BaselineSHA(_ context.Context, prj string) (string, int64, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sha, ok := b.sha[prj]
	at := b.readAt[prj]
	if at == 0 {
		at = time.Now().UnixMilli()
	}
	return sha, at, ok, nil
}

func (b *fakeBaseline) BaselineCompatible(_ context.Context, _, old, new string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.incompatible[old+">"+new], nil
}

func (b *fakeBaseline) Kick(prj string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.kicks[prj]++
}

func (b *fakeBaseline) kicked(prj string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.kicks[prj]
}

const (
	testDebounce    = 150 * time.Millisecond
	testMinInterval = 300 * time.Millisecond
)

func prebuildSnapCfg() config.Snapshots {
	c := defaultSnapCfg()
	c.Prebuild = config.Prebuild{
		Enabled: true, Debounce: config.Duration(testDebounce), MinInterval: config.Duration(testMinInterval),
		MaxConcurrent: 1, MaxTotal: 4, RenewBefore: config.Duration(time.Hour), PollInterval: config.Duration(time.Minute),
		FailureBackoff: config.Duration(time.Hour),
	}
	return c
}

type prebuildEnv struct {
	*m11Env
	base *fakeBaseline
}

// newPrebuildEnv 不运行 Service.Run：预构建对账由测试显式调用。
func newPrebuildEnv(t *testing.T, mod func(*Config)) *prebuildEnv {
	e := newM11Env(t, []string{FeatureRepoUpdate}, false, func(c *Config) {
		c.Snapshots = prebuildSnapCfg()
		c.Pool = defaultPoolCfg()
		if mod != nil {
			mod(c)
		}
	})
	b := newFakeBaseline()
	e.svc.SetBaseline(b)
	return &prebuildEnv{m11Env: e, base: b}
}

// activeProject 建一个 72 小时内有新线程、基线为 sha 的项目。
func (e *prebuildEnv) activeProject(name, sha string, mod func(*db.CreateProjectParams)) string {
	e.t.Helper()
	prj := e.project(name, mod)
	e.touchProject(prj)
	e.base.set(prj, sha)
	return prj
}

// builders 返回项目里未失效的构建 orb。
func (e *prebuildEnv) builders(prj string) []db.Orb {
	e.t.Helper()
	rows, err := e.st.Q.ListPoolOrbs(context.Background(), &prj)
	require.NoError(e.t, err)
	var out []db.Orb
	for _, o := range rows {
		if derefStr(o.PoolState) == PoolPrebuild && !poolDead(o.State) {
			out = append(out, o)
		}
	}
	return out
}

// startBuilder 反复对账直到项目有一台构建 orb（越过 debounce），返回它。多出来的 orb 即使已经不在构建也算：假 setup 瞬间就完，
// 机器忙时读到之前它可能已经构建完、被回收，之后不会再建。
func (e *prebuildEnv) startBuilder(prj string) db.Orb {
	e.t.Helper()
	ctx := context.Background()
	orbIDs := func() []string {
		rows, err := e.st.DB.QueryContext(ctx, `SELECT id FROM orbs WHERE project_id = ?`, prj)
		require.NoError(e.t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			require.NoError(e.t, rows.Scan(&id))
			out = append(out, id)
		}
		require.NoError(e.t, rows.Err())
		return out
	}
	before := orbIDs()
	var b db.Orb
	require.Eventually(e.t, func() bool {
		e.svc.prebuildReconcile(ctx)
		if bs := e.builders(prj); len(bs) == 1 {
			b = bs[0]
			return true
		}
		added := slices.DeleteFunc(orbIDs(), func(id string) bool { return slices.Contains(before, id) })
		if len(added) != 1 {
			return false
		}
		var err error
		b, err = e.st.Q.GetOrb(ctx, added[0])
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)
	return b
}

// readySnapshot 等项目出现一份 base_commit = sha 的就绪快照。
func (e *prebuildEnv) readySnapshot(prj, sha string) db.ProjectSnapshot {
	e.t.Helper()
	var snap db.ProjectSnapshot
	require.Eventually(e.t, func() bool {
		for _, r := range e.snapshots(prj) {
			if r.State == SnapshotReady && r.BaseCommit == sha {
				snap = r
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	return snap
}

// buildEnded 等项目唯一一个键的构建记录结束。
func (e *prebuildEnv) buildEnded(prj string) db.ProjectPrebuild {
	e.t.Helper()
	var row db.ProjectPrebuild
	require.Eventually(e.t, func() bool {
		rows, err := e.st.Q.ListProjectPrebuildsByProject(context.Background(), prj)
		if err != nil || len(rows) != 1 {
			return false
		}
		row = rows[0].ProjectPrebuild
		return row.OrbID == nil && row.StartedAt != nil
	}, 10*time.Second, 20*time.Millisecond)
	return row
}

// seedSnapshot 让构建 orb 从基础镜像做出项目的第一份快照（基线 sha），返回它。
func (e *prebuildEnv) seedSnapshot(prj, sha string) db.ProjectSnapshot {
	e.t.Helper()
	e.commit.Store(sha)
	e.startBuilder(prj)
	snap := e.readySnapshot(prj, sha)
	e.buildEnded(prj)
	return snap
}

// setOps 在运行时替换预构建配置。
func (e *prebuildEnv) setPrebuild(mod func(*config.Prebuild)) {
	c := e.svc.snapCfg()
	mod(&c.Prebuild)
	e.svc.SetOps(e.svc.idleCfg(), c)
}

// ---- 测试 ----

// 开启预构建后，用户线程的 orb 不发布快照、只触发对账；构建 orb 从基础镜像做出第一份快照后回收，之后的新 orb 从它启动。
func TestPrebuildPublishesInsteadOfUserOrbs(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)

	user := e.createReady(CreateParams{ProjectID: prj})
	assert.Empty(t, e.snapshots(prj), "用户线程的 orb 不在关键路径上拍快照")
	assert.Zero(t, e.drv.countOps("snapshot"))
	assert.Len(t, e.svc.prebuildKick, 1, "没命中快照时触发预构建对账")
	for _, c := range e.setupCalls(user.ID) {
		assert.Nil(t, c.DeferResume)
	}

	b := e.startBuilder(prj)
	snap := e.readySnapshot(prj, sha1)
	assert.Equal(t, b.ID, derefStr(snap.SourceOrbID))
	assert.Zero(t, snap.Depth)
	row := e.buildEnded(prj)
	assert.Nil(t, row.FailedSha, "发布成功不进退避")
	require.Eventually(t, func() bool {
		o, err := e.st.Q.GetOrb(ctx, b.ID)
		return err == nil && (o.State == StateDeleting || o.State == StateDeleted)
	}, 10*time.Second, 20*time.Millisecond, "项目不预热时构建 orb 结束即回收")

	next := e.createReady(CreateParams{ProjectID: prj})
	from, _ := e.spawnedFrom(next.ID)
	assert.Equal(t, snap.ID, from)

	// 已是最新且没到续期阈值：不再构建
	time.Sleep(testMinInterval)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj))
}

// 构建 orb 不可认领；关闭预构建时用户 orb 照旧自己发布（M11a）。
func TestPrebuildNotClaimableAndLegacyWhenDisabled(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, func(p *db.CreateProjectParams) { p.WarmOrbs = new(int64(1)) })
	block := make(chan struct{})
	e.block.Store(block)
	b := e.startBuilder(prj)
	_, ok := e.svc.ClaimPool(ctx, CreateParams{ProjectID: prj})
	assert.False(t, ok, "构建中的 orb 不能被线程认领")
	close(block)
	e.readySnapshot(prj, sha1)
	e.buildEnded(prj)
	// D2：项目要预热一台，构建 orb 结束后转为 idle 池 orb
	require.Eventually(t, func() bool {
		o, err := e.st.Q.GetOrb(ctx, b.ID)
		return err == nil && o.State == StateReady && derefStr(o.PoolState) == PoolIdle
	}, 10*time.Second, 20*time.Millisecond)

	e2 := newPrebuildEnv(t, nil)
	e2.setPrebuild(func(p *config.Prebuild) { p.Enabled = false })
	prj2 := e2.activeProject("legacy", sha1, nil)
	o := e2.createReady(CreateParams{ProjectID: prj2})
	snap := e2.readySnapshot(prj2, sha1)
	assert.Equal(t, o.ID, derefStr(snap.SourceOrbID), "关闭预构建时由用户 orb 发布")
	assert.Empty(t, e2.svc.prebuildKick)
}

// 基线前进：连续推送合并成一次增量构建（取最后一个提交），min_interval 内不重建。
func TestPrebuildAdvanceCoalescesAndRateLimits(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	first := e.seedSnapshot(prj, sha1)

	e.mode.Store(modeRefresh)
	e.base.set(prj, sha2)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj), "debounce 内不开建")
	e.base.set(prj, sha3)
	e.commit.Store(sha3)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj), "新提交重新计 debounce")

	b := e.startBuilder(prj)
	snap := e.readySnapshot(prj, sha3)
	assert.Equal(t, b.ID, derefStr(snap.SourceOrbID))
	assert.Equal(t, int64(1), snap.Depth, "兼容的前进在旧快照上增量构建")
	assert.Equal(t, first.LineageAt, snap.LineageAt)
	assert.Equal(t, RetireSuperseded, retireReason(e.snapshot(first.ID)))
	row := e.buildEnded(prj)
	assert.Equal(t, sha3, derefStr(row.StartedSha))

	// min_interval 生效期间基线再前进：不开建；放宽后开建
	e.setPrebuild(func(p *config.Prebuild) { p.MinInterval = config.Duration(time.Hour) })
	e.base.set(prj, sha2)
	time.Sleep(testDebounce + 50*time.Millisecond)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj))
	e.setPrebuild(func(p *config.Prebuild) { p.MinInterval = config.Duration(testMinInterval) })
	e.startBuilder(prj)
}

// 不兼容的前进：立即退役旧快照，之后的新 orb 从基础镜像起；构建 orb 从基础镜像开新血统。
func TestPrebuildIncompatibleRetiresAtOnce(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	first := e.seedSnapshot(prj, sha1)

	e.base.breakCompat(sha1, sha2)
	e.base.set(prj, sha2)
	e.commit.Store(sha2)
	e.svc.prebuildReconcile(ctx)
	assert.Equal(t, RetireSetupChanged, retireReason(e.snapshot(first.ID)), "不等 debounce，当轮退役")
	assert.Empty(t, e.builders(prj))
	o := e.createReady(CreateParams{ProjectID: prj})
	from, _ := e.spawnedFrom(o.ID)
	assert.Empty(t, from, "抢跑的线程从干净的基础镜像起")

	b := e.startBuilder(prj)
	from, _ = e.spawnedFrom(b.ID)
	assert.Empty(t, from, "构建 orb 从基础镜像起")
	snap := e.readySnapshot(prj, sha2)
	assert.Zero(t, snap.Depth)
}

// 远端回滚到旧提交：读数早于快照时不按基线判断（只踢同步）；读数新鲜时按非快进退役。
func TestPrebuildRollbackNeedsFreshRead(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha2, nil)
	snap := e.seedSnapshot(prj, sha2)

	e.base.breakCompat(sha2, sha1)
	e.base.set(prj, sha1)
	e.base.setReadAt(prj, *snap.ReadyAt-time.Hour.Milliseconds())
	kicks := e.base.kicked(prj)
	time.Sleep(testDebounce + 50*time.Millisecond)
	e.svc.prebuildReconcile(ctx)
	assert.Equal(t, SnapshotReady, e.snapshot(snap.ID).State, "镜像落后于快照：不当作回滚")
	assert.Empty(t, e.builders(prj))
	assert.Greater(t, e.base.kicked(prj), kicks, "读数过旧时踢一次镜像同步")

	e.base.setReadAt(prj, 0)
	e.svc.prebuildReconcile(ctx)
	assert.Equal(t, RetireSetupChanged, retireReason(e.snapshot(snap.ID)), "新鲜读数显示回滚：按非快进退役")
}

// 血统将到期：从基础镜像续期，旧快照在新快照发布之前照常命中（先建后拆）。
func TestPrebuildRenewMakeBeforeBreak(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	old := e.seedSnapshot(prj, sha1)

	time.Sleep(testMinInterval)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj), "基线未变、没到续期阈值：不建")

	maxAge := e.svc.snapCfg().MaxAge.D()
	_, err := e.st.DB.Exec(`UPDATE project_snapshots SET lineage_at = ? WHERE id = ?`,
		time.Now().Add(-maxAge+30*time.Minute).UnixMilli(), old.ID)
	require.NoError(t, err)
	release := e.gateSnapshots() // 构建 orb 停在拍快照；用户 orb 不拍快照，不受影响
	b := e.startBuilder(prj)
	from, _ := e.spawnedFrom(b.ID)
	assert.Empty(t, from, "续期从基础镜像构建")

	o := e.createReady(CreateParams{ProjectID: prj})
	from, _ = e.spawnedFrom(o.ID)
	assert.Equal(t, old.ID, from, "构建期间旧快照照常命中")
	release()
	require.Eventually(t, func() bool { return e.snapshot(old.ID).State == SnapshotRetired }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, RetireSuperseded, retireReason(e.snapshot(old.ID)))
	fresh := e.readySnapshot(prj, sha1)
	assert.Zero(t, fresh.Depth)
	assert.Equal(t, b.ID, derefStr(fresh.SourceOrbID))
}

// setup 失败：构建 orb 回收，同一目标提交在退避期内不重建；基线换了新提交后可以再建。
func TestPrebuildFailureBackoff(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	e.mode.Store(modeFail)
	b := e.startBuilder(prj)
	row := e.buildEnded(prj)
	assert.Equal(t, sha1, derefStr(row.FailedSha))
	require.NotNil(t, row.BackoffUntil)
	require.Eventually(t, func() bool {
		o, err := e.st.Q.GetOrb(ctx, b.ID)
		return err == nil && (o.State == StateDeleting || o.State == StateDeleted)
	}, 10*time.Second, 20*time.Millisecond)

	time.Sleep(testMinInterval)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj), "失败的提交在退避期内不重建")

	e.mode.Store(modeHit)
	e.base.set(prj, sha2)
	e.startBuilder(prj)
}

// setup 短于 min_setup：不发布，配置与 setup 输入不变时不再空建。
func TestPrebuildFastSetupNotRebuilt(t *testing.T) {
	e := newPrebuildEnv(t, func(c *Config) { c.Snapshots.MinSetup = config.Duration(time.Minute) })
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	e.startBuilder(prj)
	row := e.buildEnded(prj)
	assert.Empty(t, e.snapshots(prj))
	require.NotNil(t, row.FastHash)
	_, err := e.st.DB.Exec(`UPDATE project_prebuilds SET failed_sha = NULL, backoff_until = NULL WHERE project_id = ?`, prj)
	require.NoError(t, err)

	time.Sleep(testMinInterval)
	e.svc.prebuildReconcile(ctx)
	assert.Empty(t, e.builders(prj), "上次太快没有发布：不空建")

	e.base.breakCompat(sha1, sha2)
	e.base.set(prj, sha2)
	e.startBuilder(prj)
}

// 每个 provider 同时只跑 max_concurrent 个构建；不活跃的项目不建。
func TestPrebuildConcurrencyAndActivity(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	block := make(chan struct{})
	e.block.Store(block)
	a := e.activeProject("a", sha1, nil)
	b := e.activeProject("b", sha1, nil)
	cold := e.project("cold", nil)
	e.base.set(cold, sha1)

	require.Eventually(t, func() bool {
		e.svc.prebuildReconcile(ctx)
		return len(e.builders(a))+len(e.builders(b)) == 1
	}, 5*time.Second, 20*time.Millisecond)
	for range 3 {
		e.svc.prebuildReconcile(ctx)
	}
	assert.Equal(t, 1, len(e.builders(a))+len(e.builders(b)), "max_concurrent = 1")
	assert.Empty(t, e.builders(cold), "不活跃的项目不建")

	// 第一台构建结束后轮到另一个项目
	e.block.Store((chan struct{})(nil))
	close(block)
	require.Eventually(t, func() bool {
		e.svc.prebuildReconcile(ctx)
		return len(e.snapshots(a)) == 1 && len(e.snapshots(b)) == 1
	}, 10*time.Second, 20*time.Millisecond)
	e.readySnapshot(a, sha1)
	e.readySnapshot(b, sha1)
	e.buildEnded(a)
	e.buildEnded(b)
}

// 构建记录与 orb 同一事务登记；没有记录指向的构建 orb（崩溃遗留）被回收、让出并发名额；进程在构建 orb 进 ready
// 之后、收尾之前退出时，对账补做结束与回收。
func TestPrebuildRegistrationAndOrphans(t *testing.T) {
	e := newPrebuildEnv(t, nil)
	ctx := context.Background()
	prj := e.activeProject("app", sha1, nil)
	gone := func(id string) func() bool {
		return func() bool {
			o, err := e.st.Q.GetOrb(ctx, id)
			return err == nil && (o.State == StateDeleting || o.State == StateDeleted)
		}
	}

	// 收尾前退出：一台已 ready、仍是 prebuild、记录还指向它的 orb
	stale := e.createReady(CreateParams{ProjectID: prj})
	_, err := e.st.DB.Exec(`UPDATE orbs SET pool_state = 'prebuild' WHERE id = ?`, stale.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.Q.StartProjectPrebuild(ctx, db.StartProjectPrebuildParams{
		ProjectID: prj, ProviderID: stale.ProviderID, Type: stale.Type, StartedAt: time.Now().UnixMilli(), StartedSha: new(sha1), OrbID: &stale.ID,
	}))
	e.svc.sweepPrebuilds(ctx)
	row := e.buildEnded(prj)
	assert.Equal(t, sha1, derefStr(row.FailedSha), "没有发布快照：按失败结束")
	require.Eventually(t, gone(stale.ID), 10*time.Second, 20*time.Millisecond)
	_, err = e.st.DB.Exec(`UPDATE project_prebuilds SET failed_sha = NULL, backoff_until = NULL WHERE project_id = ?`, prj)
	require.NoError(t, err)

	block := make(chan struct{})
	e.block.Store(block)
	b := e.startBuilder(prj)
	cur, err := e.st.Q.GetProjectPrebuild(ctx, db.GetProjectPrebuildParams{ProjectID: prj, ProviderID: b.ProviderID, Type: b.Type})
	require.NoError(t, err)
	row = cur
	assert.Equal(t, b.ID, derefStr(row.OrbID), "建 orb 的同一事务里登记")
	assert.Equal(t, sha1, derefStr(row.StartedSha))

	// 崩溃遗留：记录没有指向这台构建 orb
	_, err = e.st.DB.Exec(`UPDATE project_prebuilds SET orb_id = NULL WHERE project_id = ?`, prj)
	require.NoError(t, err)
	e.svc.prebuildReconcile(ctx)
	require.Eventually(t, gone(b.ID), 10*time.Second, 20*time.Millisecond, "孤儿构建 orb 被回收")
	next := e.startBuilder(prj)
	assert.NotEqual(t, b.ID, next.ID, "让出的并发名额可以再用")
	e.block.Store((chan struct{})(nil))
	close(block)
	e.readySnapshot(prj, sha1)
	e.buildEnded(prj)
}
