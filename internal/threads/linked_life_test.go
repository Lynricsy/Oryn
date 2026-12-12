package threads_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M53 S4：热换（快照 / 跨 provider）与恢复的新 orb 接替来源 orb 的关联仓库挂载（orb_repos），新行 pending，等目标的 setup 克隆。

// seedLinked 给 orb 挂两个关联项目（一个 ready、一个 failed），返回挂载清单。
func seedLinked(t *testing.T, ctx context.Context, st *store.Store, orbID string) []string {
	t.Helper()
	var out []string
	for i, name := range []string{"core", "docs"} {
		pid := ids.New("prj")
		require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: pid, Name: name, RepoUrl: new("https://github.com/acme/" + name), CreatedAt: 1, UpdatedAt: 1}))
		n, err := st.Q.InsertOrbRepo(ctx, db.InsertOrbRepoParams{OrbID: orbID, ProjectID: pid, MountName: name, CreatedAt: 1})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		state, msg := "ready", (*string)(nil)
		if i == 1 {
			state, msg = "failed", new("git clone: boom")
		}
		require.NoError(t, st.Q.SetOrbRepoState(ctx, db.SetOrbRepoStateParams{State: state, Error: msg, OrbID: orbID, MountName: name}))
		out = append(out, pid+":"+name)
	}
	return out
}

// mountsOf 返回 orb 的挂载（项目:挂载名）与各自的状态。
func mountsOf(t *testing.T, ctx context.Context, st *store.Store, orbID string) ([]string, []string) {
	t.Helper()
	rows, err := st.Q.ListOrbRepos(ctx, orbID)
	require.NoError(t, err)
	var mounts, states []string
	for _, r := range rows {
		mounts = append(mounts, r.ProjectID+":"+r.MountName)
		states = append(states, r.State)
	}
	return mounts, states
}

func TestSwapCopiesLinkedRepos(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	want := seedLinked(t, e.ctx, e.st, x)

	op := e.waitFinished(e.swap(x, "large").ID)
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	mounts, states := mountsOf(t, e.ctx, e.st, y)
	assert.Equal(t, want, mounts, "新 orb 的挂载与来源一致")
	assert.Equal(t, []string{"pending", "pending"}, states, "新行等目标的 setup 克隆")
	src, _ := mountsOf(t, e.ctx, e.st, x)
	assert.Equal(t, want, src, "来源的挂载不动")
}

func TestSwapTransferCopiesLinkedRepos(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	want := seedLinked(t, w.ctx, w.st, x)
	wsWriteFile(t, filepath.Join(w.o.Home(x), "workspace", "linked", "core", "wip.txt"), "uncommitted\n")

	done := w.waitFinished(w.transfer(x).ID)
	require.Equal(t, threads.SwapStageDone, done.Stage, "error: %v", done.Error)
	y := *done.ToOrbID
	mounts, _ := mountsOf(t, w.ctx, w.st, y)
	assert.Equal(t, want, mounts)
	b, err := os.ReadFile(filepath.Join(w.o.Home(y), "workspace", "linked", "core", "wip.txt"))
	require.NoError(t, err, "关联仓库随工作区归档搬过去")
	assert.Equal(t, "uncommitted\n", string(b))
}

func TestRestoreCopiesLinkedRepos(t *testing.T) {
	w := newWSEnv(t)
	a := w.newThread("")
	x := w.orbOf(a)
	want := seedLinked(t, w.ctx, w.st, x)
	wsWriteFile(t, filepath.Join(w.o.Home(x), "workspace", "linked", "core", "wip.txt"), "uncommitted\n")
	arc := w.reclaim(x)
	before, _ := mountsOf(t, w.ctx, w.st, x)
	assert.Equal(t, want, before, "软删的 orb 保留挂载行")

	w.prompt(a, "after restore")
	op := w.restoreOp(arc, func(op db.SwapOp) bool { return op.FinishedAt != nil })
	require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
	y := *op.ToOrbID
	mounts, states := mountsOf(t, w.ctx, w.st, y)
	assert.Equal(t, want, mounts, "恢复的新 orb 接替归档来源 orb 的挂载")
	assert.Equal(t, []string{"pending", "pending"}, states)
	b, err := os.ReadFile(filepath.Join(w.o.Home(y), "workspace", "linked", "core", "wip.txt"))
	require.NoError(t, err)
	assert.Equal(t, "uncommitted\n", string(b))
	w.deliveredOnce(a, "after restore")
}

func wsWriteFile(t *testing.T, p, data string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
}
