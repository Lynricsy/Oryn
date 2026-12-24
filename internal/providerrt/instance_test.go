package providerrt

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestInstanceLock(t *testing.T) {
	dir := t.TempDir()
	a, err := openInstanceLock(dir, "opv_x", "a")
	require.NoError(t, err)
	assert.Empty(t, a.replaces)
	_, err = openInstanceLock(dir, "opv_x", "b")
	require.Error(t, err, "a 还在运行，不能当它已经结束")
	other, err := openInstanceLock(dir, "opv_y", "c")
	require.NoError(t, err, "别的令牌互不相干")
	assert.Empty(t, other.replaces)

	a.close()
	b, err := openInstanceLock(dir, "opv_x", "b")
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, b.replaces)
	b.close() // 还没连上控制面就又结束了
	d, err := openInstanceLock(dir, "opv_x", "d")
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, d.replaces, "没申报成的一直带着")
	d.settle("d")
	d.close()
	e, err := openInstanceLock(dir, "opv_x", "e")
	require.NoError(t, err)
	assert.Equal(t, []string{"d"}, e.replaces)
}

// stuckDriver 执行任务时停住，直到 release。
type stuckDriver struct {
	recDriver
	started chan struct{}
	release chan struct{}
}

func (d *stuckDriver) Exec(ctx context.Context, j Job, out io.Writer) (*apigen.JobResult, error) {
	d.started <- struct{}{}
	<-d.release
	return nil, nil
}

// deadAfter 模拟进程被强杀：之后只有已经在路上的完成回报还会到，别的请求都发不出。
type deadAfter struct{ dead atomic.Bool }

func (d *deadAfter) RoundTrip(req *http.Request) (*http.Response, error) {
	if d.dead.Load() && !strings.HasSuffix(req.URL.Path, "/complete") {
		return nil, errors.New("killed")
	}
	return http.DefaultTransport.RoundTrip(req)
}

// 执行到一半进程被强杀，新进程连上后立即重做；旧进程迟到的回报不算数。
func TestRunnerTakesOverKilledInstance(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	q := jobs.New(st)
	tok, provID := ids.Token("opv"), ids.New("prov")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: provID, Name: "p", TokenHash: ids.Hash(tok), CreatedAt: 1}))
	srv := httptest.NewServer(q.Handler())
	t.Cleanup(srv.Close)
	j, err := q.Enqueue(ctx, provID, "", jobs.OpDeleteSnapshot, apigen.JobDeleteSnapshotParams{SnapshotID: "snap-1"})
	require.NoError(t, err)

	dir := t.TempDir()
	old := &stuckDriver{started: make(chan struct{}, 1), release: make(chan struct{})}
	net := &deadAfter{}
	r1 := &Runner{URL: srv.URL, Token: tok, Driver: old, ClaimWait: time.Second, StateDir: dir, HTTP: &http.Client{Transport: net}}
	done1 := make(chan error, 1)
	go func() { done1 <- r1.Run(ctx) }()
	<-old.started
	net.dead.Store(true)
	time.Sleep(1200 * time.Millisecond) // 让它已经发出的长轮询先结束
	r1.helloMu.Lock()
	r1.lock.close() // 进程结束时内核放开锁
	r1.helloMu.Unlock()

	next := &recDriver{}
	r2 := &Runner{URL: srv.URL, Token: tok, Driver: next, ClaimWait: time.Second, StateDir: dir}
	done2 := make(chan error, 1)
	start := time.Now()
	go func() { done2 <- r2.Run(ctx) }()
	wctx, wcancel := context.WithTimeout(ctx, 20*time.Second)
	defer wcancel()
	got, err := q.Wait(wctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StateSucceeded, got.State)
	assert.EqualValues(t, 2, got.ClaimGen)
	assert.Less(t, time.Since(start), 10*time.Second, "不等 45 秒连接租约与 6 分钟认领租约")

	close(old.release)
	time.Sleep(200 * time.Millisecond)
	row, err := st.Q.GetJob(ctx, j.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, row.ClaimGen, "旧进程迟到的回报没有改动结果")
	cancel()
	require.NoError(t, <-done1)
	require.NoError(t, <-done2)
}

// 控制面停得比几次重试更久：做完的结果留着，等它回来再交，不丢掉重做。
func TestRunnerReportsAfterLongOutage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	q := jobs.New(st)
	tok, provID := ids.Token("opv"), ids.New("prov")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: provID, Name: "p", TokenHash: ids.Hash(tok), CreatedAt: 1}))
	var refused atomic.Int32
	h := q.Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/complete") && refused.Add(1) <= 6 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	j, err := q.Enqueue(ctx, provID, "", jobs.OpDeleteSnapshot, apigen.JobDeleteSnapshotParams{SnapshotID: "snap-1"})
	require.NoError(t, err)
	r := &Runner{URL: srv.URL, Token: tok, Driver: &recDriver{}, ClaimWait: time.Second}
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	wctx, wcancel := context.WithTimeout(ctx, 60*time.Second)
	defer wcancel()
	got, err := q.Wait(wctx, j.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StateSucceeded, got.State)
	assert.EqualValues(t, 1, got.ClaimGen, "没有重做")
	cancel()
	require.NoError(t, <-done)
}
