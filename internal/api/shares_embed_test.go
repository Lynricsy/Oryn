package api_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M51：分享页的公开 blob 接口放行范围内公开助手消息登记的快照，登记为视频的按 video/mp4 内联；没有登记也没有引用的 blob 404。
func TestPublicShareEmbedBlob(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	const tid = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, Title: "media", TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	video, stray := strings.Repeat("e", 64), strings.Repeat("f", 64)
	th := shareBlobThreads{blobs: map[string]db.Blob{}, paths: map[string]string{}}
	for _, sha := range []string{video, stray} {
		p := filepath.Join(dir, "blob-"+sha[:1])
		require.NoError(t, os.WriteFile(p, []byte("video-bytes"), 0o600))
		require.NoError(t, os.WriteFile(p+".poster.jpg", []byte("cached-jpeg-"+sha), 0o600))
		th.blobs[sha], th.paths[sha] = db.Blob{Sha256: sha, Mime: "application/octet-stream", CreatedAt: 1}, p
	}
	payload := `{"type":"message","id":"a1","message":{"role":"assistant","content":[{"type":"text","text":"![demo](/tmp/demo.mp4)"}]}}`
	_, err = st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: tid, File: "s.jsonl", EntryID: "a1", Type: "message", Payload: []byte(payload)})
	require.NoError(t, err)
	_, err = st.Q.InsertEntryEmbed(ctx, db.InsertEntryEmbedParams{ThreadID: tid, EntryID: "a1", Target: "/tmp/demo.mp4", Sha256: video, Size: 11, Mime: "video/mp4", CreatedAt: 1})
	require.NoError(t, err)
	leaf := "a1"
	require.NoError(t, st.Q.SetThreadLeaf(ctx, db.SetThreadLeafParams{LeafEntryID: &leaf, ID: tid}))

	svc := share.New(share.Config{PublicURL: h2PublicURL}, st, th, nopShareHub{}, nil, nil, nil)
	sh, err := svc.Create(ctx, tid, share.CreateParams{Mode: apigen.ShareModeSnapshot})
	require.NoError(t, err)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = h2PublicURL, dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Shares = &api.ShareDeps{Service: svc}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/api/v1/public/shares/" + sh.Slug + "/blobs/" + video)
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "video-bytes", string(body))
	assert.Equal(t, "video/mp4", resp.Header.Get("Content-Type"))
	assert.Equal(t, "inline", resp.Header.Get("Content-Disposition"))
	assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))

	resp, err = http.Get(srv.URL + "/api/v1/public/shares/" + sh.Slug + "/blobs/" + stray)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "没有登记也没有引用")

	// 即使磁盘上已有封面，也要先检查该分享能否读原视频。
	_, err = st.Q.InsertEntryEmbed(ctx, db.InsertEntryEmbedParams{ThreadID: tid, EntryID: "hidden", Target: "other.mp4", Sha256: stray, Size: 11, Mime: "video/mp4", CreatedAt: 1})
	require.NoError(t, err)
	for _, sha := range []string{video, stray} {
		resp, err = http.Get(srv.URL + "/api/v1/public/shares/" + sh.Slug + "/blobs/" + sha + "/poster")
		require.NoError(t, err)
		body, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
		if sha == video {
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "image/jpeg", resp.Header.Get("Content-Type"))
			assert.Equal(t, "cached-jpeg-"+sha, string(body))
		} else {
			assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		}
	}
}
