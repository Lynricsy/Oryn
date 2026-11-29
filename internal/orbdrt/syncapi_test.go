package orbdrt

import (
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func syncPrepareReq(o *orbHTTP, body apigen.OrbSyncPrepareRequest, want int) (apigen.OrbSyncState, string) {
	o.t.Helper()
	if want == http.StatusOK {
		var st apigen.OrbSyncState
		o.json(http.MethodPost, "/sync/prepare", nil, body, want, &st)
		return st, ""
	}
	var e apigen.Error
	o.json(http.MethodPost, "/sync/prepare", nil, body, want, &e)
	return apigen.OrbSyncState{}, e.Code
}

func TestSyncPrepareAndBundle(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)

	statusBefore := gitIn(t, f.home, f.repo, "status", "--porcelain")
	cachedBefore := gitIn(t, f.home, f.repo, "diff", "--cached", "--name-status")
	st, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{f.base}}, http.StatusOK)
	assert.Equal(t, f.repo, st.Root)
	require.NotNil(t, st.Branch)
	assert.Equal(t, "main", *st.Branch)
	assert.Equal(t, f.c1, st.Head)
	assert.True(t, st.Dirty)
	assert.NotEqual(t, st.Head, st.Snapshot)
	assert.Equal(t, []string{f.base}, st.Common)
	require.NotNil(t, st.Bundle)
	assert.Regexp(t, `^[0-9a-f]{16}$`, st.Bundle.ID)

	// 真实 index 与工作区不变
	assert.Equal(t, statusBefore, gitIn(t, f.home, f.repo, "status", "--porcelain"))
	assert.Equal(t, cachedBefore, gitIn(t, f.home, f.repo, "diff", "--cached", "--name-status"))
	assert.FileExists(t, filepath.Join(f.repo, ".git", syncIndexName), "同步专用 index 跨轮保留（增量状态）")

	// 快照：父提交 = HEAD，树 = 工作区（含未跟踪，不含被忽略），身份与时间固定
	assert.Equal(t, f.c1, gitIn(t, f.home, f.repo, "rev-parse", st.Snapshot+"^"))
	files := strings.Split(gitIn(t, f.home, f.repo, "ls-tree", "-r", "--name-only", st.Snapshot), "\n")
	assert.Contains(t, files, "new.txt")
	assert.Contains(t, files, "renamed.txt")
	assert.NotContains(t, files, "ignored.log")
	assert.NotContains(t, files, "del.txt")
	assert.NotContains(t, files, "old.txt")
	assert.Equal(t, "m3", gitIn(t, f.home, f.repo, "show", st.Snapshot+":mixed.txt"), "部分暂存的文件取工作区版本")
	assert.Equal(t, "Oryn Sync <sync@oryn.invalid> 0", gitIn(t, f.home, f.repo, "log", "-1", "--format=%an <%ae> %at", st.Snapshot))
	assert.Equal(t, st.Snapshot, gitIn(t, f.home, f.repo, "rev-parse", syncRefSnapshot))
	assert.Equal(t, f.c1, gitIn(t, f.home, f.repo, "rev-parse", syncRefHead))

	// 同一状态再调一次：同一个快照 sha
	again, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{f.base}}, http.StatusOK)
	assert.Equal(t, st.Snapshot, again.Snapshot)

	// 「本地」克隆取回 bundle：fetch 成功且快照与 head 都在
	resp, b := o.do(http.MethodGet, "/sync/bundle", url.Values{"id": {st.Bundle.ID}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	assert.Equal(t, int64(len(b)), st.Bundle.Size)
	local := filepath.Join(t.TempDir(), "local")
	gitIn(t, f.home, f.home, "clone", "-q", f.origin, local)
	bundle := filepath.Join(t.TempDir(), "x.bundle")
	require.NoError(t, os.WriteFile(bundle, b, 0o600))
	gitIn(t, f.home, local, "fetch", "-q", bundle, "+refs/oryn/sync/*:refs/oryn/sync/k/*")
	gitIn(t, f.home, local, "cat-file", "-e", st.Snapshot+"^{commit}")
	gitIn(t, f.home, local, "cat-file", "-e", f.c1+"^{commit}")

	// have 已含快照 → 不建 bundle
	have, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{st.Snapshot, f.base}}, http.StatusOK)
	assert.Nil(t, have.Bundle)
	assert.Equal(t, []string{st.Snapshot, f.base}, have.Common)

	// 干净的工作区：snapshot = head、dirty=false
	gitIn(t, f.home, f.repo, "stash", "-q", "--include-untracked")
	clean, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{f.base}}, http.StatusOK)
	assert.False(t, clean.Dirty)
	assert.Equal(t, f.c1, clean.Snapshot)
	require.NotNil(t, clean.Bundle)

	// 无共同提交 → sync_no_common；--force 且非浅克隆 → 完整 bundle
	unknown := strings.Repeat("ab", 20)
	_, code := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{unknown}}, http.StatusConflict)
	assert.Equal(t, "sync_no_common", code)
	force := true
	full, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{unknown}, Force: &force}, http.StatusOK)
	require.NotNil(t, full.Bundle)
	assert.Empty(t, full.Common)

	// 非法 have / 超量 have → 400
	_, code = syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{"HEAD"}}, http.StatusBadRequest)
	assert.Equal(t, "invalid_request", code)
	many := make([]string, maxSyncHave+1)
	for i := range many {
		many[i] = unknown
	}
	_, code = syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: many}, http.StatusBadRequest)
	assert.Equal(t, "invalid_request", code)

	// bundle id：非法 → 400；不存在 → 404 sync_bundle_gone
	resp, b = o.do(http.MethodGet, "/sync/bundle", url.Values{"id": {"../../etc"}}, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodGet, "/sync/bundle", url.Values{"id": {"0123456789abcdef"}}, nil, nil)
	assert.Equal(t, "sync_bundle_gone", o.errCode(resp, b, http.StatusNotFound))
}

func TestSyncPrepareRefusals(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)

	// 浅克隆 + force + 无共同提交 → sync_shallow
	gitIn(t, f.home, f.repo, "push", "-q", "origin", "main")
	shallow := filepath.Join(rt.home, "workspace", "shallow")
	gitIn(t, f.home, f.home, "clone", "-q", "--depth", "1", "file://"+f.origin, shallow)
	require.FileExists(t, filepath.Join(shallow, ".git", "shallow"))
	force := true
	unknown := strings.Repeat("cd", 20)
	_, code := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Root: &shallow, Have: []string{unknown}, Force: &force}, http.StatusConflict)
	assert.Equal(t, "sync_shallow", code)
	// 浅克隆但有共同提交：照常打包
	writeFile(t, filepath.Join(shallow, "s.txt"), "s\n")
	st, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Root: &shallow, Have: []string{f.c1}}, http.StatusOK)
	assert.Equal(t, f.c1, st.Head)
	assert.True(t, st.Dirty)
	require.NotNil(t, st.Bundle)

	// HEAD 未出生 → sync_no_commits
	empty := filepath.Join(rt.home, "workspace", "empty")
	gitIn(t, f.home, f.home, "init", "-q", empty)
	_, code = syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Root: &empty}, http.StatusConflict)
	assert.Equal(t, "sync_no_commits", code)

	// 不在仓库内 → not_a_repo
	plain := filepath.Join(rt.home, "plain")
	require.NoError(t, os.MkdirAll(plain, 0o755))
	_, code = syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Root: &plain}, http.StatusConflict)
	assert.Equal(t, "not_a_repo", code)
}

// 同步专用 index 跨轮保留：工作区没变的一轮不重写它（不复制真实 index、不重新 hash），快照不变；
// 树的内容仍与「每轮从真实 index 重来」一致——改了文件会进快照，之后被忽略的未跟踪文件会退出快照，
// 真实 index 里被忽略但已跟踪的文件会进快照。
func TestSyncPrepareIncrementalIndex(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	// 文件时间放到过去：同一秒内写入又建索引的文件会被 git 视为 racily clean、每次重新 hash
	past := time.Now().Add(-time.Hour)
	require.NoError(t, filepath.WalkDir(f.repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		return os.Chtimes(p, past, past)
	}))
	idx := filepath.Join(f.repo, ".git", syncIndexName)
	tree := func(snap string) []string {
		return strings.Split(gitIn(t, f.home, f.repo, "ls-tree", "-r", "--name-only", snap), "\n")
	}

	first, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{f.base}}, http.StatusOK)
	require.NotNil(t, first.Bundle)
	before, err := os.Stat(idx)
	require.NoError(t, err)

	again, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{first.Snapshot, f.base}}, http.StatusOK)
	assert.Equal(t, first.Snapshot, again.Snapshot)
	assert.Nil(t, again.Bundle)
	after, err := os.Stat(idx)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "没有重新复制真实 index")
	assert.Equal(t, before.ModTime(), after.ModTime(), "无变化的一轮不重写同步 index")
	assert.Equal(t, before.Size(), after.Size())

	writeFile(t, filepath.Join(f.repo, "a.txt"), "changed again\n")
	edited, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{first.Snapshot}}, http.StatusOK)
	assert.NotEqual(t, first.Snapshot, edited.Snapshot)
	assert.Equal(t, "changed again", gitIn(t, f.home, f.repo, "show", edited.Snapshot+":a.txt"))
	assert.Contains(t, tree(edited.Snapshot), "new.txt")

	// 上一轮收进同步 index 的未跟踪文件，之后被忽略：退出快照
	writeFile(t, filepath.Join(f.repo, ".gitignore"), "ignored.log\nnew.txt\n")
	ignored, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{edited.Snapshot}}, http.StatusOK)
	assert.NotContains(t, tree(ignored.Snapshot), "new.txt")
	assert.NotContains(t, tree(ignored.Snapshot), "ignored.log")

	// 真实 index 里被忽略但已跟踪的文件：进快照
	gitIn(t, f.home, f.repo, "add", "-f", "ignored.log")
	forced, _ := syncPrepareReq(o, apigen.OrbSyncPrepareRequest{Have: []string{ignored.Snapshot}}, http.StatusOK)
	assert.Contains(t, tree(forced.Snapshot), "ignored.log")
	assert.NotContains(t, tree(forced.Snapshot), "new.txt")
}

// 同一仓库排队中的 prepare 合并成一批：一次快照，have 相同的请求共用同一个 bundle。
func TestSyncPrepareMergesQueuedRequests(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)

	// 占住串行锁，让请求都排进同一批
	rt.syncs.mu.Lock()
	const n = 3
	type result struct {
		st  apigen.OrbSyncState
		err error
	}
	results := make(chan result, n)
	for range n {
		go func() {
			st, err := rt.syncPrepare(context.Background(), apigen.OrbSyncPrepareRequest{Have: []string{f.base}})
			results <- result{st, err}
		}()
	}
	require.Eventually(t, func() bool {
		rt.syncs.qmu.Lock()
		defer rt.syncs.qmu.Unlock()
		b := rt.syncs.pending[f.repo]
		return b != nil && len(b.members) == n
	}, 10*time.Second, 10*time.Millisecond)
	rt.syncs.mu.Unlock()

	var ids []string
	var snaps []string
	for range n {
		res := <-results
		require.NoError(t, res.err)
		require.NotNil(t, res.st.Bundle)
		ids = append(ids, res.st.Bundle.ID)
		snaps = append(snaps, res.st.Snapshot)
	}
	assert.Equal(t, []string{ids[0], ids[0], ids[0]}, ids, "同一批、同样的 have：共用一个 bundle")
	assert.Equal(t, []string{snaps[0], snaps[0], snaps[0]}, snaps)
	bundles, _ := filepath.Glob(filepath.Join(rt.tmpDir(), "sync-*.bundle"))
	assert.Len(t, bundles, 1)
}

// 排队中的请求全部离开后，这一批不再替它们做快照。
func TestSyncPrepareAbandonedBatchIsCancelled(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)

	rt.syncs.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := rt.syncPrepare(ctx, apigen.OrbSyncPrepareRequest{Have: []string{f.base}})
		done <- err
	}()
	var b *syncBatch
	require.Eventually(t, func() bool {
		rt.syncs.qmu.Lock()
		defer rt.syncs.qmu.Unlock()
		b = rt.syncs.pending[f.repo]
		return b != nil
	}, 10*time.Second, 10*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	assert.Error(t, b.ctx.Err(), "没人等了：快照取消")
	rt.syncs.qmu.Lock()
	assert.Nil(t, rt.syncs.pending[f.repo], "后来的请求不会加入已取消的一批")
	rt.syncs.qmu.Unlock()
	rt.syncs.mu.Unlock()
	// 下一次请求照常完成
	st, err := rt.syncPrepare(context.Background(), apigen.OrbSyncPrepareRequest{Have: []string{f.base}})
	require.NoError(t, err)
	assert.NotNil(t, st.Bundle)
}
