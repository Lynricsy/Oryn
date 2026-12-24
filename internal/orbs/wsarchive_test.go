package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 工作区归档的薄封装：特性检查先于请求，路径与查询串、分块上传、{code, message} 错误；完整性检查的结果只认「当前版本且问题
// 清单明确为空」。
func TestWorkspaceArchiveCalls(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var seen []string
	var uploaded string
	var status int
	var reply string // 导出（非 200 时）与 check 的应答体
	drv := newFakeDriver()
	drv.features = []string{FeatureFS, FeatureWorkspaceArchive}
	drv.fs = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		switch r.URL.Path {
		case "/workspace/export", "/workspace/export/check":
			w.WriteHeader(status)
			_, _ = io.WriteString(w, reply)
		case "/workspace/import":
			uploaded = string(b)
			if r.ContentLength != -1 || r.Header.Get("Content-Type") != "application/x-tar" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(apigen.WorkspaceImportResult{Files: 3, Bytes: 9, SetupInputsChanged: true})
		}
	})
	answer := func(code int, body string) {
		mu.Lock()
		status, reply = code, body
		mu.Unlock()
	}
	h := newHarness(t, drv, nil, nil)
	orb, _ := h.readyOrb(drv, "")

	answer(http.StatusOK, "tar-bytes")
	resp, err := h.svc.WorkspaceExport(ctx, orb.ID, []string{"T-a", "T-b"})
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "tar-bytes", string(body))

	res, err := h.svc.WorkspaceImport(ctx, orb.ID, ImportOptions{Version: 2, Check: true, Bytes: 7, Entries: 3, Reserve: 5}, strings.NewReader("archive"))
	require.NoError(t, err)
	assert.Equal(t, apigen.WorkspaceImportResult{Files: 3, Bytes: 9, SetupInputsChanged: true}, res)

	answer(http.StatusConflict, `{"code":"workspace_incomplete","version":2,"issues":[{"path":"/home/user/x","reason":"unreadable"}],"issueCount":1,"bytes":7}`)
	_, err = h.svc.WorkspaceExport(ctx, orb.ID, nil)
	var inc *IncompleteError
	require.ErrorAs(t, err, &inc)
	assert.Equal(t, []apigen.WorkspaceArchiveIssue{{Path: "/home/user/x", Reason: "unreadable"}}, inc.Report.Issues)
	assert.EqualValues(t, 7, inc.Report.Bytes)
	answer(http.StatusConflict, `{"code":"busy","message":"another export"}`)
	_, err = h.svc.WorkspaceExport(ctx, orb.ID, nil)
	var oe *OrbdError
	require.ErrorAs(t, err, &oe)
	assert.Equal(t, OrbdError{Status: http.StatusConflict, Code: "busy", Message: "another export"}, *oe)

	mu.Lock()
	assert.Equal(t, []string{
		"GET /workspace/export?thread=T-a&thread=T-b",
		"PUT /workspace/import?bytes=7&check=1&entries=3&reserve=5&version=2",
		"GET /workspace/export",
		"GET /workspace/export",
	}, seen)
	assert.Equal(t, "archive", uploaded)
	seen = nil
	mu.Unlock()

	for body, ok := range map[string]bool{
		`{"version":2,"issues":[],"issueCount":0,"bytes":7}`:                       true,
		`{"version":2,"issueCount":0,"bytes":7}`:                                   false, // 没说有没有
		`{"version":2,"issues":null,"issueCount":0,"bytes":7}`:                     false,
		`{"version":3,"issues":[],"issueCount":0,"bytes":7}`:                       false, // 不认识的检查
		`{"issues":[],"issueCount":0}`:                                             false,
		`{"version":2,"issues":[{"path":"/a","reason":"changed"}],"issueCount":1}`: false,
		`{"version":2,"issues":[],"issueCount":3}`:                                 false, // 清单不全
		`not json`: false,
	} {
		answer(http.StatusOK, body)
		err := h.svc.WorkspaceUnchanged(ctx, orb.ID)
		if ok {
			assert.NoError(t, err, body)
		} else {
			assert.Error(t, err, body)
		}
	}

	// 无 link → ErrOrbNotReady；旧 orbd（只有旧格式的归档）→ ErrOrbdOutdated，都不发请求
	mu.Lock()
	seen = nil
	mu.Unlock()
	_, err = h.svc.WorkspaceExport(ctx, "orb-missing", nil)
	assert.ErrorIs(t, err, ErrOrbNotReady)
	drv.mu.Lock()
	drv.features = []string{FeatureFS, "workspace-archive"}
	drv.mu.Unlock()
	old, _ := h.readyOrb(drv, "")
	_, err = h.svc.WorkspaceExport(ctx, old.ID, nil)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	_, err = h.svc.WorkspaceImport(ctx, old.ID, ImportOptions{Version: 2}, strings.NewReader("x"))
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	assert.ErrorIs(t, h.svc.WorkspaceUnchanged(ctx, old.ID), ErrOrbdOutdated)
	mu.Lock()
	assert.Empty(t, seen)
	mu.Unlock()
}

// 旧 orbd：把控制面自带的同平台 orbd 送进去并启动它；送不进去、起不来或没有对应平台的，都是 ErrOrbdOutdated。
// 接管过程见 internal/orbdrt 的 TestKeeperTakesOverAndSteps。
func TestReadyForArchiveInstallsKeeper(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var calls []string
	drv := newFakeDriver()
	drv.features = []string{FeatureFS, FeatureBox, "workspace-archive"}
	drv.fs = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/fs/file":
			calls = append(calls, "put "+r.URL.Query().Get("path")+" "+string(b))
		case "/box/exec":
			var q apigen.OrbBoxExecRequest
			_ = json.Unmarshal(b, &q)
			if strings.HasSuffix(q.Command, " keeper") {
				calls = append(calls, "start")
				_, _ = io.WriteString(w, `{"s":"err","d":"cannot execute"}`+"\n")
				_ = json.NewEncoder(w).Encode(map[string]int{"exit": 126})
				return
			}
			_, _ = io.WriteString(w, `{"exit":0}`+"\n")
		}
	})
	h := newHarness(t, drv, nil, nil)
	orb, _ := h.readyOrb(drv, "")

	err := h.svc.ReadyForArchive(ctx, orb.ID)
	assert.ErrorIs(t, err, ErrOrbdOutdated, "控制面不带 orbd")

	var asked []string
	h.svc.cfg.OrbdDist = func(platform string) (io.ReadCloser, error) {
		asked = append(asked, platform)
		if len(asked) == 1 {
			return nil, errors.New("no such platform")
		}
		return io.NopCloser(strings.NewReader("BIN")), nil
	}
	assert.ErrorIs(t, h.svc.ReadyForArchive(ctx, orb.ID), ErrOrbdOutdated)
	err = h.svc.ReadyForArchive(ctx, orb.ID)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	assert.ErrorContains(t, err, "cannot execute")
	mu.Lock()
	assert.Equal(t, []string{"put " + keeperPath + " BIN", "start"}, calls)
	mu.Unlock()
	assert.Len(t, slices.Compact(asked), 1)
	assert.ErrorIs(t, h.svc.ReadyForArchive(ctx, "orb-missing"), ErrOrbNotReady)
}
