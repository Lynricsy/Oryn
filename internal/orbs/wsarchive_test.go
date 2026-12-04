package orbs

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M39 S3：工作区归档三条路由的薄封装：特性检查先于请求，路径与查询串、分块上传、trailer、{code, message} 错误。
func TestWorkspaceArchiveCalls(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var seen []string
	var uploaded string
	drv := newFakeDriver()
	drv.features = []string{FeatureFS, FeatureWorkspaceArchive}
	drv.fs = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/workspace/export":
			w.Header().Set("Trailer", WorkspaceManifestTrailer)
			_, _ = io.WriteString(w, "tar-bytes")
			w.Header().Set(WorkspaceManifestTrailer, "bWFuaWZlc3Q=")
		case "/workspace/import":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploaded = string(b)
			mu.Unlock()
			if r.ContentLength != -1 || r.Header.Get("Content-Type") != "application/x-tar" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(apigen.WorkspaceImportResult{Files: 3, Bytes: 9, SetupInputsChanged: true})
		case "/workspace/inspect":
			if r.URL.Query().Get("thread") == "T-busy" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"code":"session_missing","message":"no session"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(apigen.WorkspaceInspect{Mode: apigen.WorkspaceArchiveGit, Head: "ref:refs/heads/main"})
		}
	})
	h := newHarness(t, drv, nil, nil)
	orb, _ := h.readyOrb(drv, "")

	resp, err := h.svc.WorkspaceExport(ctx, orb.ID, []string{"T-a", "T-b"})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "tar-bytes", string(body))
	assert.Equal(t, "bWFuaWZlc3Q=", resp.Trailer.Get(WorkspaceManifestTrailer))

	res, err := h.svc.WorkspaceImport(ctx, orb.ID, strings.NewReader("archive"))
	require.NoError(t, err)
	assert.Equal(t, apigen.WorkspaceImportResult{Files: 3, Bytes: 9, SetupInputsChanged: true}, res)

	ins, err := h.svc.WorkspaceInspect(ctx, orb.ID, []string{"T-a"}, true)
	require.NoError(t, err)
	assert.Equal(t, "ref:refs/heads/main", ins.Head)

	_, err = h.svc.WorkspaceInspect(ctx, orb.ID, []string{"T-busy"}, false)
	var oe *OrbdError
	require.ErrorAs(t, err, &oe)
	assert.Equal(t, OrbdError{Status: http.StatusBadRequest, Code: "session_missing", Message: "no session"}, *oe)

	mu.Lock()
	assert.Equal(t, []string{
		"GET /workspace/export?thread=T-a&thread=T-b",
		"PUT /workspace/import",
		"GET /workspace/inspect?entries=1&thread=T-a",
		"GET /workspace/inspect?thread=T-busy",
	}, seen)
	assert.Equal(t, "archive", uploaded)
	mu.Unlock()

	// 无 link → ErrOrbNotReady；hello 不含 workspace-archive → ErrOrbdOutdated，都不发请求
	_, err = h.svc.WorkspaceExport(ctx, "orb-missing", nil)
	assert.ErrorIs(t, err, ErrOrbNotReady)
	drv.mu.Lock()
	drv.features = []string{FeatureFS}
	drv.mu.Unlock()
	old, _ := h.readyOrb(drv, "")
	_, err = h.svc.WorkspaceExport(ctx, old.ID, nil)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	_, err = h.svc.WorkspaceImport(ctx, old.ID, strings.NewReader("x"))
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	_, err = h.svc.WorkspaceInspect(ctx, old.ID, nil, false)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	mu.Lock()
	assert.Len(t, seen, 4)
	mu.Unlock()
}
