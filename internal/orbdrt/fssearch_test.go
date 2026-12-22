package orbdrt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func searchRuntime(t *testing.T) *Runtime {
	t.Helper()
	home := t.TempDir()
	r := &Runtime{home: home, bins: newBinResolver(os.Getenv("PATH"), home)}
	setWorkdir(r, filepath.Join(home, "work"))
	require.NoError(t, os.Mkdir(r.currentWorkdir(), 0o755))
	return r
}

func fsSearch(t *testing.T, r *Runtime, query string, status int, out any) {
	t.Helper()
	w := httptest.NewRecorder()
	r.localHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fs/search?"+query, nil))
	require.Equal(t, status, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), out))
}

func TestFsSearchScope(t *testing.T) {
	r := searchRuntime(t)
	r.bins = binResolver{}
	for _, q := range []string{"path=../other", "path=a/../../other", "path=/etc", "path=abc%00", "root=relative"} {
		var e apigen.Error
		fsSearch(t, r, "q=x&"+q, 400, &e)
		require.Equal(t, "invalid_path", e.Code, q)
	}
	var e apigen.Error
	fsSearch(t, r, "q=x&root=~/work&mount=other", 400, &e)
	require.Equal(t, "invalid_request", e.Code)
	fsSearch(t, r, "q=x&mount=../bad", 400, &e)
	require.Equal(t, "invalid_request", e.Code)
	fsSearch(t, r, "q=x", 501, &e)
	require.Equal(t, "rg_unavailable", e.Code)
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(r.home, filepath.Join(r.currentWorkdir(), "out")))
		fsSearch(t, r, "q=x&path=out", 400, &e)
		require.Equal(t, "invalid_path", e.Code)
	}
}

func TestFsSearch(t *testing.T) {
	r := searchRuntime(t)
	if _, err := r.bins.look("rg"); err != nil {
		t.Skip(err)
	}
	dir := r.currentWorkdir()
	writeFile(t, filepath.Join(dir, ".gitignore"), "*.log\n")
	writeFile(t, filepath.Join(dir, "src", "ignored.log"), "--help\n")
	writeFile(t, filepath.Join(dir, "src", "new.txt"), "first\n中--help --help\r\n--HELP\na.b\naxb\n")
	writeFile(t, filepath.Join(dir, "other"), "--help\n")
	search := func(q string) apigen.ContentSearchResult {
		var result apigen.ContentSearchResult
		fsSearch(t, r, q, 200, &result)
		return result
	}
	out := search("q=--help&path=src&limit=2")
	require.False(t, out.Truncated)
	require.Equal(t, []apigen.ContentSearchFile{{Path: "src/new.txt", Matches: []apigen.ContentSearchMatch{
		{Line: 2, Col: 4, Text: "中--help --help"}, {Line: 3, Col: 1, Text: "--HELP"},
	}}}, out.Files)
	require.Len(t, search("q=--help&case=true&root=~/work/src").Files[0].Matches, 1)
	require.True(t, search("q=--help&limit=2").Truncated)
	require.Len(t, search("q=a.b").Files[0].Matches, 1)
	require.Len(t, search("q=a.b&regex=1").Files[0].Matches, 2)
	require.Equal(t, []apigen.ContentSearchFile{}, search("q=absent").Files)
	var e apigen.Error
	fsSearch(t, r, "q=%5B&regex=true", 400, &e)
	require.Equal(t, "invalid_request", e.Code)

	long := strings.Repeat("狐", 401)
	writeFile(t, filepath.Join(r.linkedMountDir("lib"), "data"), long+"\n"+strings.Repeat("狐\n", 1000))
	q := "mount=lib&q=" + url.QueryEscape("狐")
	out = search(q)
	require.True(t, out.Truncated)
	require.Len(t, out.Files[0].Matches, 200)
	require.Equal(t, strings.Repeat("狐", 400), out.Files[0].Matches[0].Text)
	out = search(q + "&limit=1001")
	require.True(t, out.Truncated)
	require.Len(t, out.Files[0].Matches, 1000)
}

func TestFsSearchCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 POSIX 进程报告 PID 并阻塞")
	}
	r := searchRuntime(t)
	bin := t.TempDir()
	r.bins = newBinResolver(bin, "")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "rg"), []byte("#!/bin/sh\necho $$ >pid\nexec /bin/sleep 60\n"), 0o755))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/fs/search?q=x", nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.localHandler().ServeHTTP(httptest.NewRecorder(), req)
	}()
	var pid int
	require.Eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(r.currentWorkdir(), "pid"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	}, 3*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("请求取消后搜索仍在执行")
	}
	p, err := os.FindProcess(pid)
	require.NoError(t, err)
	defer p.Release()
	require.Error(t, p.Signal(syscall.Signal(0)), "rg 进程仍在运行")
}
