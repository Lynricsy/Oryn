package repos

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// baselineWork 是推往托管裸仓库的工作克隆：每个提交推到 refs/heads/c<n>，让对象进入裸仓库。
type baselineWork struct {
	t    *testing.T
	dir  string
	bare string
	n    int
}

func newBaselineWork(t *testing.T, bare string) *baselineWork {
	t.Helper()
	w := &baselineWork{t: t, dir: t.TempDir(), bare: bare}
	gitCmd(t, w.dir, "clone", "-q", bare, ".")
	return w
}

// commit 在当前 HEAD 上执行 mut 后提交（允许空提交）并推送，返回提交哈希。
func (w *baselineWork) commit(mut func(dir string)) string {
	w.t.Helper()
	if mut != nil {
		mut(w.dir)
	}
	w.n++
	gitCmd(w.t, w.dir, "add", "-A")
	gitCmd(w.t, w.dir, "commit", "-q", "--allow-empty", "-m", "c"+strconv.Itoa(w.n))
	gitCmd(w.t, w.dir, "push", "-q", "-f", "origin", "HEAD:refs/heads/c"+strconv.Itoa(w.n))
	return gitCmd(w.t, w.dir, "rev-parse", "HEAD")
}

func (w *baselineWork) checkout(sha string) { gitCmd(w.t, w.dir, "checkout", "-q", "--detach", sha) }

func writeFile(t *testing.T, dir, rel, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), mode))
	require.NoError(t, os.Chmod(p, mode))
}

func TestBaselineCompatibleHosted(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	ctx := context.Background()
	id := e.hostedProject(t, "main")
	_, err := e.svc.InitHosted(ctx, id, "main", true, testIdentity)
	require.NoError(t, err)
	w := newBaselineWork(t, e.svc.dir(id))

	base := w.commit(func(d string) {
		writeFile(t, d, ".oryn/setup", "#!/bin/sh\necho a\n", 0o644)
		writeFile(t, d, ".oryn/services.yaml", "services: {}\n", 0o644)
		require.NoError(t, os.MkdirAll(filepath.Join(d, ".agents"), 0o755))
		require.NoError(t, os.Symlink("../x", filepath.Join(d, ".agents", "setup")))
	})
	other := w.commit(func(d string) { writeFile(t, d, "src/main.go", "package main\n", 0o644) })
	other2 := w.commit(func(d string) { writeFile(t, d, ".oryn/resume", "echo r\n", 0o644) })
	setupBody := w.commit(func(d string) { writeFile(t, d, ".oryn/setup", "#!/bin/sh\necho b\n", 0o644) })
	w.checkout(other2)
	execBit := w.commit(func(d string) { require.NoError(t, os.Chmod(filepath.Join(d, ".oryn", "setup"), 0o755)) })
	w.checkout(other2)
	link := w.commit(func(d string) {
		p := filepath.Join(d, ".agents", "setup")
		require.NoError(t, os.Remove(p))
		require.NoError(t, os.Symlink("../y", p))
	})
	w.checkout(other2)
	removed := w.commit(func(d string) { require.NoError(t, os.Remove(filepath.Join(d, ".oryn", "services.yaml"))) })
	w.checkout(other2)
	added := w.commit(func(d string) { writeFile(t, d, ".amp/services.yaml", "services: {}\n", 0o644) })
	w.checkout(base)
	fork := w.commit(func(d string) { writeFile(t, d, "fork.txt", "f\n", 0o644) })

	cases := []struct {
		name     string
		old, new string
		want     bool
	}{
		{"快进、其它文件变化", base, other, true},
		{"跨多个提交快进", base, other2, true},
		{"相等", other, other, true},
		{"回滚到祖先", other2, base, false},
		{"分叉", other, fork, false},
		{".oryn/setup 内容变化", other2, setupBody, false},
		{"只改可执行位", other2, execBit, false},
		{"符号链接目标变化", other2, link, false},
		{"删除 setup 输入", other2, removed, false},
		{"新增 setup 输入", other2, added, false},
	}
	for _, c := range cases {
		ok, err := e.svc.BaselineCompatible(ctx, id, c.old, c.new)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, ok, c.name)
	}

	missing := "0123456789abcdef0123456789abcdef01234567"
	tree := gitCmd(t, w.dir, "rev-parse", base+"^{tree}")
	for name, pair := range map[string][2]string{
		"旧提交缺失":  {missing, other},
		"新提交缺失":  {other, missing},
		"非法 sha": {"HEAD", other},
		"短 sha":  {other[:12], other},
		"大写 sha": {base, "ABCDEF0123456789ABCDEF0123456789ABCDEF01"},
		"选项注入":   {"--all", other},
		"不是提交":   {tree, other},
	} {
		ok, err := e.svc.BaselineCompatible(ctx, id, pair[0], pair[1])
		require.NoError(t, err, name)
		assert.False(t, ok, name)
	}

	ok, err := e.svc.BaselineCompatible(ctx, e.project(t, ""), base, other)
	require.NoError(t, err)
	assert.False(t, ok, "没有仓库目录")
}

func TestBaselineHosted(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	ctx := context.Background()
	id := e.hostedProject(t, "main")

	_, _, ok, err := e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.False(t, ok, "托管仓库还没建")

	_, err = e.svc.InitHosted(ctx, id, "main", true, testIdentity)
	require.NoError(t, err)
	e.clock.Advance(time.Hour)
	before := e.clock.Now().UnixMilli()
	sha, readAt, ok, err := e.svc.BaselineSHA(ctx, id)
	after := e.clock.Now().UnixMilli()
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, gitCmd(t, e.svc.dir(id), "rev-parse", "refs/heads/main"), sha)
	assert.True(t, readAt >= before && readAt <= after, "readAt = %d，想要 [%d, %d]（服务时钟）", readAt, before, after)

	// 推送移动基线后立即读到新提交
	w := newBaselineWork(t, e.svc.dir(id))
	next := w.commit(nil)
	gitCmd(t, w.dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	sha, _, ok, err = e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, next, sha)

	e.exec(t, `UPDATE projects SET base_branch = 'dev' WHERE id = ?`, id)
	_, _, ok, err = e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.False(t, ok, "基线分支不存在")

	// base_branch 为空时取记录的默认分支
	require.NoError(t, e.svc.RecordHosted(ctx, id, "main"))
	e.exec(t, `UPDATE projects SET base_branch = NULL WHERE id = ?`, id)
	sha, _, ok, err = e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, next, sha)

	empty := e.hostedProject(t, "trunk")
	_, err = e.svc.InitHosted(ctx, empty, "trunk", false, testIdentity)
	require.NoError(t, err)
	_, _, ok, err = e.svc.BaselineSHA(ctx, empty)
	require.NoError(t, err)
	assert.False(t, ok, "空托管仓库没有基线分支")
}

func TestBaselineMirror(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	ctx := context.Background()

	for name, id := range map[string]string{"没有仓库": e.project(t, ""), "项目不存在": "prj_missing"} {
		_, _, ok, err := e.svc.BaselineSHA(ctx, id)
		require.NoError(t, err, name)
		assert.False(t, ok, name)
	}

	id := e.project(t, widgetsURL)
	_, _, ok, err := e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.False(t, ok, "还没同步")

	failed := e.project(t, "https://github.com/acme/nope")
	e.settle(t, failed)
	require.NotNil(t, e.row(t, failed))
	require.Nil(t, e.row(t, failed).SyncedAt)
	_, _, ok, err = e.svc.BaselineSHA(ctx, failed)
	require.NoError(t, err)
	assert.False(t, ok, "从没同步成功")

	e.settle(t, id)
	bare := e.fake.BarePath("acme/widgets")
	main0 := gitCmd(t, bare, "rev-parse", "refs/heads/main")
	sha, readAt, ok, err := e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, main0, sha, "base_branch 为空时取默认分支")
	assert.Equal(t, *e.row(t, id).SyncedAt, readAt)

	// 上游前进：同步前仍是旧读数（readAt 不变），同步后读到新提交与新的 synced_at
	commitTo(t, bare, "main", map[string]string{"src.txt": "x\n"}, "advance")
	commitTo(t, bare, "dev", map[string]string{".oryn/setup": "echo dev\n"}, "dev")
	main1 := gitCmd(t, bare, "rev-parse", "refs/heads/main")
	e.clock.Advance(time.Minute)
	sha, readAt2, ok, err := e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, main0, sha)
	assert.Equal(t, readAt, readAt2)
	e.sync(t, id)
	sha, readAt2, ok, err = e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, main1, sha)
	assert.Equal(t, *e.row(t, id).SyncedAt, readAt2)
	assert.Greater(t, readAt2, readAt)

	// 镜像来源的兼容判断
	ok, err = e.svc.BaselineCompatible(ctx, id, main0, main1)
	require.NoError(t, err)
	assert.True(t, ok, "镜像：快进、只改其它文件")
	dev := gitCmd(t, bare, "rev-parse", "refs/heads/dev")
	ok, err = e.svc.BaselineCompatible(ctx, id, main1, dev)
	require.NoError(t, err)
	assert.False(t, ok, "镜像：dev 从 main1 前进但改了 .oryn/setup")

	e.exec(t, `UPDATE projects SET base_branch = 'dev' WHERE id = ?`, id)
	sha, _, ok, err = e.svc.BaselineSHA(ctx, id)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, dev, sha)

	for _, b := range []string{"nope", "../main", "-x"} {
		e.exec(t, `UPDATE projects SET base_branch = ? WHERE id = ?`, b, id)
		_, _, ok, err = e.svc.BaselineSHA(ctx, id)
		require.NoError(t, err, b)
		assert.False(t, ok, "分支 %q", b)
	}
}
