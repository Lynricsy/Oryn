package api_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M51：条目快照登记为视频、音频的 blob 按登记类型内联（探测认不出 mov 等容器），可按 Range 拖动；
// 登记为 SVG 或没有登记的仍按附件下载。
func TestGetBlobInlinesRegisteredMedia(t *testing.T) {
	e := newThreadsEnv(t)
	ctx := context.Background()
	tid := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, TitleSource: "auto", State: "idle",
		SessionDir: "/home/user/.oryn/threads/" + tid, CreatedAt: 1, UpdatedAt: 1}))
	cases := []struct {
		name, sniffed, registered, ctype, disp string
	}{
		{"mp4", "video/mp4", "video/mp4", "video/mp4", "inline"},
		{"mov sniffed as octet-stream", "application/octet-stream", "video/quicktime", "video/quicktime", "inline"},
		{"ogg audio", "application/ogg", "audio/ogg", "audio/ogg", "inline"},
		{"svg stays attachment", "text/xml; charset=utf-8", "image/svg+xml", "application/octet-stream", "attachment"},
		{"unregistered video", "video/mp4", "", "application/octet-stream", "attachment"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := []byte("media bytes of " + c.name)
			sum := sha256.Sum256(data)
			sha := hex.EncodeToString(sum[:])
			path := filepath.Join(e.dir, "data", "blobs", sha[:2], sha)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, data, 0o600))
			require.NoError(t, e.st.Q.InsertBlob(ctx, db.InsertBlobParams{Sha256: sha, Size: int64(len(data)), Mime: c.sniffed, CreatedAt: 1}))
			if c.registered != "" {
				_, err := e.st.Q.InsertEntryEmbed(ctx, db.InsertEntryEmbedParams{ThreadID: tid, EntryID: "a1", Target: c.name, Sha256: sha,
					Size: int64(len(data)), Mime: c.registered, CreatedAt: 1})
				require.NoError(t, err)
			}
			req, err := http.NewRequest("GET", e.srv.URL+"/api/v1/blobs/"+sha, nil)
			require.NoError(t, err)
			req.Header.Set("Range", "bytes=0-4")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusPartialContent, resp.StatusCode)
			assert.Equal(t, data[:5], b)
			assert.Equal(t, c.ctype, resp.Header.Get("Content-Type"))
			assert.Equal(t, c.disp, resp.Header.Get("Content-Disposition"))
			assert.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
		})
	}
}
