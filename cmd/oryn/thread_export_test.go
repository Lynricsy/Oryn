package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func threadExportAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := newFakeAPI(t)
	t.Setenv("ORYN_ORB", "")
	t.Setenv("ORYN_API_URL", f.srv.URL)
	t.Setenv("ORYN_API_TOKEN", "odt_test")
	return f
}

func TestThreadExportStdout(t *testing.T) {
	for _, tc := range []struct{ format, contentType, body string }{
		{"md", "text/markdown", "# 对话\n\n正文\t内容\n"},
		{"json", "application/json", `[{"seq":1,"text":"原文"}]`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			f := threadExportAPI(t)
			f.raw("GET /api/v1/threads/T-1/export", tc.contentType, tc.body)
			out, _, err := runOryn(t, "thread", "export", "T-1", "--format", tc.format)
			require.NoError(t, err)
			assert.Equal(t, tc.body, out)
			reqs := f.requests()
			require.Len(t, reqs, 1)
			assert.Equal(t, "format="+tc.format, reqs[0].RawQuery)
		})
	}
}

func TestThreadExportConfirm(t *testing.T) {
	f := threadExportAPI(t)
	const route = "GET /api/v1/threads/T-1/export"
	f.json(route, http.StatusConflict, map[string]any{
		"code": "secrets_found", "message": "检测到密钥", "scanToken": "scan-1", "untilSeq": 5,
		"scan": map[string]any{"findings": []any{map[string]any{"rule": "vault_secret", "count": 1}}, "scanned": 1, "truncated": false},
	})
	file := filepath.Join(t.TempDir(), "对话.html")
	require.NoError(t, os.WriteFile(file, []byte("原文件"), 0o600))
	args := []string{"thread", "export", "T-1", "--format", "html", "-o", file}
	out, _, err := runOryn(t, args...)
	require.ErrorContains(t, err, "--yes")
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, "secrets_found", ae.Code)
	assert.Empty(t, out)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "原文件", string(data))
	require.Len(t, f.requests(), 1, "不自动确认重试")

	const html = "<!doctype html><p>完整对话</p>"
	f.mu.Lock()
	first := f.routes[route]
	f.routes[route] = func(w http.ResponseWriter, b []byte) {
		first(w, b)
		f.raw(route, "text/html", html)
	}
	f.mu.Unlock()
	out, _, err = runOryn(t, append(args, "--yes")...)
	require.NoError(t, err)
	assert.Empty(t, out)
	data, err = os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, html, string(data))
	reqs := f.requests()
	require.Len(t, reqs, 3)
	assert.Equal(t, "format=html", reqs[1].RawQuery)
	q, err := url.ParseQuery(reqs[2].RawQuery)
	require.NoError(t, err)
	assert.Equal(t, "html", q.Get("format"))
	assert.Equal(t, "true", q.Get("acknowledgeFindings"))
	assert.Equal(t, "scan-1", q.Get("ackToken"))

	f.json(route, http.StatusConflict, map[string]any{
		"code": "secrets_found", "message": "扫描版本变化", "scanToken": "scan-2", "untilSeq": 6,
	})
	_, _, err = runOryn(t, append(args, "--yes")...)
	require.ErrorAs(t, err, &ae)
	require.Len(t, f.requests(), 5, "第二次 409 后不继续自动确认")
	data, err = os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, html, string(data))
}

func TestThreadExportFailure(t *testing.T) {
	f := threadExportAPI(t)
	f.mu.Lock()
	f.routes["GET /api/v1/threads/T-1/export"] = func(w http.ResponseWriter, _ []byte) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "半截")
	}
	f.mu.Unlock()
	file := filepath.Join(t.TempDir(), "keep.md")
	require.NoError(t, os.WriteFile(file, []byte("原文件"), 0o600))
	_, _, err := runOryn(t, "thread", "export", "T-1", "--format", "md", "-o", file)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "原文件", string(data))

	out, _, err := runOryn(t, "thread", "export", "missing", "--format", "md")
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, http.StatusNotFound, ae.Status)
	assert.NotContains(t, err.Error(), "--yes")
	assert.Empty(t, out)
}

func TestThreadExportArgs(t *testing.T) {
	f := threadExportAPI(t)
	_, _, err := runOryn(t, "thread", "export", "--format", "json")
	require.Error(t, err)
	_, _, err = runOryn(t, "thread", "export", "T-1")
	requireUsageErr(t, err)
	_, _, err = runOryn(t, "thread", "export", "T-1", "--format", "pdf")
	requireUsageErr(t, err)
	_, _, err = runOryn(t, "thread", "export", "T-1", "--format", "md", "-o", "")
	requireUsageErr(t, err)
	t.Setenv("ORYN_ORB", "1")
	t.Setenv("ORYN_API_TOKEN", "")
	_, _, err = runOryn(t, "thread", "export", "T-1", "--format", "md", "--yes")
	requireUsageErr(t, err)
	assert.Empty(t, f.requests())
}
