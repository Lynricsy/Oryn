package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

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
