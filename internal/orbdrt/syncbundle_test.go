package orbdrt

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeGitRuntime 返回只认 dir 下假 git 的最小 Runtime（不起服务）。script 是假 git 的 sh 脚本体；
// 它收到的参数与真 git 相同（$2 是 -C 的目录）。
func fakeGitRuntime(t *testing.T, script string) (*Runtime, string) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+script), 0o755))
	work := t.TempDir()
	return &Runtime{home: t.TempDir(), bins: newBinResolver(bin, "")}, work
}

// procGone 报告 pid 已不存在或只剩僵尸。
func procGone(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	return i >= 0 && len(s) > i+2 && s[i+2] == 'Z'
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	}, 10*time.Second, 10*time.Millisecond)
	return pid
}

// 假 git 像 bundle create 一样把输出交给后代（pack-objects）写，自己只等它：只杀 git 本身时后代继续写、
// 还占着输出管道。取消后整个进程组必须结束，半成品文件被删掉。
func TestSyncBundleCancelKillsGroupAndRemovesPart(t *testing.T) {
	r, work := fakeGitRuntime(t, `sh -c 'echo $$ > "$1/child.pid"; while :; do printf x; sleep 0.01; done' sh "$2" &
wait
`)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := r.syncBundle(ctx, work, nil)
		done <- err
	}()
	pid := readPid(t, filepath.Join(work, "child.pid"))
	parts, _ := filepath.Glob(filepath.Join(r.tmpDir(), "sync-*.bundle"+syncBundlePart))
	require.Len(t, parts, 1, "打包写入独立的临时文件")
	cancel()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("取消后 syncBundle 没有返回（后代仍占着输出管道）")
	}
	assert.Eventually(t, func() bool { return procGone(pid) }, 5*time.Second, 10*time.Millisecond, "后代进程随进程组被杀")
	left, _ := filepath.Glob(filepath.Join(r.tmpDir(), "sync-*"))
	assert.Empty(t, left, "半成品已删除")
}

// 写入超过上限时当场杀掉整组，而不是等打完再看大小。
func TestGitBundleToStopsAtLimit(t *testing.T) {
	r, work := fakeGitRuntime(t, `sh -c 'echo $$ > "$1/child.pid"; exec yes' sh "$2" &
wait
`)
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	require.NoError(t, err)
	defer f.Close()
	start := time.Now()
	_, err = r.gitBundleTo(context.Background(), work, f, 64<<10, nil)
	require.ErrorIs(t, err, errBundleLimit)
	assert.Less(t, time.Since(start), 10*time.Second)
	fi, err := f.Stat()
	require.NoError(t, err)
	assert.LessOrEqual(t, fi.Size(), int64(64<<10+1))
	pid := readPid(t, filepath.Join(work, "child.pid"))
	assert.Eventually(t, func() bool { return procGone(pid) }, 5*time.Second, 10*time.Millisecond)
}

// 回收：半成品（.part、旧版的 .lock）总是删，过期 bundle 删，新的留下；启动时全部删。
func TestSweepSyncBundles(t *testing.T) {
	r := &Runtime{home: t.TempDir()}
	require.NoError(t, os.MkdirAll(r.tmpDir(), 0o700))
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(r.tmpDir(), name)
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
		at := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(p, at, at))
		return p
	}
	part := mk("sync-0000000000000001.bundle.part", 0)
	lock := mk("sync-0000000000000002.bundle.lock", 0)
	old := mk("sync-0000000000000003.bundle", syncBundleTTL+time.Minute)
	fresh := mk("sync-0000000000000004.bundle", 0)
	other := mk("upload-keep", 0)
	r.sweepSyncBundles(false)
	assert.NoFileExists(t, part)
	assert.NoFileExists(t, lock)
	assert.NoFileExists(t, old)
	assert.FileExists(t, fresh)
	assert.FileExists(t, other)
	r.sweepSyncBundles(true)
	assert.NoFileExists(t, fresh)
	assert.FileExists(t, other)
}

// 总预算：不够一个单个上限时回收足够旧的 bundle；刚建的不动，此时可写字节数只剩预算余量。
func TestSyncBundleRoomBudget(t *testing.T) {
	r := &Runtime{home: t.TempDir()}
	require.NoError(t, os.MkdirAll(r.tmpDir(), 0o700))
	mk := func(name string, size int64, age time.Duration) string {
		p := filepath.Join(r.tmpDir(), name)
		f, err := os.Create(p)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(size)) // 稀疏文件：只占名义大小
		require.NoError(t, f.Close())
		at := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(p, at, at))
		return p
	}
	const big = 900 << 20
	a := mk("sync-000000000000000a.bundle", big, 3*time.Minute)
	b := mk("sync-000000000000000b.bundle", big, 2*time.Minute)
	assert.Equal(t, int64(maxSyncBundle), r.syncBundleRoom())
	assert.NoFileExists(t, a, "最旧的被回收")
	assert.FileExists(t, b)

	// b 已够旧可回收，c、d 刚建：回收 b 后仍不够一个单个上限，只能写预算余量
	c := mk("sync-000000000000000c.bundle", big, 0)
	d := mk("sync-000000000000000d.bundle", 1000<<20, 0)
	assert.Equal(t, int64(syncBundleBudget-big-1000<<20), r.syncBundleRoom())
	assert.NoFileExists(t, b)
	assert.FileExists(t, c)
	assert.FileExists(t, d)
}
