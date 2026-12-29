package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/recap"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store"
)

// getSystemJobs 请求 `GET automation/jobs` 并解出列表。
func getSystemJobs(t *testing.T, s *api.Server) apigen.SystemJobList {
	t.Helper()
	srv := httptest.NewServer(api.NewRouter(s))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/v1/automation/jobs")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var out apigen.SystemJobList
	require.NoError(t, json.Unmarshal(body, &out))
	return out
}

// M55：系统后台作业总览按 研究 → 巡视 → 回顾 → 主人记忆 的顺序拼接；没装配的服务跳过，全都没有时是空数组。
func TestListSystemJobs(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_, err = st.DB.ExecContext(ctx, `INSERT OR IGNORE INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding)
		VALUES ('bot_primary', '', 1, 1, 1, 1, 'owner', 'shared')`)
	require.NoError(t, err)

	s := &api.Server{Deps: api.Deps{Config: config.DefaultOrynd(), Store: st}}
	empty := getSystemJobs(t, s)
	assert.NotNil(t, empty.Jobs)
	assert.Empty(t, empty.Jobs)

	s.Research = &api.ResearchDeps{Service: research.New(research.Config{Store: st})}
	s.Patrol = &api.PatrolDeps{Service: patrol.New(patrol.Config{}, st)}
	s.Recap = &api.RecapDeps{Service: recap.New(recap.Config{}, st)}
	s.OwnerMemory = &api.OwnerMemoryDeps{Service: ownermem.New(ownermem.Config{Store: st})}
	list := getSystemJobs(t, s)
	prefixes := []string{"research.web", "research.mine", "research.internal", "research.mcp", "patrol:", "recap:", "memory.", "memory."}
	require.Len(t, list.Jobs, len(prefixes))
	for i, p := range prefixes {
		assert.True(t, strings.HasPrefix(list.Jobs[i].ID, p), "第 %d 条 %q 应以 %q 开头", i, list.Jobs[i].ID, p)
	}
}
