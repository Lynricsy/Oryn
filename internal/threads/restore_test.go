package threads_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// M39 S6 / S7：工作区恢复（kind = restore）与跨 provider 热换（kind = transfer）在 threadstest harness 上的端到端测试——
// 真实 link、真实 fakeomp、真实 wsarchive 服务（加密落盘），orbd 的 /workspace/* 由 harness 替身实现（threadstest/harness_ws.go）。

// profStub 按 ResolveForNewOrb 的语义解析并记录入参：explicit == nil → 项目默认 Profile P（bpf_P）；否则原样。
type profStub struct {
	mu    sync.Mutex
	calls []*string
	modes []apigen.BrowserProfileMode
}

const defaultProfile = "bpf_P"

func (p *profStub) ResolveForNewOrb(_ context.Context, explicit *string, _ string, mode apigen.BrowserProfileMode) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls, p.modes = append(p.calls, explicit), append(p.modes, mode)
	if explicit == nil {
		return defaultProfile, nil
	}
	return *explicit, nil
}

// defaults 返回走了项目默认分支（explicit == nil）的次数。
func (p *profStub) defaults() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.calls {
		if c == nil {
			n++
		}
	}
	return n
}

// frameSink 记录推给线程的实时帧（notice）与 index.patch 推送的线程视图。
type frameSink struct {
	threads.NopSink
	mu     sync.Mutex
	frames map[string][]string
	pushes map[string][]apigen.Thread
}

func (f *frameSink) IndexUpsert(th apigen.Thread) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pushes == nil {
		f.pushes = map[string][]apigen.Thread{}
	}
	f.pushes[th.ID] = append(f.pushes[th.ID], th)
}

// pushCount 返回线程 id 至今的推送次数。
func (f *frameSink) pushCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pushes[id])
}

// pushedSince 报告第 from 次之后是否有满足 cond 的推送。
func (f *frameSink) pushedSince(id string, from int, cond func(apigen.Thread) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, th := range f.pushes[id][min(from, len(f.pushes[id])):] {
		if cond(th) {
			return true
		}
	}
	return false
}

func (f *frameSink) Frame(id string, frame json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.frames == nil {
		f.frames = map[string][]string{}
	}
	f.frames[id] = append(f.frames[id], string(frame))
}

func (f *frameSink) has(id, text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.frames[id] {
		if strings.Contains(s, text) {
			return true
		}
	}
	return false
}

// deskHandOver 在一个事务里按 desktop.HandOver 的库内效果移交桌面状态（Profile 绑定原模式、from 清为不用、proxy_override
// 原样复制），再执行 inTx；真实的租约与装载由 internal/desktop 的 TestHandOver 覆盖。
type deskHandOver struct {
	e     *swapEnv
	mu    sync.Mutex
	calls []string
}

func (d *deskHandOver) HandOver(ctx context.Context, from, to string, inTx func(q *db.Queries) error) error {
	d.mu.Lock()
	d.calls = append(d.calls, from+">"+to)
	d.mu.Unlock()
	return d.e.st.Tx(ctx, func(q *db.Queries) error {
		dk, err := q.GetOrbDesktop(ctx, db.GetOrbDesktopParams{OrbID: from, Screen: "main"})
		if err == nil {
			now := time.Now().UnixMilli()
			if dk.ProfileID != nil {
				mode := apigen.BrowserProfileModeExclusive
				if dk.ProfileMode == string(apigen.BrowserProfileModeReadonly) {
					mode = apigen.BrowserProfileModeReadonly
				}
				if err := q.UpsertOrbDesktopProfile(ctx, orbs.ProfileBinding(to, *dk.ProfileID, mode, now)); err != nil {
					return err
				}
				if err := q.UpsertOrbDesktopProfile(ctx, orbs.ProfileBinding(from, "", "", now)); err != nil {
					return err
				}
			}
			if dk.ProxyOverride != nil {
				if err := q.SetOrbDesktopProxyOverride(ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: to, ProxyOverride: dk.ProxyOverride, Now: now, Screen: "main"}); err != nil {
					return err
				}
			}
		}
		return inTx(q)
	})
}

func (d *deskHandOver) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

type wsEnv struct {
	*swapEnv
	wa    *wsarchive.Service
	prof  *profStub
	sink  *frameSink
	limit *atomic.Int64
	desk  *deskHandOver
	// other 是第二个 provider（跨 provider 热换的目标）。
	other string
}

// newWSEnv 建一个装配了真实 wsarchive 服务（同时是回收钩子，同服务器装配）、记录 Profile 解析与 notice 的环境，
// 另加第二个 provider「other」。
func newWSEnv(t *testing.T) *wsEnv {
	t.Helper()
	e := newSwapEnv(t, nil)
	dir := t.TempDir()
	box, err := secrets.LoadOrCreate(dir)
	require.NoError(t, err)
	limit := &atomic.Int64{}
	wa, err := wsarchive.New(wsarchive.Config{Dir: filepath.Join(dir, wsarchive.DirName), Box: box, MaxTotalBytes: limit.Load}, e.st, e.o)
	require.NoError(t, err)
	require.NoError(t, wa.Recover(e.ctx))
	w := &wsEnv{swapEnv: e, wa: wa, prof: &profStub{}, sink: &frameSink{}, limit: limit, other: ids.New("prov")}
	w.desk = &deskHandOver{e: e}
	require.NoError(t, e.st.Q.CreateProvider(e.ctx, db.CreateProviderParams{ID: w.other, Name: "other", TokenHash: ids.Hash("opv_other"), CreatedAt: 1}))
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE providers SET orb_types = ?`, swapTypes)
	require.NoError(t, err)
	e.s.Close()
	e.wsa, e.profiles, e.hand, e.reclaimer = wa, w.prof, w.desk, wa
	w.start()
	return w
}

func (w *wsEnv) start() {
	w.swapEnv.start()
	w.s.SetSink(w.sink)
}

// restart 模拟控制面重启（同 swapEnv.restart，保留 notice 记录）。
func (w *wsEnv) restart() {
	w.s.Close()
	w.o.Rebind()
	w.start()
}

// reclaim 按 S5 的删盘事务模拟一次闲置回收：导出 orb 上全部线程的工作区（reclaim → verifying）、标 ready、挂到线程上，
// 然后删除 orb（handleOrbEvent 置空线程的 orb_id）。返回归档 id。
func (w *wsEnv) reclaim(orbID string) string {
	w.t.Helper()
	rows, err := w.st.Q.ListThreadsByOrb(w.ctx, &orbID)
	require.NoError(w.t, err)
	var tids []string
	for _, r := range rows {
		tids = append(tids, r.ID)
	}
	a, err := w.wa.Begin(w.ctx, orbID, wsarchive.PurposeReclaim)
	require.NoError(w.t, err)
	a, err = w.wa.Write(w.ctx, a.ID, tids)
	require.NoError(w.t, err)
	require.Equal(w.t, wsarchive.StateVerifying, a.State)
	require.NoError(w.t, w.st.Tx(w.ctx, func(q *db.Queries) error {
		if _, err := q.MarkWorkspaceArchiveReady(w.ctx, db.MarkWorkspaceArchiveReadyParams{Now: time.Now().UnixMilli(), ID: a.ID}); err != nil {
			return err
		}
		_, err := q.AttachArchiveToOrbThreads(w.ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: a.ID, OrbID: orbID})
		return err
	}))
	require.NoError(w.t, w.o.Delete(w.ctx, orbID))
	require.Eventually(w.t, func() bool {
		for _, id := range tids {
			if r, err := w.st.Q.GetThread(w.ctx, id); err != nil || r.OrbID != nil {
				return false
			}
		}
		return true
	}, 10*time.Second, 10*time.Millisecond, "threads still bound to the reclaimed orb")
	return a.ID
}

func (w *wsEnv) archive(id string) db.WorkspaceArchive {
	w.t.Helper()
	a, err := w.wa.Get(w.ctx, id)
	require.NoError(w.t, err)
	return a
}

// restoreOp 等归档上出现一次恢复并返回它。
func (w *wsEnv) restoreOp(archiveID string, cond func(db.SwapOp) bool) db.SwapOp {
	w.t.Helper()
	var op db.SwapOp
	require.Eventually(w.t, func() bool {
		var err error
		op, err = w.st.Q.GetLatestSwapOpByArchive(w.ctx, archiveID)
		return err == nil && op.Kind == threads.SwapKindRestore && cond(op)
	}, 15*time.Second, 10*time.Millisecond, "restore of %s (stage %s)", archiveID, op.Stage)
	return op
}

func (w *wsEnv) view(id string) apigen.Thread {
	w.t.Helper()
	th, err := w.s.Get(w.ctx, id)
	require.NoError(w.t, err)
	return th
}

// newThread 建一个线程（orbID 为空时新建 orb，显式不用浏览器 Profile：来源 orb 没有 Profile 绑定），等首个回合结束。
func (w *wsEnv) newThread(orbID string) string {
	w.t.Helper()
	none := ""
	th, err := w.s.Create(w.ctx, threads.CreateParams{Prompt: "hello", OrbID: orbID, BrowserProfileID: &none})
	require.NoError(w.t, err)
	w.waitText(th.ID, "hello")
	w.waitIdle(th.ID)
	return th.ID
}

// userMessages 数线程转录里文本含 text 的 user 消息条目。
func (w *wsEnv) userMessages(id, text string) int {
	w.t.Helper()
	var n int
	require.NoError(w.t, w.st.DB.QueryRowContext(w.ctx, `SELECT COUNT(*) FROM entries WHERE thread_id = ? AND type = 'message'
		AND json_extract(payload, '$.message.role') = 'user' AND CAST(payload AS TEXT) LIKE ?`, id, "%"+text+"%").Scan(&n))
	return n
}

// deliveredOnce 等消息入库，再稍等确认没有第二次下发。
func (w *wsEnv) deliveredOnce(id, text string) {
	w.t.Helper()
	w.waitText(id, text)
	w.waitIdle(id)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(w.t, 1, w.userMessages(id, text), "message %q delivered exactly once", text)
}

func (w *wsEnv) creates(opID string) []threads.OrbCreate {
	var out []threads.OrbCreate
	for _, c := range w.o.Creates() {
		if c.SwapOp == opID {
			out = append(out, c)
		}
	}
	return out
}

func (w *wsEnv) held(id string) bool {
	w.t.Helper()
	r, err := w.st.Q.GetThread(w.ctx, id)
	require.NoError(w.t, err)
	return strings.Contains(string(r.StartupFrames), `"orynHeld":true`)
}

func (w *wsEnv) desktop(orbID string) (db.OrbDesktop, bool) {
	w.t.Helper()
	d, err := w.st.Q.GetOrbDesktop(w.ctx, db.GetOrbDesktopParams{OrbID: orbID, Screen: "main"})
	if errors.Is(err, sql.ErrNoRows) {
		return d, false
	}
	require.NoError(w.t, err)
	return d, true
}

func (w *wsEnv) addProfile(id string) {
	w.t.Helper()
	require.NoError(w.t, w.st.Q.CreateBrowserProfile(w.ctx, db.CreateBrowserProfileParams{ID: id, Name: id, Now: 1}))
}

func (w *wsEnv) addProxy(id string) {
	w.t.Helper()
	require.NoError(w.t, w.st.Q.CreateBrowserProxy(w.ctx, db.CreateBrowserProxyParams{ID: id, Name: id, Scheme: "http", Host: "proxy.invalid", Port: 8080, Now: 1}))
}

// bindDesktop 让 orb 绑定 Profile（mode）并设出口覆盖。
func (w *wsEnv) bindDesktop(orbID, profile string, mode apigen.BrowserProfileMode, override string) {
	w.t.Helper()
	require.NoError(w.t, w.st.Q.UpsertOrbDesktopProfile(w.ctx, orbs.ProfileBinding(orbID, profile, mode, 1)))
	require.NoError(w.t, w.st.Q.SetOrbDesktopProxyOverride(w.ctx, db.SetOrbDesktopProxyOverrideParams{OrbID: orbID, ProxyOverride: &override, Now: 1, Screen: "main"}))
}

// markUntrusted 把 orb 改成不可信、全自动、Agent 身份（M38 令牌线程的 orb）。
func (w *wsEnv) markUntrusted(orbID string) {
	w.t.Helper()
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE orbs SET untrusted = 1, automation = 1, github_identity = 'agent' WHERE id = ?`, orbID)
	require.NoError(w.t, err)
}

// ---- S6 恢复 ----

// 对已回收的线程发消息：已受理、消息进 startup_frames（暂持）；恢复中线程报 provisioning、Thread.workspace = restoring，
// 非消息命令回 workspace_restoring；完成后消息恰好下发一次，同一 orb 的另一个线程（已归档）挂到同一台新 orb，
// 新 orb 沿用身份与标记，归档被释放（文件删除、行 deleted），Thread.workspace 不再给出。
func TestRestoreMessage(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	require.NoError(t, w.s.Archive(w.ctx, b))
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE orbs SET automation = 1, github_identity = 'agent' WHERE id = ?`, x)
	require.NoError(t, err)
	keptCopies(t, w.st, x)
	arc := w.reclaim(x)

	th := w.view(a)
	require.NotNil(t, th.Workspace)
	assert.Equal(t, apigen.ThreadWorkspaceSaved, th.Workspace.State)
	assert.Equal(t, arc, th.Workspace.ArchiveID)
	assert.Positive(t, th.Workspace.SizeBytes)
	assert.Nil(t, th.OrbID)

	w.o.Hold(true)
	w.prompt(a, "after restore")
	assert.True(t, w.held(a), "消息暂持在 startup_frames")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.ToOrbID != nil })
	assert.Equal(t, x, *op.FromOrbID)
	require.Eventually(t, func() bool {
		th := w.view(a)
		return th.State == apigen.ThreadStateProvisioning && th.Workspace != nil && th.Workspace.State == apigen.ThreadWorkspaceRestoring
	}, 5*time.Second, 10*time.Millisecond, "恢复中：provisioning + restoring")
	f, _ := json.Marshal(map[string]string{"type": "bash", "command": "ls"})
	assert.Equal(t, threads.CodeWorkspaceRestoring, errCodeOf(w.s.Command(w.ctx, a, f, nil)))
	tids, err := w.st.Q.ListSwapOpThreads(w.ctx, op.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a, b}, tids, "以 orb 为单位：已归档的线程也一起恢复")

	y := *op.ToOrbID
	w.o.Release(y)
	done := w.waitFinished(op.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, y, w.orbOf(a))
	assert.Equal(t, y, w.orbOf(b), "同一 orb 的另一个线程挂到同一台新 orb")
	assert.Equal(t, []string{"gone"}, keptOn(t, w.st, y), "早就不在盘上的仓库不在备份里，留存跟着线程走")
	w.deliveredOnce(a, "after restore")
	assert.False(t, w.held(a))
	th = w.view(a)
	assert.Nil(t, th.Workspace)
	assert.Equal(t, apigen.ThreadStateIdle, th.State)

	ga := w.archive(arc)
	assert.Equal(t, wsarchive.StateDeleted, ga.State)
	assert.NoFileExists(t, w.wa.Path(arc))
	cs := w.creates(op.ID)
	require.Len(t, cs, 1)
	assert.Equal(t, "agent", cs[0].GithubIdentity, "契约 10：沿用来源 orb 的 GitHub 身份")
	assert.True(t, cs[0].Automation)
	assert.False(t, cs[0].Untrusted)
	assert.Equal(t, []string{y}, w.o.Imports())
	n, err := w.st.Q.CountThreadsByArchive(w.ctx, arc)
	require.NoError(t, err)
	assert.Zero(t, n)
}

// 升级之前保存的旧格式备份：照常恢复；恢复前后都标明当时只存了工作区，恢复时另推一条说明。完整的备份没有这些。
func TestRestoreOldFormat(t *testing.T) {
	for _, old := range []bool{true, false} {
		t.Run(fmt.Sprintf("old=%v", old), func(t *testing.T) {
			w := newWSEnv(t)
			a := w.newThread("")
			arc := w.reclaim(w.orbOf(a))
			if old {
				_, err := w.st.DB.ExecContext(w.ctx, `UPDATE workspace_archives SET manifest = json_set(CAST(manifest AS TEXT), '$.version', 1) WHERE id = ?`, arc)
				require.NoError(t, err)
			}
			assert.Equal(t, old, w.view(a).Workspace.WorkspaceOnly != nil)
			w.prompt(a, "after restore")
			op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
			require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
			w.deliveredOnce(a, "after restore")
			v := apigen.Orb{ID: *op.ToOrbID}
			w.wa.ApplyReclaim(w.ctx, &v)
			assert.Equal(t, old, v.RestoredWorkspaceOnly != nil)
			assert.Equal(t, old, w.sink.has(a, "saved by an older version"))
		})
	}
}

// 备份里没有的会话图片：控制面有副本的在 agent 启动之前补回；补不回的只在引用它的线程里说明。
func TestRestoreRefillsImages(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	png := []byte("\x89PNG\r\n\x1a\nimage")
	have, gone := fmt.Sprintf("%x", sha256.Sum256(png)), strings.Repeat("0", 64)
	require.NoError(t, os.MkdirAll(filepath.Dir(w.s.BlobPath(have)), 0o700))
	require.NoError(t, os.WriteFile(w.s.BlobPath(have), png, 0o600))
	require.NoError(t, w.st.Q.InsertBlob(w.ctx, db.InsertBlobParams{Sha256: have, Size: int64(len(png)), Mime: "image/png", CreatedAt: 1}))
	arc := w.reclaim(x)
	w.o.MissingBlobs(map[string][]string{a: {have}, b: {gone, have}})
	started, release := w.o.GateCall("agent.start")
	release = sync.OnceFunc(release)
	defer release()
	w.prompt(a, "after restore")
	select {
	case <-started:
	case <-time.After(20 * time.Second):
		t.Fatal("没有启动 agent")
	}
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.ToOrbID != nil })
	got, err := os.ReadFile(filepath.Join(w.o.Home(*op.ToOrbID), ".omp", "agent", "blobs", have))
	require.NoError(t, err, "agent 启动时图片已在")
	assert.Equal(t, png, got)
	assert.False(t, w.sink.has(a, "could not be restored"))
	assert.True(t, w.sink.has(b, "could not be restored (1)"))
	release()
	w.deliveredOnce(a, "after restore")
}

// 恢复中重启控制面（create_orb、probe 两处）：续作到 done，只建一台目标 orb，消息不丢不重。
func TestRestoreRestartResumes(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	arc := w.reclaim(x)

	w.o.Hold(true)
	w.prompt(a, "survives restarts")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.ToOrbID != nil })
	y := *op.ToOrbID
	w.restart()
	w.o.Hold(false)
	arrived, release := w.o.GateCall(string(apigen.MethodSwapProbe))
	w.o.Release(y)
	select {
	case <-arrived:
	case <-time.After(15 * time.Second):
		t.Fatal("swap.probe never arrived")
	}
	assert.Equal(t, threads.SwapStageProbe, w.op(op.ID).Stage)
	w.restart()
	release()
	done := w.waitFinished(op.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Len(t, w.creates(op.ID), 1, "重启后沿用已建的目标，不建第二台")
	assert.Equal(t, y, w.orbOf(a))
	w.deliveredOnce(a, "survives restarts")
}

// 导入失败 / 探测失败：目标 orb 被删、归档仍 ready、线程 error（restore_failed:）且 Thread.workspace = restore_failed，
// 暂持的消息留着；POST …/workspace/restore 或再发一条消息重试成功，消息各下发一次。
func TestRestoreFailures(t *testing.T) {
	t.Run("import", func(t *testing.T) {
		w := newWSEnv(t)
		a := w.newThread("")
		arc := w.reclaim(w.orbOf(a))
		w.o.FailImport(errors.New("disk full"))
		w.prompt(a, "waits for the retry")
		op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
		w.restoreFailed(a, arc, op, threads.SwapFailImport)

		w.o.FailImport(nil)
		v, err := w.s.RestoreWorkspace(w.ctx, a, "owner")
		require.NoError(t, err)
		assert.Equal(t, threads.SwapKindRestore, v.Kind)
		assert.Equal(t, arc, v.ArchiveID)
		done := w.waitFinished(v.ID)
		require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
		w.deliveredOnce(a, "waits for the retry")
		assert.Nil(t, w.view(a).Error)
	})
	t.Run("probe", func(t *testing.T) {
		w := newWSEnv(t)
		a := w.newThread("")
		arc := w.reclaim(w.orbOf(a))
		w.o.FailSwapProbe(a, "session_mismatch")
		w.prompt(a, "first message")
		op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
		w.restoreFailed(a, arc, op, threads.SwapFailProbe)

		w.o.FailSwapProbe(a, "")
		// 两条暂持的消息一起放出：第二条以 followUp 排在第一条的回合之后（同输入框发送的形态）
		f, _ := json.Marshal(map[string]string{"type": "prompt", "message": "second message", "streamingBehavior": "followUp"})
		require.NoError(t, w.s.Command(w.ctx, a, f, nil))
		again := w.restoreOp(arc, func(o db.SwapOp) bool { return o.ID != op.ID && o.FinishedAt != nil })
		require.Equal(t, threads.SwapStageDone, again.Stage, "error: %v", again.Error)
		w.deliveredOnce(a, "first message")
		w.deliveredOnce(a, "second message")
	})
}

// 恢复回到归档原来的 provider（不是默认的那个）。
func TestRestoreKeepsProvider(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	moved := w.waitFinished(w.transfer(w.orbOf(a)).ID)
	require.Equal(t, threads.SwapStageDone, moved.Stage, "error: %v", moved.Error)
	arc := w.reclaim(w.orbOf(a))
	w.prompt(a, "back to the same provider")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	assert.Equal(t, w.other, w.orb(w.orbOf(a)).ProviderID)
	w.deliveredOnce(a, "back to the same provider")
}

// 原来的 provider 已停用、也没有别的可用：失败码 no_provider，备份与消息都留着；provider 可用后重试即恢复。
func TestRestoreProviderUnavailable(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	arc := w.reclaim(w.orbOf(a))
	setDisabled := func(at any) {
		_, err := w.st.DB.ExecContext(w.ctx, `UPDATE providers SET disabled_at = ?`, at)
		require.NoError(t, err)
	}
	setDisabled(1)
	w.prompt(a, "waits for a provider")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	w.restoreFailed(a, arc, op, threads.SwapFailNoProvider)

	setDisabled(nil)
	v, err := w.s.RestoreWorkspace(w.ctx, a, "owner")
	require.NoError(t, err)
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	w.deliveredOnce(a, "waits for a provider")
}

// restoreFailed 断言一次失败的恢复：目标 orb 被删、归档仍 ready 且文件在、线程 error 且原因带 restore_failed、
// Thread.workspace = restore_failed（带原因码）、暂持的消息还在。
func (w *wsEnv) restoreFailed(thread, archiveID string, op db.SwapOp, code string) {
	w.t.Helper()
	require.Equal(w.t, threads.SwapStageFailed, op.Stage)
	require.NotNil(w.t, op.ErrorCode)
	assert.Equal(w.t, code, *op.ErrorCode)
	if op.ToOrbID != nil {
		assert.Contains(w.t, w.o.Deletes(), *op.ToOrbID, "目标 orb 被删")
	}
	ga := w.archive(archiveID)
	assert.Equal(w.t, wsarchive.StateReady, ga.State, "失败保留归档")
	assert.FileExists(w.t, w.wa.Path(archiveID))
	var th apigen.Thread
	require.Eventually(w.t, func() bool {
		th = w.view(thread)
		return th.State == apigen.ThreadStateError
	}, 5*time.Second, 10*time.Millisecond)
	require.NotNil(w.t, th.Error)
	assert.True(w.t, strings.HasPrefix(th.Error.Reason, threads.RestoreFailedPrefix+": "+code), "reason %q", th.Error.Reason)
	require.NotNil(w.t, th.Workspace)
	assert.Equal(w.t, apigen.ThreadWorkspaceRestoreFailed, th.Workspace.State)
	require.NotNil(w.t, th.Workspace.ErrorCode)
	assert.Equal(w.t, code, *th.Workspace.ErrorCode)
	assert.Nil(w.t, th.OrbID)
	assert.True(w.t, w.held(thread), "暂持的消息留在 startup_frames")
}

type windowArchives struct {
	threads.WorkspaceArchives
	err error
}

func (a windowArchives) Get(context.Context, string) (db.WorkspaceArchive, error) {
	return db.WorkspaceArchive{State: "writing"}, a.err
}

func TestRestoreDeleteWindowKeepsUnconfirmedMessages(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{{"查询失败", errors.New("read failed")}, {"还没就绪", nil}} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWSEnv(t)
			w.wsa = windowArchives{w.wa, tc.err}
			w.restart()
			id := w.newThread("")
			w.deleteWindow(w.orbOf(id), id)
			w.prompt(id, "暂存这句")
			assert.True(t, w.held(id))
		})
	}
}

func TestBrokenArchiveRejectsBeforeRestore(t *testing.T) {
	w := newWSEnv(t)
	id := w.newThread("")
	arc := w.reclaim(w.orbOf(id))
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE workspace_archives SET manifest = CAST('{"version":' AS BLOB) WHERE id = ?`, arc)
	require.NoError(t, err)
	before := w.archive(arc)
	file, err := os.ReadFile(w.wa.Path(arc))
	require.NoError(t, err)
	check := func(err error) {
		t.Helper()
		require.Equal(t, "workspace_archive_corrupt", errCodeOf(err))
		assert.NotContains(t, err.Error(), "JSON")
		assert.NotContains(t, err.Error(), arc)
	}

	saved, err := w.s.PutComposerDraft(w.ctx, id, threads.ComposerDraftInput{Text: "接着做", Device: "web"})
	require.NoError(t, err)
	frame, err := json.Marshal(map[string]any{"type": "prompt", "message": "接着做", "orynKey": "test_archived",
		"orynDraft": map[string]any{"rev": saved.Draft.Rev, "device": "web"}})
	require.NoError(t, err)
	check(w.s.Command(w.ctx, id, frame, nil))
	draft, err := w.s.GetComposerDraft(w.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "接着做", draft.Text)

	for _, m := range []threads.AutoMessage{{Text: "预约", Tag: "run"}, {Text: "派发", Peer: "peer", Key: "dispatch_test"}} {
		_, err := w.s.Deliver(w.ctx, id, m, nil)
		check(err)
		assert.Contains(t, err.Error(), "retry")
	}
	_, err = w.s.RestoreWorkspace(w.ctx, id, "owner")
	check(err)
	check(w.s.Wake(w.ctx, id))
	_, err = w.st.Q.GetLatestSwapOpByArchive(w.ctx, arc)
	require.ErrorIs(t, err, sql.ErrNoRows)
	assert.False(t, w.held(id))
	assert.Equal(t, before, w.archive(arc))
	after, err := os.ReadFile(w.wa.Path(arc))
	require.NoError(t, err)
	assert.Equal(t, file, after)
}

// 不触发恢复的入口与无备份的线程：Fork / 非消息命令 → workspace_saved；归档已过期（释放）→ 发消息、唤醒、
// POST …/workspace/restore 都是 no_orb；线程有 orb 时 POST …/workspace/restore → conflict。
func TestRestoreNoOrbCases(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	other := w.newThread("")
	arc := w.reclaim(w.orbOf(a))

	_, err := w.s.Fork(w.ctx, a, nil, "")
	assert.Equal(t, threads.CodeWorkspaceSaved, errCodeOf(err))
	f, _ := json.Marshal(map[string]string{"type": "bash", "command": "ls"})
	assert.Equal(t, threads.CodeWorkspaceSaved, errCodeOf(w.s.Command(w.ctx, a, f, nil)))
	_, err = w.s.RestoreWorkspace(w.ctx, other, "owner")
	assert.Equal(t, "conflict", errCodeOf(err))

	require.NoError(t, w.wa.Release(w.ctx, arc))
	p, _ := json.Marshal(map[string]string{"type": "prompt", "message": "too late"})
	assert.Equal(t, "no_orb", errCodeOf(w.s.Command(w.ctx, a, p, nil)))
	assert.Equal(t, "no_orb", errCodeOf(w.s.Wake(w.ctx, a)))
	_, err = w.s.RestoreWorkspace(w.ctx, a, "owner")
	assert.Equal(t, "no_orb", errCodeOf(err))
	assert.Nil(t, w.view(a).Workspace)
	assert.Empty(t, w.o.Imports())
}

// 恢复期间删除其中一个线程：CAS 行数与同事务重读的计数一起变小，恢复成功。
func TestRestoreThreadDeletedDuringRestore(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	arc := w.reclaim(x)
	arrived, release := w.o.GateCall(string(apigen.MethodSwapProbe))
	w.prompt(a, "one left")
	select {
	case <-arrived:
	case <-time.After(15 * time.Second):
		t.Fatal("swap.probe never arrived")
	}
	require.NoError(t, w.s.Delete(w.ctx, b))
	release()
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	assert.Equal(t, *op.ToOrbID, w.orbOf(a))
	w.deliveredOnce(a, "one left")
}

// CAS 行数校验：挂在归档上的线程里有一个已经绑定了 orb（不在 orb_id 为空的那批里）→ 改绑行数与计数不符，恢复失败
// （threads_changed），归档保留、目标 orb 被删。
func TestRestoreRebindCASMismatch(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	c := w.newThread("")
	arc := w.reclaim(w.orbOf(a))
	_, err := w.st.DB.ExecContext(w.ctx, `UPDATE threads SET workspace_archive_id = ? WHERE id = ?`, arc, c)
	require.NoError(t, err)
	w.prompt(a, "stays held")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	w.restoreFailed(a, arc, op, threads.SwapFailThreadsChanged)
	assert.NotEqual(t, *op.ToOrbID, w.orbOf(c), "已绑定的线程没被改绑")
}

// 桌面状态不重新继承（共享契约 8、10、11）：项目默认 Profile 是 P（profStub 对 explicit == nil 返回 P）。
func TestRestoreDesktopState(t *testing.T) {
	restoreOf := func(w *wsEnv, a, arc string) db.SwapOp {
		w.prompt(a, "restore me")
		op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
		return op
	}
	t.Run("a_explicit_none", func(t *testing.T) {
		w := newWSEnv(t)
		a := w.newThread("")
		arc := w.reclaim(w.orbOf(a))
		op := restoreOf(w, a, arc)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		d, ok := w.desktop(*op.ToOrbID)
		assert.True(t, !ok || d.ProfileID == nil, "新 orb 无 Profile")
		assert.Zero(t, w.prof.defaults(), "没有走 ResolveForNewOrb 的项目默认分支")
		assert.Empty(t, w.creates(op.ID)[0].BrowserProfileID)
	})
	t.Run("b_profile_readonly_and_override", func(t *testing.T) {
		w := newWSEnv(t)
		w.addProfile("bpf_Q")
		w.addProxy("bpx_X")
		a := w.newThread("")
		x := w.orbOf(a)
		w.bindDesktop(x, "bpf_Q", apigen.BrowserProfileModeReadonly, "bpx_X")
		arc := w.reclaim(x)
		op := restoreOf(w, a, arc)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		d, ok := w.desktop(*op.ToOrbID)
		require.True(t, ok)
		require.NotNil(t, d.ProfileID)
		assert.Equal(t, "bpf_Q", *d.ProfileID, "仍是 Q")
		assert.Equal(t, string(apigen.BrowserProfileModeReadonly), d.ProfileMode, "仍是只读")
		require.NotNil(t, d.ProxyOverride)
		assert.Equal(t, "bpx_X", *d.ProxyOverride, "出口覆盖一致")
		assert.Zero(t, w.prof.defaults())
	})
	t.Run("c_profile_deleted", func(t *testing.T) {
		w := newWSEnv(t)
		w.addProfile("bpf_Q")
		w.addProxy("bpx_X")
		a := w.newThread("")
		x := w.orbOf(a)
		w.bindDesktop(x, "bpf_Q", apigen.BrowserProfileModeExclusive, "bpx_X")
		arc := w.reclaim(x)
		_, err := w.st.Q.DeleteBrowserProfile(w.ctx, "bpf_Q")
		require.NoError(t, err)
		op := restoreOf(w, a, arc)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		d, ok := w.desktop(*op.ToOrbID)
		require.True(t, ok)
		assert.Nil(t, d.ProfileID, "以无 Profile 恢复，不落到 P")
		require.NotNil(t, d.ProxyOverride)
		assert.Equal(t, "bpx_X", *d.ProxyOverride)
		assert.Zero(t, w.prof.defaults())
		assert.True(t, w.sink.has(a, "browser profile this thread used was deleted"), "推了 notice")
	})
	t.Run("d_untrusted", func(t *testing.T) {
		w := newWSEnv(t)
		w.addProfile("bpf_Q")
		a := w.newThread("")
		x := w.orbOf(a)
		w.markUntrusted(x)
		arc := w.reclaim(x)
		op := restoreOf(w, a, arc)
		require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
		y := w.orb(*op.ToOrbID)
		assert.True(t, y.Untrusted, "沿用 untrusted")
		assert.True(t, y.Automation)
		assert.Equal(t, "agent", y.GithubIdentity)
		d, ok := w.desktop(y.ID)
		assert.True(t, !ok || d.ProfileID == nil, "无 Profile")
		cs := w.creates(op.ID)
		require.Len(t, cs, 1)
		assert.True(t, cs[0].Untrusted, "orbs.Create 收到 Untrusted：不选用项目快照、从基础镜像起")
		assert.Empty(t, cs[0].SnapshotID)
		assert.Empty(t, w.o.ClaimPools(), "未认领预热池")
		assert.Zero(t, w.prof.defaults())

		// 人为把不可信归档的 Profile 改成 Q：硬拒绝，没有留下 orb
		b := w.newThread("")
		z := w.orbOf(b)
		w.markUntrusted(z)
		arc2 := w.reclaim(z)
		_, err := w.st.DB.ExecContext(w.ctx, `UPDATE workspace_archives SET desktop_state = '{"profileId":"bpf_Q","profileMode":"exclusive"}' WHERE id = ?`, arc2)
		require.NoError(t, err)
		bad := restoreOf(w, b, arc2)
		w.restoreFailed(b, arc2, bad, threads.SwapFailUntrustedProfile)
		assert.Nil(t, bad.ToOrbID)
		assert.Empty(t, w.creates(bad.ID), "没有建 orb")
	})
}

// D2：导入前后 setup 输入不同 → 推 notice，不重跑 setup。
func TestRestoreSetupInputsNotice(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	arc := w.reclaim(w.orbOf(a))
	w.o.SetupChanged(true)
	w.prompt(a, "with notice")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	assert.True(t, w.sink.has(a, "oryn orb setup run"))
	assert.NotContains(t, w.o.Calls(), string(apigen.MethodSetupRun))
}

// 回收的删盘窗口（M39 合入门槛）：删盘事务已提交（线程挂上 ready 归档、orb 进入 deleting），orb 的 deleted 事件还没到、
// 线程的内存路由仍是旧 orb。窗口里发的消息按「已保存」暂持：旧 orb 收不到任何 ctl（含 agent.start）、不被唤醒；
// 非消息命令回 workspace_saved。deleted 事件到来、线程解绑后启动恢复，消息只在新 orb 上下发一次，暂持帧不丢。
func TestRestoreReclaimDeleteWindow(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	arc := w.deleteWindow(x, a, b)
	calls, starts := w.o.CallsTo(x), len(w.o.Starts(a))

	w.prompt(a, "inside the delete window")
	f, _ := json.Marshal(map[string]string{"type": "bash", "command": "ls"})
	assert.Equal(t, threads.CodeWorkspaceSaved, errCodeOf(w.s.Command(w.ctx, a, f, nil)), "非消息命令回 workspace_saved")
	assert.True(t, w.held(a), "消息暂持在 startup_frames")
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, calls, w.o.CallsTo(x), "旧 orb 没收到任何 ctl（没有 agent.start）")
	assert.NotContains(t, w.o.Wakes(), x, "旧 orb 没被唤醒")
	assert.Len(t, w.o.Starts(a), starts)
	assert.Zero(t, w.userMessages(a, "inside the delete window"))

	// deleted 事件到来：线程解绑，暂持帧保留并启动恢复（以 orb 为单位带上 b）
	require.NoError(t, w.o.Delete(w.ctx, x))
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	assert.NotEqual(t, x, y)
	assert.Equal(t, y, w.orbOf(a))
	assert.Equal(t, y, w.orbOf(b), "同一 orb 的另一个线程一起恢复")
	w.deliveredOnce(a, "inside the delete window")
	assert.False(t, w.held(a))
	assert.Equal(t, calls, w.o.CallsTo(x), "旧 orb 自始至终没收到 ctl")
	assert.Contains(t, w.o.CallsTo(y), string(apigen.MethodAgentStart), "agent 在新 orb 上启动")
}

// deleteWindow 让 orb 停在回收的删盘窗口（M39 合入门槛）：在线导出 tids 的工作区，停机（维护唤醒结束），删盘提交与 orb
// 进入 deleting 同一事务（同 wsarchive commitCheck + DeleteIf）；deleting 事件照常发出，deleted 事件扣住（不调用 Delete），
// 线程停在窗口里（库里仍指着旧 orb，挂着 ready 归档）。返回归档 id。
func (w *wsEnv) deleteWindow(orbID string, tids ...string) string {
	w.t.Helper()
	arc, err := w.wa.Begin(w.ctx, orbID, wsarchive.PurposeReclaim)
	require.NoError(w.t, err)
	_, err = w.wa.Write(w.ctx, arc.ID, tids)
	require.NoError(w.t, err)
	require.NoError(w.t, w.o.Pause(w.ctx, orbID, orbs.PauseStop))
	require.NoError(w.t, w.st.Tx(w.ctx, func(q *db.Queries) error {
		if _, err := q.MarkWorkspaceArchiveReady(w.ctx, db.MarkWorkspaceArchiveReadyParams{Now: time.Now().UnixMilli(), ID: arc.ID}); err != nil {
			return err
		}
		if _, err := q.AttachArchiveToOrbThreads(w.ctx, db.AttachArchiveToOrbThreadsParams{ArchiveID: arc.ID, OrbID: orbID}); err != nil {
			return err
		}
		return q.SetOrbState(w.ctx, db.SetOrbStateParams{State: orbs.StateDeleting, StateChangedAt: time.Now().UnixMilli(), ID: orbID})
	}))
	w.o.SetState(orbID, orbs.StateDeleting)
	for _, id := range tids {
		require.Equal(w.t, orbID, w.orbOf(id), "窗口内库里仍指着旧 orb")
	}
	return arc.ID
}

// crashDeleted 模拟 orb 的 deleted 已提交（orbs.transitionTx）、事件还没送到线程服务时控制面重启：旧服务关闭、不再订阅，
// orb 被删（deleted 事件无人接收，orbs 启动也不会补发），然后新服务启动。
func (w *wsEnv) crashDeleted(orbID string) {
	w.t.Helper()
	w.s.Close()
	w.o.Rebind()
	require.NoError(w.t, w.o.Delete(w.ctx, orbID))
	require.Equal(w.t, orbs.StateDeleted, w.orb(orbID).State)
	w.start()
}

// waitUnbound 等线程在库里与 orb 解绑（orb_id 为 NULL），对外视图同样没有 orbId。
func (w *wsEnv) waitUnbound(id string) {
	w.t.Helper()
	require.Eventually(w.t, func() bool {
		r, err := w.st.Q.GetThread(w.ctx, id)
		return err == nil && r.OrbID == nil
	}, 10*time.Second, 10*time.Millisecond, "thread %s still bound to the deleted orb", id)
	assert.Nil(w.t, w.view(id).OrbID)
}

// 启动对账（删盘窗口 + 重启）：窗口里暂持了消息，orb 的 deleted 已提交但事件没处理控制面就重启。新服务启动时把线程与
// 已删的 orb 解绑、启动恢复（以 orb 为单位带上 b），消息只在新 orb 上下发一次，旧 orb 自始至终没收到 ctl；
// 迟到的 deleted 事件不再动已恢复的线程。
func TestRestoreStartupUnbindsHeld(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	b := w.newThread(x)
	arc := w.deleteWindow(x, a, b)
	w.prompt(a, "held across the restart")
	require.True(t, w.held(a), "消息暂持在 startup_frames")
	calls := w.o.CallsTo(x)

	w.o.Hold(true)
	w.crashDeleted(x)
	w.waitUnbound(a)
	w.waitUnbound(b)
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.ToOrbID != nil })
	assert.Equal(t, x, *op.FromOrbID)
	assert.True(t, w.held(a), "恢复完成前消息仍暂持")
	y := *op.ToOrbID
	w.o.Hold(false)
	w.o.Release(y)
	done := w.waitFinished(op.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, y, w.orbOf(a))
	assert.Equal(t, y, w.orbOf(b), "同一 orb 的另一个线程一起恢复")
	w.deliveredOnce(a, "held across the restart")
	assert.False(t, w.held(a))
	assert.Equal(t, calls, w.o.CallsTo(x), "旧 orb 自始至终没收到 ctl")
	assert.Contains(t, w.o.CallsTo(y), string(apigen.MethodAgentStart), "agent 在新 orb 上启动")

	w.o.SetState(x, orbs.StateDeleted)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, y, w.orbOf(a), "迟到的 deleted 事件不再动已恢复的线程")
	assert.Equal(t, 1, w.userMessages(a, "held across the restart"))
}

// 启动对账（删盘窗口 + 重启，没有暂持的消息）：线程解绑、不自动恢复；POST …/workspace/restore 不再回 conflict，恢复成功。
func TestRestoreStartupUnbindsSaved(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	arc := w.deleteWindow(x, a)
	w.crashDeleted(x)
	w.waitUnbound(a)
	assert.False(t, w.held(a))
	th := w.view(a)
	require.NotNil(t, th.Workspace)
	assert.Equal(t, apigen.ThreadWorkspaceSaved, th.Workspace.State)

	v, err := w.s.RestoreWorkspace(w.ctx, a, "owner")
	require.NoError(t, err)
	assert.Equal(t, arc, v.ArchiveID)
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	assert.Equal(t, *done.ToOrbID, w.orbOf(a))
	assert.NotEqual(t, x, w.orbOf(a))
}

// 启动对账（普通删除 + 重启，没有归档）：线程解绑，发消息与正常没有 orb 的线程一样回 no_orb，旧 orb 不被唤醒；
// 迟到的 deleted 事件不改变结果。
func TestRestoreStartupUnbindsPlain(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	wakes := len(w.o.Wakes())
	w.crashDeleted(x)
	w.waitUnbound(a)
	assert.Nil(t, w.view(a).Workspace)

	p, _ := json.Marshal(map[string]string{"type": "prompt", "message": "nowhere to go"})
	assert.Equal(t, "no_orb", errCodeOf(w.s.Command(w.ctx, a, p, nil)))
	assert.Equal(t, "no_orb", errCodeOf(w.s.Wake(w.ctx, a)))
	w.o.SetState(x, orbs.StateDeleted)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, "no_orb", errCodeOf(w.s.Command(w.ctx, a, p, nil)))
	assert.NotContains(t, w.o.Wakes()[wakes:], x, "已删的 orb 没被唤醒")
	assert.Empty(t, w.o.Imports())
}

// Thread.workspace 的推送（S9 前端的假设）：发消息触发恢复后推送 state = provisioning 且 workspace.state = restoring；
// 失败推送 restore_failed 带 errorCode；重试（POST …/workspace/restore）同样先推 restoring；完成后推送新的 orbId、不带
// workspace。
func TestRestorePushes(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	arc := w.reclaim(x)
	restoring := func(th apigen.Thread) bool {
		return th.State == apigen.ThreadStateProvisioning && th.Workspace != nil && th.Workspace.State == apigen.ThreadWorkspaceRestoring
	}
	waitPush := func(from int, what string, cond func(apigen.Thread) bool) {
		t.Helper()
		require.Eventually(t, func() bool { return w.sink.pushedSince(a, from, cond) }, 10*time.Second, 10*time.Millisecond, what)
	}

	// 消息触发：目标 orb 停在 requested，恢复停在 create_orb
	w.o.Hold(true)
	w.o.FailImport(errors.New("disk full"))
	n := w.sink.pushCount(a)
	w.prompt(a, "pushed along")
	waitPush(n, "恢复中：provisioning + restoring", restoring)
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.ToOrbID != nil })
	n = w.sink.pushCount(a)
	w.o.Hold(false)
	w.o.Release(*op.ToOrbID)
	failed := w.waitFinished(op.ID)
	require.Equal(t, threads.SwapStageFailed, failed.Stage)
	waitPush(n, "恢复失败：restore_failed 带 errorCode", func(th apigen.Thread) bool {
		return th.Workspace != nil && th.Workspace.State == apigen.ThreadWorkspaceRestoreFailed &&
			th.Workspace.ErrorCode != nil && *th.Workspace.ErrorCode == threads.SwapFailImport && th.State == apigen.ThreadStateError
	})

	// 重试：先推 restoring，完成后推新 orbId 且不带 workspace
	w.o.FailImport(nil)
	n = w.sink.pushCount(a)
	v, err := w.s.RestoreWorkspace(w.ctx, a, "owner")
	require.NoError(t, err)
	waitPush(n, "重试中：provisioning + restoring", restoring)
	done := w.waitFinished(v.ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	waitPush(n, "完成：新 orbId、没有 workspace", func(th apigen.Thread) bool {
		return th.OrbID != nil && *th.OrbID == *done.ToOrbID && th.Workspace == nil
	})
	w.deliveredOnce(a, "pushed along")
}
