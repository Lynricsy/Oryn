package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestCloseWaitsForShareOpens(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	require.NoError(t, err)
	defer st.Close()
	s := &Server{Share: share.New(share.Config{}, st, nil, nil, nil, nil, nil)}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.startShare(ctx)
		synctest.Wait() // 首轮扫描结束，之后的访问只能由退出收尾写入。
		const slug = "0123456789abcdef0123456789abcdef"
		require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
			Kind: "work", ID: "T-1", TitleSource: "auto", State: "idle", SessionDir: "/tmp/test",
		}))
		require.NoError(t, st.Q.InsertThreadShare(ctx, db.InsertThreadShareParams{
			ID: "S", ThreadID: "T-1", Slug: slug, Mode: "live",
		}))
		for range 3 {
			page, err := s.Share.PublicEntries(ctx, slug, 0, 0)
			require.NoError(t, err)
			page.Release()
		}

		// 占住唯一写连接，让取消与最后一批入库之间的窗口确定地保持打开。
		conn, err := st.DB.Conn(ctx)
		require.NoError(t, err)
		s.closers = append(s.closers, cancel)
		done := make(chan struct{})
		go func() {
			s.Close()
			close(done)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Error("最后一批访问还在等写连接，Close 已经返回")
		default:
		}
		require.NoError(t, conn.Close())
		<-done
		row, err := st.Reader().GetThreadShare(t.Context(), "S")
		require.NoError(t, err)
		assert.Equal(t, int64(3), row.Opens)
	})
}

func TestShareCloseBounded(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	require.NoError(t, err)
	defer st.Close()
	s := &Server{Share: share.New(share.Config{}, st, nil, nil, nil, nil, nil)}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.startShare(ctx)
		synctest.Wait()
		// 故意让 Run 保持运行，关库不能无限等它。只推进虚拟时钟。
		start := time.Now()
		s.Close()
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

// 供应端一直在长轮询等任务（认领任务与停机文件两条）。控制面停机不陪它们等：否则每次升级都多断开约 10 秒。
func TestShutdownDoesNotWaitForLongPolls(t *testing.T) {
	st, err := store.Open(t.Context(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tok := ids.Token("opv")
	require.NoError(t, st.Q.CreateProvider(t.Context(), db.CreateProviderParams{ID: ids.New("prov"), Name: "p", TokenHash: ids.Hash(tok), CreatedAt: 1}))
	q := jobs.New(st)
	s := &Server{Config: config.Orynd{Listen: []string{"127.0.0.1:0"}}, Jobs: q, Handler: q.Handler()}
	ls, err := s.Listen()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- s.Serve(ctx, ls) }()

	base := "http://" + ls.Plain[0].Addr().String()
	post := func(path string, body any) int {
		raw, err := json.Marshal(body)
		assert.NoError(t, err)
		req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(raw))
		assert.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if !assert.NoError(t, err) {
			return 0
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, http.StatusOK, post("/provider/v1/hello", apigen.ProviderHelloRequest{InstanceID: "i", Driver: "docker"}))
	polls := make(chan int, 2)
	for _, path := range []string{"/provider/v1/jobs/claim", "/provider/v1/fs/claim"} {
		go func() { polls <- post(path, map[string]any{"instanceId": "i", "waitSeconds": 30}) }()
	}
	time.Sleep(300 * time.Millisecond) // 两条都已在等

	start := time.Now()
	cancel()
	require.NoError(t, <-served)
	assert.Less(t, time.Since(start), 5*time.Second)
	for range 2 {
		assert.Equal(t, http.StatusNoContent, <-polls)
	}
}
