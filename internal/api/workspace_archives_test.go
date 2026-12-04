package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// M39 S5：getWorkspaceArchiveUsage 与 Orb.reclaimAt / reclaimNoticeAt 的接线（口径与回收同源：wsarchive 的候选查询）。

const wsDay = 24 * time.Hour

type wsAPIEnv struct {
	t   *testing.T
	ctx context.Context
	st  *store.Store
	svc *wsarchive.Service
	srv *httptest.Server
	now time.Time
}

func newWSAPIEnv(t *testing.T, withArchives bool) *wsAPIEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	st, err := store.Open(ctx, data)
	require.NoError(t, err)
	box, err := secrets.LoadOrCreate(data)
	require.NoError(t, err)
	e := &wsAPIEnv{t: t, ctx: ctx, st: st, now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	e.svc, err = wsarchive.New(wsarchive.Config{Dir: filepath.Join(data, wsarchive.DirName), Box: box,
		Now: func() time.Time { return e.now }, MaxTotalBytes: func() int64 { return 1000 }}, st, nil)
	require.NoError(t, err)
	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * wsDay), ReclaimNotice: config.Duration(3 * wsDay)})
	orbSvc := orbs.New(orbs.Config{
		Idle:      config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(time.Hour)},
		PublicURL: "http://x", TokenKey: make([]byte, 32),
	}, st, jobs.New(st), nil, nil)
	cfg := config.DefaultOrynd()
	cfg.DataDir = data
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Orbs = &api.OrbsDeps{Service: orbSvc}
	if withArchives {
		s.WorkspaceArchives = &api.WorkspaceArchivesDeps{Service: e.svc}
	}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		e.srv.Close()
		orbSvc.Close()
		_ = st.Close()
	})
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prv_ws", Name: "ws", TokenHash: "h", CreatedAt: 1}))
	return e
}

// stoppedOrb 建一台停机、曾经 ready 的 orb，挂一个最后消息在 lastMsg 的工作线程。
func (e *wsAPIEnv) stoppedOrb(lastMsg int64) string {
	e.t.Helper()
	id := ids.Orb()
	require.NoError(e.t, e.st.Q.CreateOrb(e.ctx, db.CreateOrbParams{ID: id, ProviderID: "prv_ws", Type: "small", Cpus: 1, MemoryMb: 512,
		Image: "img", State: orbs.StateStopped, StateChangedAt: 1, TokenHash: "h_" + id, CreatedAt: 1}))
	require.NoError(e.t, e.st.Q.InsertOrbEvent(e.ctx, db.InsertOrbEventParams{OrbID: id, Ts: 1, FromState: "connecting", ToState: "ready", Detail: "{}"}))
	th := ids.New("thr")
	require.NoError(e.t, e.st.Q.CreateThread(e.ctx, db.CreateThreadParams{ID: th, OrbID: &id, Title: "t", TitleSource: "auto", State: "idle",
		SessionDir: "~/.oryn/threads/" + th, CreatedAt: 1, UpdatedAt: 1, Kind: "work"}))
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET last_message_at = ? WHERE id = ?`, lastMsg, th)
	require.NoError(e.t, err)
	return id
}

func (e *wsAPIEnv) get(path string, out any) int {
	e.t.Helper()
	resp, err := http.Get(e.srv.URL + path)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	if out != nil && resp.StatusCode == http.StatusOK {
		require.NoError(e.t, json.NewDecoder(resp.Body).Decode(out))
	}
	return resp.StatusCode
}

func TestWorkspaceArchiveUsageAPI(t *testing.T) {
	e := newWSAPIEnv(t, true)
	due := e.stoppedOrb(e.now.Add(-8 * wsDay).UnixMilli())
	e.stoppedOrb(e.now.Add(-2 * wsDay).UnixMilli()) // 未到期
	_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, size_bytes, started_at)
		VALUES ('wsa_READY', ?, 'prv_ws', 'small', 'reclaim', 'ready', 300, 10),
		       ('wsa_FAIL', ?, 'prv_ws', 'small', 'reclaim', 'failed', 0, 20)`, due, due)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE workspace_archives SET error_code = 'verify_failed', error = 'inspect_mismatch:tree:a.txt' WHERE id = 'wsa_FAIL'`)
	require.NoError(t, err)

	var u apigen.WorkspaceArchiveUsage
	require.Equal(t, http.StatusOK, e.get("/api/v1/workspace-archives/usage", &u))
	assert.Equal(t, 1, u.Count)
	assert.EqualValues(t, 300, u.TotalBytes)
	assert.EqualValues(t, 1000, u.LimitBytes)
	assert.Equal(t, 1, u.Reclaimable, "只有到期的那台")
	require.Len(t, u.LastFailures, 1)
	f := u.LastFailures[0]
	require.NotNil(t, f.ArchiveID)
	assert.Equal(t, "wsa_FAIL", *f.ArchiveID)
	assert.Equal(t, due, f.OrbID)
	assert.Equal(t, apigen.WorkspaceArchivePurposeReclaim, f.Purpose)
	assert.Equal(t, "verify_failed", f.ErrorCode)
	require.NotNil(t, f.Error)
	assert.Equal(t, "inspect_mismatch:tree:a.txt", *f.Error)
	assert.EqualValues(t, 20, f.At)

	e.svc.SetWorkspace(config.Workspace{})
	require.Equal(t, http.StatusOK, e.get("/api/v1/workspace-archives/usage", &u))
	assert.Zero(t, u.Reclaimable, "reclaim_after = 0 时为 0")

	e2 := newWSAPIEnv(t, false)
	assert.Equal(t, http.StatusNotImplemented, e2.get("/api/v1/workspace-archives/usage", nil))
}

func TestWorkspaceOrbReclaimAtAPI(t *testing.T) {
	e := newWSAPIEnv(t, true)
	last := e.now.Add(-2 * wsDay).UnixMilli()
	id := e.stoppedOrb(last)

	var v apigen.Orb
	require.Equal(t, http.StatusOK, e.get("/api/v1/orbs/"+id, &v))
	require.NotNil(t, v.ReclaimAt)
	require.NotNil(t, v.ReclaimNoticeAt)
	assert.Equal(t, last+(7*wsDay).Milliseconds(), *v.ReclaimAt, "最后活动 + reclaim_after")
	assert.Equal(t, *v.ReclaimAt-(3*wsDay).Milliseconds(), *v.ReclaimNoticeAt)

	var list apigen.OrbList
	require.Equal(t, http.StatusOK, e.get("/api/v1/orbs", &list))
	require.Len(t, list.Orbs, 1)
	assert.Equal(t, v.ReclaimAt, list.Orbs[0].ReclaimAt)

	// 排除集里的 orb（box）没有回收时刻；reclaim_notice = 0 不给提示时刻；reclaim_after = 0 两者都没有
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET box = 1 WHERE id = ?`, id)
	require.NoError(t, err)
	v = apigen.Orb{}
	require.Equal(t, http.StatusOK, e.get("/api/v1/orbs/"+id, &v))
	assert.Nil(t, v.ReclaimAt)
	assert.Nil(t, v.ReclaimNoticeAt)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET box = 0 WHERE id = ?`, id)
	require.NoError(t, err)
	e.svc.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(7 * wsDay)})
	v = apigen.Orb{}
	require.Equal(t, http.StatusOK, e.get("/api/v1/orbs/"+id, &v))
	assert.NotNil(t, v.ReclaimAt)
	assert.Nil(t, v.ReclaimNoticeAt)
	e.svc.SetWorkspace(config.Workspace{})
	v = apigen.Orb{}
	require.Equal(t, http.StatusOK, e.get("/api/v1/orbs/"+id, &v))
	assert.Nil(t, v.ReclaimAt)
}
