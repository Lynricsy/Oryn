package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type orbsEnv struct {
	t     *testing.T
	srv   *httptest.Server
	st    *store.Store
	svc   *orbs.Service
	dev   string
	provT string
}

func newOrbsEnv(t *testing.T) *orbsEnv {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	q := jobs.New(st)
	svc := orbs.New(orbs.Config{
		Idle:      config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(time.Hour)},
		PublicURL: "http://x", TokenKey: make([]byte, 32),
	}, st, q, nil, nil)
	cfg := config.DefaultOrynd()
	cfg.PublicURL, cfg.DataDir = "https://oryn.test", dir
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st, AuthMiddleware: auth.Middleware(st)}}
	s.Orbs = &api.OrbsDeps{Service: svc}
	e := &orbsEnv{t: t, st: st, svc: svc, srv: httptest.NewServer(api.NewRouter(s))}
	t.Cleanup(func() {
		e.srv.Close()
		svc.Close()
		_ = st.Close()
	})
	_, e.dev, err = auth.CreateDevice(ctx, st, "t", "cli", "")
	require.NoError(t, err)
	e.provT = ids.Token("opv")
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: ids.Hash(e.provT), CreatedAt: 1}))
	return e
}

func (e *orbsEnv) do(method, path, token string, body any, out any) int {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode < 300 {
		require.NoError(e.t, json.Unmarshal(raw, out), string(raw))
	}
	return resp.StatusCode
}

func TestOrbsAndStatsAPI(t *testing.T) {
	e := newOrbsEnv(t)
	ctx := context.Background()

	// provider 协议走自己的 opv_ 令牌，绕过设备 / 会话鉴权。
	hello := apigen.ProviderHelloRequest{InstanceID: "i1", Driver: apigen.Docker, Types: []apigen.OrbType{{Name: "small", Cpus: 2, MemoryMB: 4096}}, DefaultType: "small"}
	var hr apigen.ProviderHelloResponse
	require.Equal(t, 200, e.do("POST", "/provider/v1/hello", e.provT, hello, &hr))
	assert.Equal(t, "prov_1", hr.ProviderID)
	assert.Equal(t, 401, e.do("POST", "/provider/v1/hello", e.dev, hello, nil))
	assert.Equal(t, 401, e.do("GET", "/api/v1/orbs", e.provT, nil, nil), "provider 令牌不能访问客户端 API")

	orb, err := e.svc.Create(ctx, orbs.CreateParams{})
	require.NoError(t, err)

	var list apigen.OrbList
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs", e.dev, nil, &list))
	require.Len(t, list.Orbs, 1)
	assert.Equal(t, orb.ID, list.Orbs[0].ID)
	assert.Equal(t, "local", *list.Orbs[0].ProviderName)
	assert.Equal(t, apigen.OrbStateRequested, list.Orbs[0].State)
	assert.NotNil(t, list.Orbs[0].ThreadIds)
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs?state=ready", e.dev, nil, &list))
	assert.Empty(t, list.Orbs)

	// 认领 spawn 任务 → spawning。
	var cr apigen.ProviderClaimResponse
	require.Equal(t, 200, e.do("POST", "/provider/v1/jobs/claim", e.provT, apigen.ProviderClaimRequest{InstanceID: "i1", WaitSeconds: 1}, &cr))
	assert.Equal(t, apigen.Spawn, cr.Job.Op)
	assert.Equal(t, orb.ID, cr.Job.OrbID)
	var got apigen.Orb
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs/"+orb.ID, e.dev, nil, &got))
	assert.Equal(t, apigen.OrbStateSpawning, got.State)
	assert.EqualValues(t, 2, got.Cpus)

	// spawning 时不能冻结；唤醒为无操作。
	assert.Equal(t, 409, e.do("POST", "/api/v1/orbs/"+orb.ID+"/pause", e.dev, map[string]string{"mode": "freeze"}, nil))
	assert.Equal(t, 400, e.do("POST", "/api/v1/orbs/"+orb.ID+"/pause", e.dev, map[string]string{"mode": "nap"}, nil))
	assert.Equal(t, 202, e.do("POST", "/api/v1/orbs/"+orb.ID+"/resume", e.dev, nil, &got))
	assert.Equal(t, apigen.OrbStateSpawning, got.State)
	assert.Equal(t, 404, e.do("GET", "/api/v1/orbs/orb-nope", e.dev, nil, nil))

	require.Equal(t, 204, e.do("POST", "/provider/v1/jobs/"+cr.Job.ID+"/complete", e.provT, apigen.ProviderCompleteRequest{Ok: true, ClaimGen: cr.Job.ClaimGen}, nil))
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs/"+orb.ID, e.dev, nil, &got))
	assert.Equal(t, apigen.OrbStateConnecting, got.State)

	// 采样与统计。
	for i := range 4 {
		require.NoError(t, e.st.Q.InsertOrbSample(ctx, db.InsertOrbSampleParams{OrbID: orb.ID, Ts: 1_000_000 + int64(i)*15000, CpuPct: float64(i), MemUsedMb: 10, MemLimitMb: 100}))
	}
	var m apigen.OrbMetrics
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs/"+orb.ID+"/metrics?from=0&to=2000000&step=60", e.dev, nil, &m))
	assert.Equal(t, 60, m.Step)
	require.NotEmpty(t, m.Samples)
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs/"+orb.ID+"/metrics?from=0&to=2000000", e.dev, nil, &m))
	assert.Len(t, m.Samples, 4)
	assert.Equal(t, 404, e.do("GET", "/api/v1/orbs/orb-nope/metrics", e.dev, nil, nil))

	_, err = e.st.Q.InsertUsageRecord(ctx, db.InsertUsageRecordParams{EntrySeq: 1, Ts: time.Now().UnixMilli(), Provider: "anthropic", Model: "opus", InputTokens: 5, OutputTokens: 7})
	require.NoError(t, err)
	var u apigen.UsageStats
	require.Equal(t, 200, e.do("GET", "/api/v1/stats/usage?groupBy=model", e.dev, nil, &u))
	require.Len(t, u.Groups, 1)
	assert.EqualValues(t, 5, u.Groups[0].InputTokens)
	assert.EqualValues(t, 7, u.Groups[0].OutputTokens)
	assert.Equal(t, 400, e.do("GET", "/api/v1/stats/usage?groupBy=nope", e.dev, nil, nil))

	var os apigen.OrbStats
	require.Equal(t, 200, e.do("GET", "/api/v1/stats/orbs", e.dev, nil, &os))
	require.Len(t, os.Groups, 1)
	assert.Equal(t, "small", os.Groups[0].Key)
	assert.Equal(t, 1, os.Groups[0].Spawns)

	// 删除 → deleting，并入队 delete 任务。
	require.Equal(t, 202, e.do("DELETE", "/api/v1/orbs/"+orb.ID, e.dev, nil, &got))
	assert.Equal(t, apigen.OrbStateDeleting, got.State)
	require.Eventually(t, func() bool {
		var c apigen.ProviderClaimResponse
		return e.do("POST", "/provider/v1/jobs/claim", e.provT, apigen.ProviderClaimRequest{InstanceID: "i1", WaitSeconds: 1}, &c) == 200 && c.Job.Op == apigen.Delete
	}, 5*time.Second, 50*time.Millisecond)

	require.Equal(t, 204, e.do("POST", "/provider/v1/bye", e.provT, map[string]string{"instanceId": "i1"}, nil))
}

// 同一时刻结束的运行按 ID 决胜；冻结裁剪、分享过期与已删除机器的投影须与详情一致。
func TestOrbListBatchMatchesDetail(t *testing.T) {
	e := newOrbsEnv(t)
	_, err := e.st.DB.Exec(`
		INSERT INTO orbs(id,provider_id,type,cpus,memory_mb,image,state,state_changed_at,token_hash,created_at,deleted_at) VALUES
		('a','prov_1','small',2,100,'i','ready',1,'a',3,NULL), ('b','prov_1','small',2,100,'i','frozen',1,'b',2,NULL),
		('c','prov_1','small',2,100,'i','deleted',1,'c',1,1);
		INSERT INTO threads(id,orb_id,session_dir,state_changed_at,created_at,updated_at) VALUES ('t2','a','d',1,1,1), ('t1','a','d',1,1,1);
		INSERT INTO orb_setup_runs(id,orb_id,phase,trigger,started_at,finished_at,ok,setup_ran,duration_ms,has_repo_script,has_project_script)
		VALUES ('r1','a','setup','auto',1,2,1,1,1,1,1), ('r2','a','setup','auto',1,2,0,1,1,1,1), ('r3','c','resume','auto',1,2,1,1,1,1,1);
		INSERT INTO orb_services(orb_id,name,port,has_portal,doc,updated_at) SELECT id,'app',8000,1,'{"name":"app"}',1 FROM orbs;
		INSERT INTO portal_shares(orb_id,port,created_at,expires_at) VALUES ('a',8000,1,9000000000000), ('b',8000,1,2);
		INSERT INTO orb_desktops(orb_id,screen,reported,display_ready,browser,windows,updated_at)
		SELECT id,screen,1,1,'stopped','[{"id":"w"}]',1 FROM orbs CROSS JOIN (SELECT 'main' screen UNION ALL SELECT 'bot1')`)
	require.NoError(t, err)
	var list apigen.OrbList
	require.Equal(t, 200, e.do("GET", "/api/v1/orbs?includeDeleted=true", e.dev, nil, &list))
	require.Len(t, list.Orbs, 3)
	a, b, c := list.Orbs[0], list.Orbs[1], list.Orbs[2]
	require.Equal(t, []string{"t1", "t2"}, a.ThreadIds)
	require.Equal(t, "r2", a.LastSetup.ID)
	require.Equal(t, "r3", c.LastResume.ID)
	require.NotNil(t, a.Portals[0].Public)
	require.Nil(t, b.Portals[0].Public)
	require.Len(t, a.Screens, 2)
	require.NotEmpty(t, a.Screens[1].Desktop.Windows)
	require.Empty(t, b.Screens[1].Desktop.Windows)
	require.Nil(t, c.Desktop)
	require.Empty(t, c.Services)
	for _, item := range list.Orbs {
		row, err := e.st.Reader().GetOrb(t.Context(), item.ID)
		require.NoError(t, err)
		v, err := orbs.View(t.Context(), e.st.Reader(), row)
		require.NoError(t, err)
		if item.State == apigen.OrbStateReady { // 没有 link 的就绪 orb 另补断开的时刻，不来自库
			require.NotNil(t, item.LinkDownAt)
			v.LinkDownAt = item.LinkDownAt
		}
		data, err := json.Marshal(v)
		require.NoError(t, err)
		var detail apigen.Orb
		require.NoError(t, json.Unmarshal(data, &detail))
		require.Equal(t, detail, item)
	}
}
