package orbdrt

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 轻量 status（后台改动提示）：不读未跟踪文件（无行数、不判二进制），不做重命名检测；已跟踪文件照给行数。
func TestGitStatusLight(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	writeFile(t, filepath.Join(f.repo, "blob.bin"), "\x00\x01")

	full := filesByPath(statusOf(t, o, url.Values{"scope": {"uncommitted"}}))
	require.NotNil(t, full["new.txt"].Additions)
	assert.True(t, full["blob.bin"].Binary)
	assert.Contains(t, full, "renamed.txt")
	assert.NotContains(t, full, "old.txt")

	light := filesByPath(statusOf(t, o, url.Values{"scope": {"uncommitted"}, "light": {"1"}}))
	require.Contains(t, light, "new.txt")
	assert.Nil(t, light["new.txt"].Additions, "未跟踪文件不读内容")
	assert.Nil(t, light["new.txt"].ContentVersion)
	assert.Nil(t, light["a.txt"].ContentVersion)
	assert.False(t, light["blob.bin"].Binary, "未跟踪文件不读内容")
	assert.Equal(t, apigen.GitFileChangeStatusDeleted, light["old.txt"].Status, "不做重命名检测")
	assert.Equal(t, apigen.GitFileChangeStatusAdded, light["renamed.txt"].Status)
	require.NotNil(t, light["a.txt"].Additions, "已跟踪文件照给行数")
	assert.Equal(t, 1, *light["a.txt"].Additions)

	var e apigen.Error
	o.json("GET", "/git/status", url.Values{"light": {"maybe"}}, nil, 400, &e)
}

// 未跟踪文件数行的读取总量有预算：用完后其余文件只列路径；ctx 取消时停在下一个文件前。
func TestUntrackedReadBudget(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	repo := filepath.Join(rt.home, "budget")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	gitIn(t, rt.home, repo, "init", "-q")
	const n = untrackedReadBudget/(1<<20) + 8
	for i := range n {
		f, err := os.Create(filepath.Join(repo, "f"+strconv.Itoa(i)))
		require.NoError(t, err)
		require.NoError(t, f.Truncate(1<<20)) // 全 0 的稀疏文件：读了就判为二进制
		require.NoError(t, f.Close())
	}
	ut, err := rt.untracked(context.Background(), repo, maxGitFiles, true)
	require.NoError(t, err)
	require.Len(t, ut.files, n)
	read := 0
	for _, c := range ut.files {
		if c.Binary {
			read++
		}
	}
	assert.Equal(t, untrackedReadBudget/(1<<20), read, "读满预算即停")

	ut, err = rt.untracked(context.Background(), repo, maxGitFiles, false)
	require.NoError(t, err)
	for _, c := range ut.files {
		assert.False(t, c.Binary)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = rt.untracked(ctx, repo, maxGitFiles, true)
	assert.Error(t, err)
}

// blockingRun 是计数的 status 计算：等 release 关闭或 ctx 取消。
func blockingRun(runs *atomic.Int32, release <-chan struct{}, cancelled chan<- struct{}) func(context.Context) (apigen.GitStatus, error) {
	return func(ctx context.Context) (apigen.GitStatus, error) {
		runs.Add(1)
		select {
		case <-release:
			return apigen.GitStatus{Repo: true}, nil
		case <-ctx.Done():
			if cancelled != nil {
				close(cancelled)
			}
			return apigen.GitStatus{}, ctx.Err()
		}
	}
}

func waiters(f *gitStatusFlights) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, fl := range f.flights {
		n += fl.waiters
	}
	return n
}

// 同参数的并发请求合并成一次计算。
func TestGitStatusFlightsMerge(t *testing.T) {
	var f gitStatusFlights
	var runs atomic.Int32
	release := make(chan struct{})
	run := blockingRun(&runs, release, nil)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			res, err := f.do(context.Background(), "k", false, run)
			assert.NoError(t, err)
			assert.True(t, res.Repo)
		})
	}
	require.Eventually(t, func() bool { return waiters(&f) == 5 }, 5*time.Second, time.Millisecond)
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), runs.Load())

	// 完整 status 不复用已完成的结果；轻量的在 TTL 内复用
	_, _ = f.do(context.Background(), "k", false, run)
	assert.Equal(t, int32(2), runs.Load())
	_, _ = f.do(context.Background(), "l", true, run)
	_, _ = f.do(context.Background(), "l", true, run)
	assert.Equal(t, int32(3), runs.Load())
}

// 全部等待者离开时取消在途计算；换代后的请求不加入换代前开始的计算。
func TestGitStatusFlightsCancelAndInvalidate(t *testing.T) {
	var f gitStatusFlights
	var runs atomic.Int32
	cancelled := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := f.do(ctx, "k", false, blockingRun(&runs, nil, cancelled))
		done <- err
	}()
	require.Eventually(t, func() bool { return runs.Load() == 1 }, 5*time.Second, time.Millisecond)
	cancel()
	assert.ErrorIs(t, <-done, context.Canceled)
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("等待者都离开后计算没有取消")
	}

	release := make(chan struct{})
	run := blockingRun(&runs, release, nil)
	first := make(chan struct{})
	go func() {
		_, _ = f.do(context.Background(), "k", false, run)
		close(first)
	}()
	require.Eventually(t, func() bool { return runs.Load() == 2 }, 5*time.Second, time.Millisecond)
	f.invalidate()
	second := make(chan struct{})
	go func() {
		_, _ = f.do(context.Background(), "k", false, run)
		close(second)
	}()
	require.Eventually(t, func() bool { return runs.Load() == 3 }, 5*time.Second, time.Millisecond, "换代后另起一份")
	close(release)
	<-first
	<-second
}

// 同时在算的份数有上限：超出的在排队，不会多起 git。
func TestGitStatusFlightsBounded(t *testing.T) {
	var f gitStatusFlights
	var runs atomic.Int32
	release := make(chan struct{})
	run := blockingRun(&runs, release, nil)
	var wg sync.WaitGroup
	for i := range maxStatusRuns + 3 {
		wg.Go(func() { _, _ = f.do(context.Background(), strconv.Itoa(i), false, run) })
	}
	require.Eventually(t, func() bool { return waiters(&f) == maxStatusRuns+3 }, 5*time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(maxStatusRuns), runs.Load())
	close(release)
	wg.Wait()
	assert.Equal(t, int32(maxStatusRuns+3), runs.Load())
}
