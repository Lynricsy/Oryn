package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/store"
)

type patrolEnv struct {
	t   *testing.T
	st  *store.Store
	srv *httptest.Server
}

func newPatrolEnv(t *testing.T) *patrolEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	s := &api.Server{Deps: api.Deps{Config: config.DefaultOrynd(), Store: st}}
	s.Patrol = &api.PatrolDeps{Service: patrol.New(patrol.Config{}, st)}
	e := &patrolEnv{t: t, st: st, srv: httptest.NewServer(api.NewRouter(s))}
	t.Cleanup(e.srv.Close)
	for _, q := range []string{
		`INSERT OR IGNORE INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding)
			VALUES ('bot_primary', '', 1, 1, 1, 1, 'owner', 'shared')`,
		`INSERT INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding, short_id)
			VALUES ('bot_b', '', 0, 1, 1, 1, 'owner', 'shared', 'bot_b')`,
		`INSERT INTO threads (id, title, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, origin_bot_id)
			VALUES ('W1', 'w', 'auto', 'error', 1, 'd', 1, 1, 'work', 'bot_b')`,
	} {
		_, err := st.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	return e
}

func (e *patrolEnv) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(e.t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	require.NoError(e.t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// M49：`bots/{id}/patrol` 与建议的开始 / 不要了。专职 Bot 默认开、主 Bot 默认关；现在看一眼生成建议；开始与不要了只能一次
// （409 suggestion_resolved）；巡视关着时现在看一眼 409 patrol_off；不存在 404。
func TestPatrolREST(t *testing.T) {
	e := newPatrolEnv(t)
	var p apigen.BotPatrol
	code, body := e.do("GET", "/api/v1/bots/bot_primary/patrol", nil)
	require.Equal(t, 200, code, string(body))
	require.NoError(t, json.Unmarshal(body, &p))
	assert.False(t, p.On)
	assert.False(t, p.Default)
	code, body = e.do("POST", "/api/v1/bots/bot_primary/patrol/run", nil)
	assert.Equal(t, 409, code, string(body))
	assert.Equal(t, patrol.CodeOff, errCode(body))

	code, body = e.do("POST", "/api/v1/bots/bot_b/patrol/run", nil)
	require.Equal(t, 200, code, string(body))
	require.NoError(t, json.Unmarshal(body, &p))
	assert.True(t, p.On)
	assert.Equal(t, 1, p.Scope.Threads)
	require.Len(t, p.Recent, 1)
	sg := p.Recent[0]
	assert.Equal(t, apigen.SuggestionThreadError, sg.Kind)
	assert.Equal(t, apigen.SuggestionOpen, sg.Status)

	code, body = e.do("POST", "/api/v1/bots/bot_b/suggestions/"+sg.ID+"/start", nil)
	require.Equal(t, 200, code, string(body))
	var out apigen.BotSuggestion
	require.NoError(t, json.Unmarshal(body, &out))
	assert.Equal(t, apigen.SuggestionAccepted, out.Status)
	code, body = e.do("POST", "/api/v1/bots/bot_b/suggestions/"+sg.ID+"/start", nil)
	assert.Equal(t, 409, code)
	assert.Equal(t, patrol.CodeResolved, errCode(body))
	code, body = e.do("POST", "/api/v1/bots/bot_b/suggestions/"+sg.ID+"/dismiss", nil)
	assert.Equal(t, 409, code)
	assert.Equal(t, patrol.CodeResolved, errCode(body))
	code, body = e.do("POST", "/api/v1/bots/bot_b/suggestions/bsg_nope/dismiss", nil)
	assert.Equal(t, 404, code)
	assert.Equal(t, patrol.CodeNotFound, errCode(body))

	code, body = e.do("PUT", "/api/v1/bots/bot_b/patrol", map[string]any{"on": false})
	require.Equal(t, 200, code, string(body))
	require.NoError(t, json.Unmarshal(body, &p))
	assert.False(t, p.On)
	assert.True(t, p.Default)
	require.NotNil(t, p.Custom)
	code, body = e.do("PUT", "/api/v1/bots/bot_b/patrol", map[string]any{"on": nil})
	require.Equal(t, 200, code, string(body))
	p = apigen.BotPatrol{}
	require.NoError(t, json.Unmarshal(body, &p))
	assert.True(t, p.On)
	assert.Nil(t, p.Custom)

	code, body = e.do("PUT", "/api/v1/bots/bot_b/patrol/suggest-limit", map[string]any{"daily": 5})
	require.Equal(t, 200, code, string(body))
	code, body = e.do("GET", "/api/v1/bots/bot_b/patrol", nil)
	require.Equal(t, 200, code, string(body))
	p = apigen.BotPatrol{}
	require.NoError(t, json.Unmarshal(body, &p))
	assert.Equal(t, 5, p.SuggestDaily)
	assert.Equal(t, patrol.DefaultSuggestDaily, p.SuggestDailyDefault)
	code, body = e.do("PUT", "/api/v1/bots/bot_b/patrol/suggest-limit", map[string]any{"daily": nil})
	require.Equal(t, 200, code, string(body))
	p = apigen.BotPatrol{}
	require.NoError(t, json.Unmarshal(body, &p))
	assert.Equal(t, 3, p.SuggestDaily, "null 回到默认")
	code, _ = e.do("PUT", "/api/v1/bots/bot_b/patrol/suggest-limit", map[string]any{"daily": 21})
	assert.Equal(t, 400, code)

	code, _ = e.do("GET", "/api/v1/bots/bot_nope/patrol", nil)
	assert.Equal(t, 404, code)
}
