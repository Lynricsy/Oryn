package orbdrt

import (
	"context"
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
)

// errAfterCtx 在 Err 被调用 n 次之后报 Canceled：让复制在确定的位置中途被取消。
type errAfterCtx struct {
	context.Context
	n atomic.Int32
}

func (c *errAfterCtx) Err() error {
	if c.n.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

func writeCopySrc(t *testing.T, dir string, files int) {
	t.Helper()
	for i := range files {
		p := filepath.Join(dir, fmt.Sprintf("d%d", i%4), fmt.Sprintf("f%03d.jsonl", i))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(strings.Repeat("x", 100)), 0o644))
	}
}

func stagingLeft(t *testing.T, parent, base string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(parent, "."+base+".copy-*"))
	require.NoError(t, err)
	return m
}

// 复制中途取消：返回取消错误，已存在的目标原样保留，暂存目录被删除——不会发布半份目标。
func TestCopyTreeStagedCancelPublishesNothing(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeCopySrc(t, src, 60)
	require.NoError(t, os.MkdirAll(dst, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dst, "old.jsonl"), []byte("old"), 0o644))

	ctx := &errAfterCtx{Context: context.Background()}
	ctx.n.Store(20)
	err := copyTreeStaged(ctx, src, dst)
	require.ErrorIs(t, err, context.Canceled)
	ents, err := os.ReadDir(dst)
	require.NoError(t, err)
	require.Len(t, ents, 1)
	assert.Equal(t, "old.jsonl", ents[0].Name(), "目标保持原样")
	assert.Empty(t, stagingLeft(t, root, "dst"), "暂存目录已删除")

	// 不存在的目标被取消时也不会出现
	ctx2 := &errAfterCtx{Context: context.Background()}
	ctx2.n.Store(20)
	require.ErrorIs(t, copyTreeStaged(ctx2, src, filepath.Join(root, "fresh")), context.Canceled)
	assert.NoDirExists(t, filepath.Join(root, "fresh"))
	assert.Empty(t, stagingLeft(t, root, "fresh"))

	// 完整复制：整体替换旧目标，遗留的暂存目录被清掉
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".dst.copy-stale"), 0o755))
	require.NoError(t, copyTreeStaged(context.Background(), src, dst))
	assert.NoFileExists(t, filepath.Join(dst, "old.jsonl"))
	assert.FileExists(t, filepath.Join(dst, "d1", "f001.jsonl"))
	assert.Empty(t, stagingLeft(t, root, "dst"))
}

// 同一目标的并发请求（例如控制面重连后从新 link 发来的重试）加入在途复制，只执行一次。
func TestTreeCopierSingleFlight(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	tc := &treeCopier{linger: time.Hour, run: func(ctx context.Context, _, _ string) error {
		runs.Add(1)
		<-release
		return nil
	}}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() { errs <- tc.do(context.Background(), context.Background(), "/src", "/dst") })
	}
	require.Eventually(t, func() bool {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		return tc.flights["/dst"] != nil && tc.flights["/dst"].waiters == 2
	}, 5*time.Second, 5*time.Millisecond)
	// 同一目标、不同的源：不排队，直接报 busy
	assert.Error(t, tc.do(context.Background(), context.Background(), "/other", "/dst"))
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}
	assert.EqualValues(t, 1, runs.Load())
}

// 全部等待者离开后，复制在 linger 之后被取消；linger 之内到来的请求接上在途复制。
func TestTreeCopierCancelsWhenAbandoned(t *testing.T) {
	var runs atomic.Int32
	stopped := make(chan error, 1)
	tc := &treeCopier{linger: 100 * time.Millisecond, run: func(ctx context.Context, _, _ string) error {
		runs.Add(1)
		<-ctx.Done()
		stopped <- ctx.Err()
		return ctx.Err()
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	assert.ErrorIs(t, tc.do(context.Background(), ctx, "/src", "/dst"), context.Canceled)

	// linger 之内的重试加入同一份复制；它也放弃后，复制才被取消
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	assert.ErrorIs(t, tc.do(context.Background(), ctx2, "/src", "/dst"), context.DeadlineExceeded)
	select {
	case err := <-stopped:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("abandoned copy was not canceled")
	}
	assert.EqualValues(t, 1, runs.Load())
}
