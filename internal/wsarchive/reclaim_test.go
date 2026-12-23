package wsarchive

import (
	"context"
	"database/sql"
	"errors"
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
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/sandboxes"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M39 S5：闲置回收（docs/plan-m39.md 步骤 S5 的验收）。来源 orb 与验收沙箱都是真实的 orbdrt（S1 的路由），沙箱就是
// newEnv 的 dstOrb；orb 生命周期（唤醒、停机、删盘提交）与沙箱 provider 是记录调用的假实现。维护唤醒不起 agent、维护期内
// 发消息消息照常下发在 internal/threads 的 TestReclaim*。

const day = 24 * time.Hour

// fakeLife 实现 ReclaimOrbs：直接改 orbs 行的状态并记录调用；DeleteIf 在一个事务里跑删盘提交的复核，通过才进入 deleting。
// 唤醒时模拟 orbd 的 hello（同 orbs 收到 hello 时的落库：版本与「不支持工作区归档」标记），再停在 connecting。
type fakeLife struct {
	st *store.Store
	mu sync.Mutex
	// wakes / pauses 记录唤醒与停机的 orb（停机记 "<orb> <mode>"）。
	wakes, pauses []string
	// onWake 非 nil 时在唤醒之后调用（模拟维护期内的用户活动）。
	onWake func(orbID string)
	// Service 提供真实的写入口（BeginWrite / Writing / CloseWrites / OpenWrites），取消回收接到被测的归档服务。
	*orbs.Service
	// onDelete 非 nil 时在删盘提交之前调用（此时写入口已关上）。
	onDelete func()
	// outdated 为真时模拟 M39 之前镜像里的 orbd：hello 不声明 workspace-archive。
	outdated bool
}

func (f *fakeLife) setState(orbID, state string) {
	_, _ = f.st.DB.ExecContext(context.Background(), `UPDATE orbs SET state = ? WHERE id = ?`, state, orbID)
}

func (f *fakeLife) features() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outdated {
		return []string{orbs.FeatureFS}
	}
	return []string{orbs.FeatureFS, orbs.FeatureWorkspaceArchive}
}

// hello 模拟 orbd 连上后的 hello：orbs 在放行 hello 之前写 orbs 行（SetOrbHello）。
func (f *fakeLife) hello(orbID string) {
	v := "fake"
	_ = f.st.Q.SetOrbHello(context.Background(), db.SetOrbHelloParams{OrbdVersion: &v, AgentVersion: &v, ID: orbID,
		WorkspaceArchiveUnsupported: !slices.Contains(f.features(), orbs.FeatureWorkspaceArchive)})
}

func (f *fakeLife) setOutdated(v bool) {
	f.mu.Lock()
	f.outdated = v
	f.mu.Unlock()
}

func (f *fakeLife) Wake(_ context.Context, orbID string) error {
	f.mu.Lock()
	f.wakes = append(f.wakes, orbID)
	hook := f.onWake
	f.mu.Unlock()
	f.hello(orbID)
	f.setState(orbID, orbs.StateConnecting) // 归档行在：连上之后停在 connecting（internal/orbs/hold.go）
	if hook != nil {
		hook(orbID)
	}
	return nil
}

func (f *fakeLife) StopForArchive(_ context.Context, orbID string) error {
	f.mu.Lock()
	f.pauses = append(f.pauses, orbID+" stop")
	f.mu.Unlock()
	f.setState(orbID, orbs.StateStopped)
	return nil
}

// Resume 让搁置的 orb 进入 ready；归档还在进行时不该被调用。
func (f *fakeLife) Resume(orbID string) {
	if h, err := f.st.Q.OrbWorkspaceHold(context.Background(), orbID); err == nil && h == "" {
		f.setState(orbID, orbs.StateReady)
	}
}

var errDecline = errors.New("declined")

func (f *fakeLife) DeleteIf(ctx context.Context, orbID string, check func(q *db.Queries) (bool, error)) (bool, error) {
	if f.onDelete != nil {
		f.onDelete()
	}
	err := f.st.Tx(ctx, func(q *db.Queries) error {
		ok, err := check(q)
		if err == nil && !ok {
			return errDecline
		}
		return err
	})
	if errors.Is(err, errDecline) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f.setState(orbID, orbs.StateDeleting)
	return true, nil
}

func (f *fakeLife) HelloFeatures(string) ([]string, bool) { return f.features(), true }

func (f *fakeLife) calls() (wakes, pauses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.wakes...), append([]string(nil), f.pauses...)
}

// fakeProbes 实现 Probes：验收沙箱就是 orb（真实 orbd）。
type fakeProbes struct {
	orb       string
	mu        sync.Mutex
	available bool
	created   []string // 建验收沙箱时的 owner orb
	destroyed []string
}

func (p *fakeProbes) ProbeAvailable(context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.available, nil
}

func (p *fakeProbes) CreateProbe(_ context.Context, pp sandboxes.ProbeParams) (db.Sandbox, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.created = append(p.created, pp.OwnerOrbID)
	return db.Sandbox{ID: "sbx_probe", OrbID: p.orb, Purpose: sandboxes.PurposeRestoreCheck}, nil
}

func (p *fakeProbes) DestroyProbe(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.destroyed = append(p.destroyed, id)
	return nil
}

func (p *fakeProbes) counts() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.created), len(p.destroyed)
}

type reclaimEnv struct {
	*env
	ctx    context.Context
	life   *fakeLife
	probes *fakeProbes
	// lastMsg 是两个线程最后一条消息的时刻（8 天前）。
	lastMsg int64
}

// newReclaimEnv：srcOrb 停机、曾经 ready，两个工作线程最后一条消息在 8 天前；回收参数 7 天 / 提示 3 天 / 跟随线程。
func newReclaimEnv(t *testing.T) *reclaimEnv {
	t.Helper()
	e := &reclaimEnv{env: newEnv(t), ctx: context.Background()}
	e.life = &fakeLife{st: e.st, Service: orbs.New(orbs.Config{TokenKey: make([]byte, 32)}, e.st, jobs.New(e.st), nil, nil)}
	t.Cleanup(e.life.Close)
	e.life.SetReclaimCanceler(func(ctx context.Context, orbID string) { e.svc.AbortReclaim(ctx, orbID) })
	e.probes = &fakeProbes{orb: dstOrb, available: true}
	e.lastMsg = time.UnixMilli(e.now.Load()).Add(-8 * day).UnixMilli()
	for _, id := range testThreads {
		e.addThread(id, srcOrb)
	}
	e.exec(`UPDATE threads SET last_message_at = ? WHERE orb_id = ?`, e.lastMsg, srcOrb)
	e.exec(`UPDATE orbs SET state = 'stopped' WHERE id = ?`, srcOrb)
	require.NoError(t, e.st.Q.InsertOrbEvent(e.ctx, db.InsertOrbEventParams{OrbID: srcOrb, Ts: 1, FromState: "connecting", ToState: "ready", Detail: "{}"}))
	e.svc.EnableReclaim(e.life, e.probes)
	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * day), ReclaimNotice: config.Duration(3 * day)})
	return e
}

func (e *reclaimEnv) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(e.ctx, q, args...)
	require.NoError(e.t, err)
}

// held 报告 orb 是否因为正在保存工作区而搁置。
func (e *reclaimEnv) held(orbID string) bool {
	e.t.Helper()
	h, err := e.st.Q.OrbWorkspaceHold(e.ctx, orbID)
	require.NoError(e.t, err)
	return h == "source"
}

func (e *reclaimEnv) orbState(id string) string {
	e.t.Helper()
	o, err := e.st.Q.GetOrb(e.ctx, id)
	require.NoError(e.t, err)
	return o.State
}

// archives 返回 orb 的全部归档行（旧的在前）。
func (e *reclaimEnv) archives(orbID string) []db.WorkspaceArchive {
	e.t.Helper()
	var out []db.WorkspaceArchive
	for _, st := range []string{StateExporting, StateVerifying, StateReady, StateFailed, StateDeleted} {
		rows, err := e.st.Q.ListArchivesByState(e.ctx, st)
		require.NoError(e.t, err)
		for _, a := range rows {
			if a.OrbID == orbID {
				out = append(out, a)
			}
		}
	}
	return out
}

// only 断言 orb 只有一个归档并返回它。
func (e *reclaimEnv) only(orbID string) db.WorkspaceArchive {
	e.t.Helper()
	rows := e.archives(orbID)
	require.Len(e.t, rows, 1)
	return rows[0]
}

func (e *reclaimEnv) threadArchive(id string) *string {
	e.t.Helper()
	th, err := e.st.Q.GetThread(e.ctx, id)
	require.NoError(e.t, err)
	return th.WorkspaceArchiveID
}

// kept 断言回收失败后 orb 保留（没有进入删除）、线程没有挂上归档、目录里没有归档文件。
func (e *reclaimEnv) kept(orbID string) {
	e.t.Helper()
	assert.NotEqual(e.t, orbs.StateDeleting, e.orbState(orbID), "保留原 orb")
	for _, id := range testThreads {
		assert.Nil(e.t, e.threadArchive(id), "线程没有挂上归档")
	}
	assert.Empty(e.t, e.dirFiles(), "失败的归档不留文件")
}

func failCode(a db.WorkspaceArchive) string {
	if a.ErrorCode == nil {
		return ""
	}
	return *a.ErrorCode
}

func failMsg(a db.WorkspaceArchive) string {
	if a.Error == nil {
		return ""
	}
	return *a.Error
}

// 7 天无消息、无 agent 活动、已停机 → 回收：维护唤醒、导出、验收沙箱比对一致后删盘；线程挂上 ready 归档（跟随线程：
// 不设到期）。只「打开线程」（last_user_interaction_at 刚刷新）不推迟。
func TestReclaimHappyPath(t *testing.T) {
	e := newReclaimEnv(t)
	e.exec(`UPDATE orbs SET last_user_interaction_at = ? WHERE id = ?`, e.now.Load(), srcOrb)

	at, ok := e.svc.ReclaimAt(e.ctx, srcOrb)
	require.True(t, ok)
	assert.Equal(t, e.lastMsg+(7*day).Milliseconds(), at, "口径：线程最后活动 + reclaim_after，打开线程不算")
	n, err := e.svc.Reclaimable(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	wakes, pauses := e.life.calls()
	assert.Equal(t, []string{srcOrb}, wakes, "维护唤醒一次")
	assert.Empty(t, pauses)
	created, destroyed := e.probes.counts()
	assert.Equal(t, 1, created)
	assert.Equal(t, 1, destroyed, "验收沙箱用完即销毁")
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb), "删盘")

	a := e.only(srcOrb)
	assert.Equal(t, StateReady, a.State)
	assert.Equal(t, PurposeReclaim, a.Purpose)
	assert.NotNil(t, a.ReadyAt)
	assert.Nil(t, a.ExpiresAt, "archive_retention = 0：跟随线程")
	for _, id := range testThreads {
		assert.Equal(t, &a.ID, e.threadArchive(id), "线程指向 ready 归档")
	}
	assert.Equal(t, []string{a.ID + ".oss"}, e.dirFiles())
	_, ok = e.svc.ReclaimAt(e.ctx, srcOrb)
	assert.False(t, ok, "删除中的 orb 不再有回收时刻")
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "没有别的候选")
}

// reclaim_after = 0 从不回收；未到期不回收；提示条时刻 = 回收时刻 − reclaim_notice（0 时不给）。
func TestReclaimNotDue(t *testing.T) {
	e := newReclaimEnv(t)
	e.svc.SetWorkspace(config.Workspace{})
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx))
	_, ok := e.svc.ReclaimAt(e.ctx, srcOrb)
	assert.False(t, ok)
	n, err := e.svc.Reclaimable(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n)

	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(9 * day), ReclaimNotice: config.Duration(3 * day)})
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "最后消息 8 天前，9 天才到期")
	v := apigen.Orb{ID: srcOrb}
	e.svc.ApplyReclaim(e.ctx, &v)
	require.NotNil(t, v.ReclaimAt)
	require.NotNil(t, v.ReclaimNoticeAt)
	assert.Equal(t, e.lastMsg+(9*day).Milliseconds(), *v.ReclaimAt)
	assert.Equal(t, *v.ReclaimAt-(3*day).Milliseconds(), *v.ReclaimNoticeAt)

	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(9 * day)})
	v = apigen.Orb{ID: srcOrb}
	e.svc.ApplyReclaim(e.ctx, &v)
	assert.NotNil(t, v.ReclaimAt)
	assert.Nil(t, v.ReclaimNoticeAt, "reclaim_notice = 0 不提示")

	// agent 活动同样推迟
	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * day)})
	e.exec(`UPDATE orbs SET last_agent_activity_at = ? WHERE id = ?`, e.now.Load(), srcOrb)
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx))
	wakes, _ := e.life.calls()
	assert.Empty(t, wakes, "从不唤醒")
	assert.Empty(t, e.archives(srcOrb))
}

// 总量已满 → 不唤醒、不写归档，Usage 记一条没有归档 id 的 quota_exceeded；导出后超限 → 删归档、保留 orb 并回到停机。
func TestReclaimQuota(t *testing.T) {
	e := newReclaimEnv(t)
	e.exec(`INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, size_bytes, started_at)
		VALUES ('wsa_FULL', ?, 'prv_a', 'default', 'reclaim', 'ready', 100, 1)`, dstOrb)
	e.limit.Store(100)
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	wakes, _ := e.life.calls()
	assert.Empty(t, wakes, "总量已满：不唤醒")
	assert.Empty(t, e.archives(srcOrb))
	u, err := e.svc.Usage(e.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, u.LastFailures)
	assert.Equal(t, Failure{OrbID: srcOrb, Purpose: PurposeReclaim, Code: CodeQuotaExceeded, Error: u.LastFailures[0].Error, At: u.LastFailures[0].At}, u.LastFailures[0])
	assert.Equal(t, 1, u.Reclaimable)
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	u, err = e.svc.Usage(e.ctx)
	require.NoError(t, err)
	assert.Len(t, u.LastFailures, 1, "同一 orb 同一原因只留最新一条")

	// 余量不足以放下这次导出（>1 MiB）
	e.exec(`DELETE FROM workspace_archives WHERE id = 'wsa_FULL'`)
	e.limit.Store(64 << 10)
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	a := e.only(srcOrb)
	assert.Equal(t, StateFailed, a.State)
	assert.Equal(t, CodeQuotaExceeded, failCode(a))
	_, pauses := e.life.calls()
	assert.Equal(t, []string{srcOrb + " stop"}, pauses, "回到停机")
	assert.Equal(t, orbs.StateStopped, e.orbState(srcOrb))
	created, _ := e.probes.counts()
	assert.Zero(t, created, "没到验收")
	e.kept(srcOrb)
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "失败后在 RetryAfter 之内不再尝试")
}

// 没有沙箱 provider → no_sandbox，不唤醒。
func TestReclaimNoSandbox(t *testing.T) {
	e := newReclaimEnv(t)
	e.probes.available = false
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	wakes, _ := e.life.calls()
	assert.Empty(t, wakes)
	assert.Empty(t, e.archives(srcOrb))
	u, err := e.svc.Usage(e.ctx)
	require.NoError(t, err)
	require.Len(t, u.LastFailures, 1)
	assert.Equal(t, CodeNoSandbox, u.LastFailures[0].Code)
	assert.Empty(t, u.LastFailures[0].ArchiveID)
}

// 验收沙箱比对出一个字段不同 → 不删盘、orb 回到停机、error 记字段名；只改坏文件字节（git status 不变）→ tree 不同，
// error 为 inspect_mismatch:tree:<首个差异路径>。
func TestReclaimVerifyMismatch(t *testing.T) {
	e := newReclaimEnv(t)
	dstGit := filepath.Join(e.homes[dstOrb], "workspace", "repo", ".git")
	e.o.afterImport = func(orbID string) {
		if orbID != dstOrb {
			return
		}
		head, err := os.ReadFile(filepath.Join(dstGit, "refs", "heads", "feature"))
		require.NoError(t, err)
		writeFile(t, filepath.Join(dstGit, "refs", "heads", "extra"), string(head), 0o644)
	}
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	a := e.only(srcOrb)
	assert.Equal(t, StateFailed, a.State)
	assert.Equal(t, CodeVerifyFailed, failCode(a))
	assert.Equal(t, "inspect_mismatch:refs", failMsg(a), "记下不一致的字段")
	_, pauses := e.life.calls()
	assert.Equal(t, []string{srcOrb + " stop"}, pauses, "orb 回到停机")
	assert.Equal(t, orbs.StateStopped, e.orbState(srcOrb))
	_, destroyed := e.probes.counts()
	assert.Equal(t, 1, destroyed, "失败也销毁验收沙箱")
	e.kept(srcOrb)
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "失败后在 RetryAfter 之内不再尝试")

	// RetryAfter 之后再试：这次只改坏未跟踪文件的字节（同长度，git status 不变）
	e.now.Add((25 * time.Hour).Milliseconds())
	e.o.afterImport = func(orbID string) {
		p := filepath.Join(e.homes[dstOrb], "workspace", "repo", "u.txt")
		writeFile(t, p, strings.ToLower(marker)+"\n", 0o644)
	}
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	rows := e.archives(srcOrb)
	require.Len(t, rows, 2)
	for _, r := range rows {
		assert.Equal(t, StateFailed, r.State)
	}
	msgs := []string{failMsg(rows[0]), failMsg(rows[1])}
	assert.Contains(t, msgs, "inspect_mismatch:tree:u.txt")
	e.kept(srcOrb)
}

// 维护期内有人使用 orb：AbortReclaim（线程服务在命令 / 投递 / 唤醒入口调用）→ 回收取消、orb 不停机也不删除；
// 期间有新消息或 agent 活动（删盘提交的事务内复核）→ 不删盘。
func TestReclaimUserActivity(t *testing.T) {
	e := newReclaimEnv(t)
	assert.False(t, e.svc.AbortReclaim(e.ctx, srcOrb), "没有回收在跑")
	var aborted bool
	e.life.onWake = func(orbID string) {
		assert.True(t, e.held(orbID), "唤醒时维护标记已在")
		aborted = e.svc.AbortReclaim(e.ctx, orbID)
		assert.False(t, e.held(orbID), "取消返回时维护标记已撤")
	}
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.True(t, aborted)
	a := e.only(srcOrb)
	assert.Equal(t, StateFailed, a.State)
	assert.Equal(t, CodeUserActivity, failCode(a))
	_, pauses := e.life.calls()
	assert.Empty(t, pauses, "有人在用：不让它停机")
	assert.Equal(t, orbs.StateReady, e.orbState(srcOrb))
	created, _ := e.probes.counts()
	assert.Zero(t, created)
	e.kept(srcOrb)
	assert.False(t, e.svc.AbortReclaim(e.ctx, srcOrb), "回收已结束")

	// 导出、验收期间来了一条消息 / 一次 agent 活动：删盘提交的复核拒绝
	e.life.onWake = nil
	for i, bump := range []string{
		`UPDATE threads SET last_message_at = ? WHERE id = '` + testThreads[1] + `'`,
		`UPDATE orbs SET last_agent_activity_at = ? WHERE id = '` + srcOrb + `'`,
	} {
		e.exec(`UPDATE orbs SET state = 'stopped', last_agent_activity_at = NULL WHERE id = ?`, srcOrb)
		e.exec(`UPDATE threads SET last_message_at = ? WHERE orb_id = ?`, e.lastMsg, srcOrb)
		e.o.afterImport = func(string) { e.exec(bump, e.now.Load()+1000) }
		assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx), "case %d", i)
		rows := e.archives(srcOrb)
		last := rows[len(rows)-1]
		for _, r := range rows {
			if r.StartedAt > last.StartedAt {
				last = r
			}
		}
		assert.Equal(t, StateFailed, last.State, "case %d", i)
		assert.Equal(t, CodeUserActivity, failCode(last), "case %d", i)
		assert.NotEqual(t, orbs.StateDeleting, e.orbState(srcOrb), "case %d：不删盘", i)
		e.kept(srcOrb)
	}
}

// archive_retention = 0：删除一个线程归档仍在，删除最后一个线程后归档文件被删；= N 天：到期删文件并清空线程引用，
// 调整保留期按新值重算已有归档的到期时刻。
func TestReclaimRetention(t *testing.T) {
	e := newReclaimEnv(t)
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	a := e.only(srcOrb)
	require.Equal(t, StateReady, a.State)
	// 删盘后线程服务置空 orb_id（handleOrbEvent 的 deleted 分支）
	e.exec(`UPDATE threads SET orb_id = NULL WHERE orb_id = ?`, srcOrb)

	e.exec(`DELETE FROM threads WHERE id = ?`, testThreads[0])
	e.svc.ReleaseIfUnused(e.ctx, a.ID)
	got, err := e.svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateReady, got.State, "还有线程引用")
	assert.FileExists(t, e.svc.Path(a.ID))

	// 保留期：0 → 2 天，已有归档按新值重算；到期前不动，到期后释放并清空线程引用
	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * day), ArchiveRetention: config.Duration(2 * day)})
	e.svc.tick(e.ctx)
	got, err = e.svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	require.NotNil(t, got.ExpiresAt)
	assert.Equal(t, *got.ReadyAt+(2*day).Milliseconds(), *got.ExpiresAt)
	e.now.Add(day.Milliseconds())
	e.svc.tick(e.ctx)
	assert.FileExists(t, e.svc.Path(a.ID), "未到期")
	e.now.Add(day.Milliseconds())
	e.svc.tick(e.ctx)
	got, err = e.svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateDeleted, got.State)
	assert.NoFileExists(t, e.svc.Path(a.ID))
	assert.Nil(t, e.threadArchive(testThreads[1]), "到期后线程不再引用归档（只读、不能恢复）")
}

// 跟随线程：删除最后一个引用它的线程后归档被释放。
func TestReclaimFollowThreads(t *testing.T) {
	e := newReclaimEnv(t)
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	a := e.only(srcOrb)
	e.exec(`UPDATE threads SET orb_id = NULL WHERE orb_id = ?`, srcOrb)
	e.exec(`DELETE FROM threads WHERE id = ?`, testThreads[0])
	e.svc.ReleaseIfUnused(e.ctx, a.ID)
	assert.FileExists(t, e.svc.Path(a.ID))
	e.exec(`DELETE FROM threads WHERE id = ?`, testThreads[1])
	e.svc.ReleaseIfUnused(e.ctx, a.ID)
	got, err := e.svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateDeleted, got.State)
	assert.NoFileExists(t, e.svc.Path(a.ID))
}

// 排除集：runner、box、助手的电脑、协调 orb、沙箱、池 / 预构建 orb、从未 ready、有未结束的搬迁、有进行中的归档、
// 有非工作线程，逐个不被回收（不唤醒、不写归档）；撤掉之后同一台 orb 照常回收（对照）。
func TestReclaimExclusions(t *testing.T) {
	e := newReclaimEnv(t)
	for _, c := range []struct{ name, apply, undo string }{
		{"runner", `UPDATE orbs SET kind = 'runner' WHERE id = 'orb-src'`, `UPDATE orbs SET kind = 'orb' WHERE id = 'orb-src'`},
		{"box", `UPDATE orbs SET box = 1 WHERE id = 'orb-src'`, `UPDATE orbs SET box = 0 WHERE id = 'orb-src'`},
		{"computer", `UPDATE orbs SET computer = 1 WHERE id = 'orb-src'`, `UPDATE orbs SET computer = 0 WHERE id = 'orb-src'`},
		{"coordinator", `UPDATE orbs SET coordinator = 1 WHERE id = 'orb-src'`, `UPDATE orbs SET coordinator = 0 WHERE id = 'orb-src'`},
		{"sandbox", `UPDATE orbs SET sandbox_network = 'none' WHERE id = 'orb-src'`, `UPDATE orbs SET sandbox_network = NULL WHERE id = 'orb-src'`},
		{"pool", `UPDATE orbs SET pool_state = 'idle' WHERE id = 'orb-src'`, `UPDATE orbs SET pool_state = NULL WHERE id = 'orb-src'`},
		{"never ready", `UPDATE orb_events SET to_state = 'connecting' WHERE orb_id = 'orb-src'`, `UPDATE orb_events SET to_state = 'ready' WHERE orb_id = 'orb-src'`},
		{"swap", `INSERT INTO swap_ops (id, kind, stage, from_orb_id, target_provider, target_type, requested_by, created_at, updated_at)
			VALUES ('swp_x', 'snapshot', 'quiesce', 'orb-src', 'prv_a', 'default', 'owner', 1, 1)`, `DELETE FROM swap_ops WHERE id = 'swp_x'`},
		{"archiving", `INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, started_at)
			VALUES ('wsa_BUSY', 'orb-src', 'prv_a', 'default', 'transfer', 'exporting', 1)`, `DELETE FROM workspace_archives WHERE id = 'wsa_BUSY'`},
		{"non-work thread", `UPDATE threads SET kind = 'assistant' WHERE id = '` + testThreads[0] + `'`, `UPDATE threads SET kind = 'work' WHERE id = '` + testThreads[0] + `'`},
		{"no threads", `UPDATE threads SET orb_id = NULL WHERE orb_id = 'orb-src'`, `UPDATE threads SET orb_id = 'orb-src' WHERE id IN ('` + testThreads[0] + `', '` + testThreads[1] + `')`},
		{"not stopped", `UPDATE orbs SET state = 'frozen' WHERE id = 'orb-src'`, `UPDATE orbs SET state = 'stopped' WHERE id = 'orb-src'`},
	} {
		e.exec(c.apply)
		assert.Equal(t, "", e.svc.reclaimNext(e.ctx), c.name)
		_, ok := e.svc.ReclaimAt(e.ctx, srcOrb)
		if c.name != "not stopped" {
			assert.False(t, ok, "%s：没有回收时刻", c.name)
		} else {
			assert.True(t, ok, "冻结的 orb 照样显示提示条，只是还不回收")
		}
		e.exec(c.undo)
	}
	wakes, _ := e.life.calls()
	assert.Empty(t, wakes, "排除集一个也没唤醒")
	assert.Empty(t, e.archives(srcOrb))

	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx), "对照：撤掉排除之后照常回收")
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))
}

// 控制面在验收期间重启：verifying 的回收归档置 failed(export_interrupted)，orb 回到停机。
func TestReclaimRestartInterrupted(t *testing.T) {
	e := newReclaimEnv(t)
	a, err := e.svc.Begin(e.ctx, srcOrb, PurposeReclaim)
	require.NoError(t, err)
	_, err = e.svc.Write(e.ctx, a.ID, testThreads)
	require.NoError(t, err)
	e.exec(`UPDATE orbs SET state = 'ready' WHERE id = ?`, srcOrb)

	svc := e.newService()
	require.NoError(t, svc.Recover(e.ctx))
	svc.EnableReclaim(e.life, e.probes)
	svc.interrupted(e.ctx)
	got, err := svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, got.State)
	assert.Equal(t, CodeExportInterrupted, failCode(got))
	_, pauses := e.life.calls()
	assert.Equal(t, []string{srcOrb + " stop"}, pauses)
	assert.Empty(t, e.dirFiles())
}

// 维护标记不分用途：热换（transfer）的导出同样是维护中；AbortReclaim 不动它。
func TestReclaimTransferMaintenance(t *testing.T) {
	e := newReclaimEnv(t)
	a, err := e.svc.Begin(e.ctx, srcOrb, PurposeTransfer)
	require.NoError(t, err)
	assert.True(t, e.held(srcOrb))
	assert.False(t, e.svc.AbortReclaim(e.ctx, srcOrb))
	got, err := e.svc.Get(e.ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, StateExporting, got.State)
	require.NoError(t, e.svc.Release(e.ctx, a.ID))
	assert.False(t, e.held(srcOrb))
	_, err = e.st.Q.GetActiveArchiveByOrb(e.ctx, srcOrb)
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// M39 之前镜像建的 orb（hello 不含 workspace-archive）：维护唤醒后不等 WakeTimeout、立即以 orbd_outdated 失败并回到停机；
// 那次 hello 落了「不支持」标记，之后的扫描（退避已过）不再唤醒它，也没有回收时刻、不计入 reclaimable；某次 hello 声明了
// 特性（orbd 换成新版）→ 标记清除，重新成为候选并照常回收。
func TestReclaimOrbdOutdated(t *testing.T) {
	e := newReclaimEnv(t)
	e.svc.cfg.WakeTimeout = 20 * time.Second // 快速失败被去掉时测试在这里等满、以 export_failed 失败，而不是挂住
	e.life.setOutdated(true)
	start := time.Now()
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.Less(t, time.Since(start), 5*time.Second, "不等 WakeTimeout")
	a := e.only(srcOrb)
	assert.Equal(t, StateFailed, a.State)
	assert.Equal(t, CodeOrbdOutdated, failCode(a))
	assert.Contains(t, failMsg(a), orbs.FeatureWorkspaceArchive)
	wakes, pauses := e.life.calls()
	assert.Equal(t, []string{srcOrb}, wakes, "维护唤醒一次")
	assert.Equal(t, []string{srcOrb + " stop"}, pauses, "回到停机")
	assert.Equal(t, orbs.StateStopped, e.orbState(srcOrb))
	created, _ := e.probes.counts()
	assert.Zero(t, created, "没到验收")
	e.kept(srcOrb)
	u, err := e.svc.Usage(e.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, u.LastFailures)
	assert.Equal(t, a.ID, u.LastFailures[0].ArchiveID)
	assert.Equal(t, CodeOrbdOutdated, u.LastFailures[0].Code)
	assert.Zero(t, u.Reclaimable, "不支持的 orb 不算等待回收")

	// 退避已过：不再选它、不再唤醒；没有回收时刻（前端不显示到期提示条）
	e.now.Add((25 * time.Hour).Milliseconds())
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "退避已过也不再选它")
	wakes, _ = e.life.calls()
	assert.Len(t, wakes, 1, "不再维护唤醒")
	_, ok := e.svc.ReclaimAt(e.ctx, srcOrb)
	assert.False(t, ok)
	v := apigen.Orb{ID: srcOrb}
	e.svc.ApplyReclaim(e.ctx, &v)
	assert.Nil(t, v.ReclaimAt)
	assert.Nil(t, v.ReclaimNoticeAt)
	assert.Len(t, e.archives(srcOrb), 1, "没有新的归档行")

	// orbd 换成新版：之后某次 hello 声明了特性（例如用户唤醒时）→ 标记清除，停机后照常回收
	e.life.setOutdated(false)
	e.life.hello(srcOrb)
	_, ok = e.svc.ReclaimAt(e.ctx, srcOrb)
	assert.True(t, ok, "重新有回收时刻")
	n, err := e.svc.Reclaimable(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb), "回收成功")
}

// 升级后以旧 orbd 连上过的 orb：hello 时就记下了不支持，停机到期后从未被维护唤醒（不需要先失败一次）。
func TestReclaimOrbdOutdatedKnown(t *testing.T) {
	e := newReclaimEnv(t)
	e.life.setOutdated(true)
	e.life.hello(srcOrb)
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx))
	wakes, _ := e.life.calls()
	assert.Empty(t, wakes, "从未唤醒")
	assert.Empty(t, e.archives(srcOrb))
	n, err := e.svc.Reclaimable(e.ctx)
	require.NoError(t, err)
	assert.Zero(t, n)
	_, ok := e.svc.ReclaimAt(e.ctx, srcOrb)
	assert.False(t, ok)
}
