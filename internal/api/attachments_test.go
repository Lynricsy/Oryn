package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStoredFileMediaRange(t *testing.T) {
	for _, tc := range []struct {
		name, mime string
		inline     bool
		want, disp string
	}{
		{"clip.MP4", "application/octet-stream", true, "video/mp4", "attachment"},
		{"voice.m4a", "audio/x-m4a", false, "audio/mp4", "attachment"},
		{"page.html", "video/mp4", true, "application/octet-stream", "attachment"},
		{"drawing.svg", "image/svg+xml", true, "application/octet-stream", "attachment"},
		{"photo.png", "image/png", true, "image/png", "inline"},
		{"download.png", "image/png", false, "application/octet-stream", "attachment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/content", nil)
			r.Header.Set("Range", "bytes=1-3")
			w := httptest.NewRecorder()
			serveStoredFile(w, r, strings.NewReader("abcdef"), tc.name, tc.mime, time.Time{}, tc.inline)
			require.Equal(t, http.StatusPartialContent, w.Code)
			assert.Equal(t, "bcd", w.Body.String())
			assert.Equal(t, "bytes 1-3/6", w.Header().Get("Content-Range"))
			assert.Equal(t, tc.want, w.Header().Get("Content-Type"))
			disp, _, _ := strings.Cut(w.Header().Get("Content-Disposition"), ";")
			assert.Equal(t, tc.disp, disp)
			assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox", w.Header().Get("Content-Security-Policy"))
		})
	}
}
