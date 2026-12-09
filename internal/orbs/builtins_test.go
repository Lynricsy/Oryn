package orbs

import (
	"context"
	"encoding/base64"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// forgetRecorder 是记下 ForgetOrb 调用的 Antigravity 网关替身。
type forgetRecorder struct {
	mu   sync.Mutex
	orbs []string
}

func (*forgetRecorder) Handler() http.Handler { return http.NotFoundHandler() }

func (f *forgetRecorder) ForgetOrb(orbID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orbs = append(f.orbs, orbID)
}

func (f *forgetRecorder) forgotten() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.orbs)
}

// M50：内置 provider 在工作 orb、不可信 orb 与协调宿主的 setup 里都注入 models.yml（地址各按自己的代理端口），
// 出站策略里是 Builtin 路由；Builtins 返回空时什么都不加。
func TestPlanInjectsBuiltins(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	var on bool
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorEgressAddr: "127.0.0.1:9911",
		Home: coordHome{"models.yml": []byte("providers:\n  anthropic:\n    apiKey: ${oryn:secret:omp/models/anthropic/apiKey}\n")},
		Builtins: func() []agentcfg.BuiltinProvider {
			if !on {
				return nil
			}
			return []agentcfg.BuiltinProvider{{Key: "antigravity", Node: map[string]any{"api": "openai-completions", "auth": "none"}}}
		},
	}
	models := func(p SetupPlan) string {
		for _, f := range p.Params.OmpHome {
			if f.Path == agentcfg.ModelsFile {
				b, err := base64.StdEncoding.DecodeString(f.ContentB64)
				require.NoError(t, err)
				return string(b)
			}
		}
		return ""
	}
	want := egress.Route{Provider: "antigravity", Builtin: "antigravity"}
	for _, tc := range []struct {
		orb  db.Orb
		addr string
	}{
		{db.Orb{ID: "orb-w"}, "127.0.0.1:7811"},
		{db.Orb{ID: "orb-u", Untrusted: true}, "127.0.0.1:7811"},
		{db.Orb{ID: "orb-c", Coordinator: true}, "127.0.0.1:9911"},
	} {
		on = false
		plan, err := d.Plan(ctx, tc.orb)
		require.NoError(t, err, tc.orb.ID)
		assert.NotContains(t, models(plan), "antigravity", tc.orb.ID)
		assert.NotContains(t, plan.Egress.Routes, "antigravity", tc.orb.ID)

		on = true
		plan, err = d.Plan(ctx, tc.orb)
		require.NoError(t, err, tc.orb.ID)
		assert.Contains(t, models(plan), "http://"+tc.addr+"/llm/antigravity/v1", tc.orb.ID)
		assert.Contains(t, models(plan), "http://"+tc.addr+"/llm/anthropic", tc.orb.ID)
		assert.Equal(t, want, plan.Egress.Routes["antigravity"], tc.orb.ID)
	}
}
