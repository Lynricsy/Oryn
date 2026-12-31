package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

func TestHistoricalVideoPoster(t *testing.T) {
	e := newThreadsEnv(t)
	ctx := t.Context()
	data, err := os.ReadFile("../videoposter/testdata/clip.mp4")
	require.NoError(t, err)
	sha := e.putBlob(t, data, "video/mp4")
	url := "/api/v1/blobs/" + sha + "/poster"
	code, _ := e.do("GET", url, nil)
	require.Equal(t, 404, code, "没有登记的视频不提供封面")

	tid := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	_, err = e.st.Q.InsertEntryEmbed(ctx, db.InsertEntryEmbedParams{ThreadID: tid, EntryID: "old", Target: "clip.mp4", Sha256: sha, Size: int64(len(data)), Mime: "video/mp4", CreatedAt: 1})
	require.NoError(t, err)
	resp, err := http.Get(e.srv.URL + url)
	require.NoError(t, err)
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		if _, err := videoposter.Extract(ctx, e.svc.BlobPath(sha), "video/mp4"); errors.Is(err, videoposter.ErrUnavailable) {
			t.Skip(err)
		}
	}
	require.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, "image/jpeg", resp.Header.Get("Content-Type"))
	assert.Contains(t, resp.Header.Get("Cache-Control"), "private")
	frame, err := jpeg.Decode(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, 160, frame.Bounds().Dx())
	assert.Equal(t, 90, frame.Bounds().Dy())
	r, g, b, _ := frame.At(80, 45).RGBA()
	assert.Greater(t, g, max(r, b)*3/2)
	// 后续读取不再依赖解码器，视频原件仍按原样返回。
	t.Setenv("PATH", t.TempDir())
	code, body := e.do("GET", url, nil)
	require.Equal(t, 200, code)
	_, err = jpeg.Decode(bytes.NewReader(body))
	require.NoError(t, err)
	code, body = e.do("GET", "/api/v1/blobs/"+sha, nil)
	require.Equal(t, 200, code)
	assert.Equal(t, data, body)
}

func TestLibraryVideoPoster(t *testing.T) {
	e, _ := newCoordEnv(t)
	data, err := os.ReadFile("../videoposter/testdata/clip.mp4")
	require.NoError(t, err)
	if _, err := videoposter.Extract(t.Context(), "../videoposter/testdata/clip.mp4", "video/mp4"); errors.Is(err, videoposter.ErrUnavailable) {
		t.Skip(err)
	}
	code, body := e.uploadFile("recording.mp4", "", data)
	require.Equal(t, 201, code)
	var f apigen.AssistantFile
	require.NoError(t, json.Unmarshal(body, &f))
	url := "/api/v1/assistant/files/" + f.ID
	code, body = e.do("GET", url+"/poster", nil)
	require.Equal(t, 200, code)
	_, err = jpeg.Decode(bytes.NewReader(body))
	require.NoError(t, err)
	code, _ = e.do("DELETE", url, nil)
	require.Equal(t, 204, code)
	code, _ = e.do("GET", url+"/poster", nil)
	assert.Equal(t, 404, code)
}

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
			sha := e.putBlob(t, data, c.sniffed)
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
