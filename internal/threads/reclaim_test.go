package threads_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// M39 S5：线程服务一侧的回收钩子（docs/plan-m39.md 第 5 节）在 threadstest harness 上的测试——维护唤醒不拉起 agent、
// 维护期内的用户活动取消回收且消息照常下发、删盘后线程只剩归档引用、删除最后一个线程释放归档。

// recReclaimer 是线程服务的 Reclaimer：维护标记与释放用真实的 wsarchive.Service（同一个库），AbortReclaim 按库里
// 进行中的回收归档取消（真实服务只认本进程在跑的回收任务，这里没有回收循环）。
type recReclaimer struct {
	*wsarchive.Service
	st *store.Store

	mu      sync.Mutex
	aborts  []string // AbortReclaim 的 orb（只记取消成功的）
	asked   []string // Reclaiming 被问到的 orb
	release []string // ReleaseIfUnused 的归档
}

func (r *recReclaimer) Reclaiming(orbID string) bool {
	r.mu.Lock()
	r.asked = append(r.asked, orbID)
	r.mu.Unlock()
	return r.Service.Reclaiming(orbID)
}

func (r *recReclaimer) AbortReclaim(ctx context.Context, orbID string) bool {
	a, err := r.st.Q.GetActiveArchiveByOrb(ctx, orbID)
	if err != nil || a.Purpose != wsarchive.PurposeReclaim {
		return false
	}
	ok, err := r.Fail(ctx, a.ID, wsarchive.CodeUserActivity, "used")
	if err != nil || !ok {
		return false
	}
	r.mu.Lock()
	r.aborts = append(r.aborts, orbID)
	r.mu.Unlock()
	return true
}

func (r *recReclaimer) ReleaseIfUnused(ctx context.Context, archiveID string) {
	r.mu.Lock()
	r.release = append(r.release, archiveID)
	r.mu.Unlock()
	r.Service.ReleaseIfUnused(ctx, archiveID)
}

func (r *recReclaimer) aborted() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.aborts...)
}

func (r *recReclaimer) wasAsked(orbID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.asked, orbID)
}

type reclaimThreadsEnv struct {
	*swapEnv
	rec *recReclaimer
	dir string // 归档目录
}

func newReclaimThreadsEnv(t *testing.T) *reclaimThreadsEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	st := storetest.Open(t, ctx, data)
	t.Cleanup(func() { _ = st.Close() })
	o, err := threadstest.NewOrbs(st, swapFakeomp(t), filepath.Join(dir, "orbs"), "FAKEOMP_DELAY_MS=1")
	require.NoError(t, err)
	t.Cleanup(o.Close)
	box, err := secrets.LoadOrCreate(data)
	require.NoError(t, err)
	archDir := filepath.Join(data, wsarchive.DirName)
	svc, err := wsarchive.New(wsarchive.Config{Dir: archDir, Box: box}, st, nil)
	require.NoError(t, err)
	rec := &recReclaimer{Service: svc, st: st}
	cfg := threads.Config{DataDir: data, Swap: threads.SwapConfig{RetainOld: time.Hour, ProbeTimeout: time.Minute}}
	e := &reclaimThreadsEnv{swapEnv: &swapEnv{t: t, ctx: ctx, st: st, o: o, cfg: cfg, ho: &recHandOver{st: st}}, rec: rec, dir: archDir}
	e.s = threads.New(cfg, st, o)
	e.s.SetReclaimer(rec)
	e.s.SetHandOver(e.ho)
	require.NoError(e.t, e.s.StartSwaps())
	t.Cleanup(e.s.Close)
	return e
}

// maintain 让 orb 停机后以「维护中」写一条回收归档（同回收循环的 Begin），返回归档 id。
func (e *reclaimThreadsEnv) maintain(orbID string) string {
	e.t.Helper()
	require.NoError(e.t, e.o.Pause(e.ctx, orbID, orbs.PauseStop))
	a, err := e.rec.Begin(e.ctx, orbID, wsarchive.PurposeReclaim)
	require.NoError(e.t, err)
	return a.ID
}

// wakeForMaintenance 维护唤醒（同回收循环的 orbs.Wake），等线程服务处理完就绪事件（问过维护标记）。
func (e *reclaimThreadsEnv) wakeForMaintenance(orbID string) {
	e.t.Helper()
	e.rec.mu.Lock()
	e.rec.asked = nil
	e.rec.mu.Unlock()
	require.NoError(e.t, e.o.Wake(e.ctx, orbID))
	require.Eventually(e.t, func() bool { return e.orb(orbID).State == orbs.StateReady && e.rec.wasAsked(orbID) },
		10*time.Second, 10*time.Millisecond)
}

func (e *reclaimThreadsEnv) archiveState(id string) (string, string) {
	e.t.Helper()
	a, err := e.st.Q.GetWorkspaceArchive(e.ctx, id)
	require.NoError(e.t, err)
	code := ""
	if a.ErrorCode != nil {
		code = *a.ErrorCode
	}
	return a.State, code
}

// 维护唤醒后没有任何 agent.start 发出（含已归档线程）；维护期内发消息 → 回收取消、消息下发、orb 未删除。
func TestReclaimMaintenanceWake(t *testing.T) {
	e := newReclaimThreadsEnv(t)
	a := e.thread("")
	orb := e.orbOf(a)
	b := e.thread(orb)
	_, err := e.s.Patch(e.ctx, b, threadsPatchArchived())
	require.NoError(t, err)

	arch := e.maintain(orb)
	startsA, startsB := len(e.o.Starts(a)), len(e.o.Starts(b))
	e.wakeForMaintenance(orb)
	time.Sleep(300 * time.Millisecond) // 给可能的后台 startAgent 时间（不应有）
	assert.Len(t, e.o.Starts(a), startsA, "维护唤醒不拉起 agent")
	assert.Len(t, e.o.Starts(b), startsB)
	assert.Empty(t, e.rec.aborted())
	st, _ := e.archiveState(arch)
	assert.Equal(t, wsarchive.StateExporting, st, "维护照常进行")

	// 维护期内发消息：先取消回收，再照常排队下发
	e.prompt(a, "during maintenance")
	e.waitText(a, "during maintenance")
	assert.Equal(t, []string{orb}, e.rec.aborted())
	st, code := e.archiveState(arch)
	assert.Equal(t, wsarchive.StateFailed, st)
	assert.Equal(t, wsarchive.CodeUserActivity, code)
	assert.NotContains(t, e.o.Deletes(), orb, "orb 未删除")
	assert.Greater(t, len(e.o.Starts(a)), startsA)
	e.waitIdle(a)
}

// 维护期内显式唤醒线程（Wake，打开线程时的唤醒）同样取消回收并补启动 agent；只读查询不取消。
func TestReclaimWakeAborts(t *testing.T) {
	e := newReclaimThreadsEnv(t)
	a := e.thread("")
	orb := e.orbOf(a)
	arch := e.maintain(orb)
	starts := len(e.o.Starts(a))
	e.wakeForMaintenance(orb)

	passive := []byte(`{"type":"get_state"}`)
	_ = e.s.Command(e.ctx, a, passive, nil)
	assert.Empty(t, e.rec.aborted(), "只读查询不算用户活动")

	require.NoError(t, e.s.Wake(e.ctx, a))
	assert.Equal(t, []string{orb}, e.rec.aborted())
	require.Eventually(t, func() bool { return len(e.o.Starts(a)) > starts }, 10*time.Second, 10*time.Millisecond, "取消后补启动 agent")
	st, code := e.archiveState(arch)
	assert.Equal(t, wsarchive.StateFailed, st)
	assert.Equal(t, wsarchive.CodeUserActivity, code)
}

// 删盘提交后（线程挂上 ready 归档、orb 删除）线程 orb_id 为空、workspace_archive_id 仍指向归档；archive_retention = 0：
// 删除一个线程归档仍在，删除最后一个线程后归档文件被删。
func TestReclaimDeletedOrbKeepsArchive(t *testing.T) {
	e := newReclaimThreadsEnv(t)
	a := e.thread("")
	orb := e.orbOf(a)
	b := e.thread(orb)

	// 同回收的删盘提交：归档 ready、线程挂上归档，然后删 orb
	arch := e.maintain(orb)
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE workspace_archives SET state = 'ready', ready_at = 1 WHERE id = ?`, arch)
	require.NoError(t, err)
	_, err = e.st.Q.AttachArchiveToOrbThreads(e.ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: arch, OrbID: orb})
	require.NoError(t, err)
	file := filepath.Join(e.dir, arch+".oss")
	require.NoError(t, os.WriteFile(file, []byte("sealed"), 0o600))
	require.NoError(t, e.o.Delete(e.ctx, orb))
	for _, id := range []string{a, b} {
		require.Eventually(t, func() bool {
			r, err := e.st.Q.GetThread(e.ctx, id)
			return err == nil && r.OrbID == nil
		}, 10*time.Second, 10*time.Millisecond)
		r, err := e.st.Q.GetThread(e.ctx, id)
		require.NoError(t, err)
		require.NotNil(t, r.WorkspaceArchiveID, "orb 删除后线程仍指向归档")
		assert.Equal(t, arch, *r.WorkspaceArchiveID)
	}
	st, _ := e.archiveState(arch)
	assert.Equal(t, wsarchive.StateReady, st)

	require.NoError(t, e.s.Delete(e.ctx, a))
	st, _ = e.archiveState(arch)
	assert.Equal(t, wsarchive.StateReady, st, "还有线程引用")
	assert.FileExists(t, file)
	require.NoError(t, e.s.Delete(e.ctx, b))
	st, _ = e.archiveState(arch)
	assert.Equal(t, wsarchive.StateDeleted, st, "最后一个线程删除后归档释放")
	assert.NoFileExists(t, file)
	e.rec.mu.Lock()
	assert.Equal(t, []string{arch, arch}, e.rec.release)
	e.rec.mu.Unlock()
	_, err = e.st.Q.GetActiveArchiveByOrb(e.ctx, orb)
	assert.True(t, errors.Is(err, sql.ErrNoRows))
}

// Orb 视图带 reclaimAt：线程服务推送的 orb 经 Reclaimer.ApplyReclaim 填写。
func TestReclaimOrbView(t *testing.T) {
	e := newReclaimThreadsEnv(t)
	a := e.thread("")
	orb := e.orbOf(a)
	pushes := &orbPushes{}
	e.s.SetSink(pushes)
	e.rec.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * 24 * time.Hour), ReclaimNotice: config.Duration(3 * 24 * time.Hour)})
	// harness 不写 orb_events：补上「曾经 ready」（回收口径要求）
	require.NoError(t, e.st.Q.InsertOrbEvent(e.ctx, db.InsertOrbEventParams{OrbID: orb, Ts: 1, FromState: "connecting", ToState: "ready", Detail: "{}"}))
	require.NoError(t, e.o.Pause(e.ctx, orb, orbs.PauseStop))
	var v apigen.Orb
	require.Eventually(t, func() bool {
		v = pushes.last(orb)
		return v.State == apigen.OrbState(orbs.StateStopped)
	}, 10*time.Second, 10*time.Millisecond)
	require.NotNil(t, v.ReclaimAt)
	require.NotNil(t, v.ReclaimNoticeAt)
	assert.Equal(t, *v.ReclaimAt-(3*24*time.Hour).Milliseconds(), *v.ReclaimNoticeAt)
}
