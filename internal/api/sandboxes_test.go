package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/sandboxes"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/schema"
)

var (
	specOnce sync.Once
	specDoc  *openapi3.T
	specErr  error
)

// validateSchema 按内嵌规格里的组件 name 校验一段 JSON 响应体（含 pattern、required 与 $ref）。
func validateSchema(t *testing.T, name string, body []byte) {
	t.Helper()
	specOnce.Do(func() { specDoc, specErr = openapi3.NewLoader().LoadFromData(schema.OpenAPI) })
	require.NoError(t, specErr)
	ref := specDoc.Components.Schemas[name]
	require.NotNil(t, ref, "schema %s", name)
	var v any
	require.NoError(t, json.Unmarshal(body, &v))
	require.NoError(t, ref.Value.VisitJSON(v), string(body))
}

// M39：验收沙箱（purpose = restore_check）是控制面内部资源：主人侧的沙箱列表不列出它（它的 ownerThreadId 为空串，
// 不符合 ThreadId），按 id 销毁回 404，与不存在的一样。
func TestSandboxesHideRestoreCheck(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "data"))
	require.NoError(t, err)
	orbSvc := orbs.New(orbs.Config{
		Idle:      config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(time.Hour)},
		PublicURL: "http://x", TokenKey: make([]byte, 32),
	}, st, jobs.New(st), nil, nil)
	sbx := sandboxes.New(sandboxes.Config{Sandbox: config.DefaultOrynd().Sandbox}, st, orbSvc)
	cfg := config.DefaultOrynd()
	cfg.DataDir = filepath.Join(dir, "data")
	s := &api.Server{Deps: api.Deps{Config: cfg, Store: st}}
	s.Sandboxes = &api.SandboxesDeps{Service: sbx}
	srv := httptest.NewServer(api.NewRouter(s))
	t.Cleanup(func() {
		srv.Close()
		orbSvc.Close()
		_ = st.Close()
	})
	e := &threadsEnv{t: t, st: st, srv: srv, dir: dir}

	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: ids.Hash(ids.Token("opv")), CreatedAt: 1}))
	newOrb := func() string {
		id := ids.Orb()
		require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "small", State: orbs.StateReady, StateChangedAt: 1, TokenHash: ids.Hash(id), CreatedAt: 1}))
		return id
	}
	owner, thread := newOrb(), ids.Thread()
	now := time.Now().UnixMilli()
	newSandbox := func(threadID, purpose string) string {
		id := ids.New("sbx")
		require.NoError(t, st.Q.CreateSandbox(ctx, db.CreateSandboxParams{ID: id, OrbID: newOrb(), OwnerOrbID: owner, OwnerThreadID: threadID,
			Backend: "kvm", ProviderName: "local", Type: "small", CreatedNetwork: "none", Network: "none", IdleSec: 600,
			LastActiveAt: now, HardDeadline: now + time.Hour.Milliseconds(), CreatedAt: now, Purpose: &purpose}))
		_, err := st.Q.MarkSandboxReady(ctx, db.MarkSandboxReadyParams{ID: id, Now: &now})
		require.NoError(t, err)
		return id
	}
	agent := newSandbox(thread, sandboxes.PurposeAgent)
	probe := newSandbox("", sandboxes.PurposeRestoreCheck)

	for _, path := range []string{"/api/v1/sandboxes", "/api/v1/sandboxes?thread=" + thread} {
		code, body := e.do("GET", path, nil)
		require.Equal(t, 200, code, string(body))
		validateSchema(t, "SandboxList", body)
		var list apigen.SandboxList
		require.NoError(t, json.Unmarshal(body, &list))
		require.Len(t, list.Sandboxes, 1, path)
		assert.Equal(t, agent, list.Sandboxes[0].ID, path)
	}

	code, body := e.do("DELETE", "/api/v1/sandboxes/"+probe, nil)
	assert.Equal(t, 404, code, string(body))
	assert.Equal(t, sandboxes.CodeNotFound, codeOf(body))
	row, err := st.Q.GetSandbox(ctx, probe)
	require.NoError(t, err)
	assert.Equal(t, "ready", row.State, "验收沙箱没被主人接口销毁")
	assert.Nil(t, row.DestroyReason)

	// 内部用途不变：验收沙箱仍计入全局在用数（max_total）
	n, err := st.Q.CountLiveSandboxes(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
}
