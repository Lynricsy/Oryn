package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/composer"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type composerEnv struct {
	t       *testing.T
	st      *store.Store
	srv     *httptest.Server
	changed atomic.Int32
}

func newComposerEnv(t *testing.T, owner bool) *composerEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	if owner {
		require.NoError(t, st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	}
	e := &composerEnv{t: t, st: st}
	s := &api.Server{Deps: api.Deps{Config: config.DefaultOrynd(), Store: st}}
	s.Composer = &api.ComposerDeps{Service: composer.New(composer.Config{Store: st, Changed: func() { e.changed.Add(1) }})}
	e.srv = httptest.NewServer(api.NewRouter(s))
	t.Cleanup(e.srv.Close)
	return e
}

func (e *composerEnv) do(method, path string, body any) (int, []byte) {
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

func TestComposerSettingsAPI(t *testing.T) {
	e := newComposerEnv(t, false)
	code, body := e.do("GET", "/api/v1/composer/settings", nil)
	require.Equal(t, 200, code, string(body))
	assert.JSONEq(t, `{"learning":true,"phrases":true}`, string(body))
	code, body = e.do("PUT", "/api/v1/composer/settings", map[string]any{"learning": false, "phrases": true})
	assert.Equal(t, 409, code, "尚无所有者")
	assert.Equal(t, "conflict", errCode(body))

	e = newComposerEnv(t, true)
	code, body = e.do("PUT", "/api/v1/composer/settings", map[string]any{"learning": false, "phrases": false})
	require.Equal(t, 200, code, string(body))
	code, body = e.do("GET", "/api/v1/composer/settings", nil)
	require.Equal(t, 200, code)
	assert.JSONEq(t, `{"learning":false,"phrases":false}`, string(body))
	assert.Equal(t, int32(1), e.changed.Load(), "设置变化广播 composer.changed")
}

func TestComposerPhrasesAPI(t *testing.T) {
	e := newComposerEnv(t, true)
	code, body := e.do("GET", "/api/v1/composer/phrases", nil)
	require.Equal(t, 200, code, string(body))
	assert.JSONEq(t, `{"phrases":[]}`, string(body))

	var a, b apigen.ComposerPhrase
	code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": "先跑测试再提交"})
	require.Equal(t, 201, code, string(body))
	require.NoError(t, json.Unmarshal(body, &a))
	code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": "Ship it"})
	require.Equal(t, 201, code, string(body))
	require.NoError(t, json.Unmarshal(body, &b))
	assert.Equal(t, int64(1), b.Position)

	code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": " ship IT! "})
	assert.Equal(t, 409, code)
	assert.Equal(t, "phrase_exists", errCode(body))
	code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": ""})
	assert.Equal(t, 400, code)
	assert.Equal(t, "invalid_request", errCode(body))

	code, body = e.do("PATCH", "/api/v1/composer/phrases/"+b.ID, map[string]any{"text": "先跑测试再提交。"})
	assert.Equal(t, 409, code, string(body))
	code, body = e.do("PATCH", "/api/v1/composer/phrases/"+b.ID, map[string]any{"text": "合并吧"})
	require.Equal(t, 200, code, string(body))
	assert.Contains(t, string(body), `"text":"合并吧"`)
	code, _ = e.do("PATCH", "/api/v1/composer/phrases/phr_missing", map[string]any{"text": "x"})
	assert.Equal(t, 404, code)

	code, body = e.do("PUT", "/api/v1/composer/phrases/order", map[string]any{"ids": []string{b.ID}})
	assert.Equal(t, 400, code, "必须传全量 id")
	assert.Equal(t, "invalid_request", errCode(body))
	code, body = e.do("PUT", "/api/v1/composer/phrases/order", map[string]any{"ids": []string{b.ID, a.ID}})
	require.Equal(t, 200, code, string(body))
	var list apigen.ComposerPhraseList
	require.NoError(t, json.Unmarshal(body, &list))
	require.Len(t, list.Phrases, 2)
	assert.Equal(t, b.ID, list.Phrases[0].ID)
	assert.Equal(t, a.ID, list.Phrases[1].ID)

	code, _ = e.do("DELETE", "/api/v1/composer/phrases/"+a.ID, nil)
	assert.Equal(t, 204, code)
	code, _ = e.do("DELETE", "/api/v1/composer/phrases/"+a.ID, nil)
	assert.Equal(t, 404, code)

	// 不限字数与条数
	long := strings.Repeat("改完先跑相关测试，再写更新日志。", 40)
	code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": long})
	require.Equal(t, 201, code, string(body))
	for i := range 60 {
		code, body = e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": fmt.Sprintf("常用语 %d", i)})
		require.Equal(t, 201, code, string(body))
	}
	_, body = e.do("GET", "/api/v1/composer/phrases", nil)
	assert.Contains(t, string(body), long)
}

func TestComposerSuggestionsAPI(t *testing.T) {
	e := newComposerEnv(t, true)
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: "prj_a", Name: "a", CreatedAt: 1, UpdatedAt: 1}))
	prj := "prj_a"
	th := ids.Thread()
	require.NoError(t, e.st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: th, ProjectID: &prj, Title: "t", TitleSource: "user",
		State: "idle", SessionDir: "/s", CreatedAt: 1, UpdatedAt: 1}))
	// 习惯由学习钩子写入；这里直接放两条、各出现到给出门槛的次数，接口只负责按 scope 读取、结算
	for _, k := range []string{"跑一下测试", "部署到预发"} {
		for range composer.MinHabitCount {
			require.NoError(t, e.st.Q.UpsertComposerHabit(ctx, db.UpsertComposerHabitParams{Scope: "project:prj_a", Key: k, Text: k, SeenAt: 1}))
		}
	}
	code, body := e.do("POST", "/api/v1/composer/phrases", map[string]any{"text": "Ship it"})
	require.Equal(t, 201, code, string(body))

	code, body = e.do("GET", "/api/v1/composer/suggestions?threadId="+th, nil)
	require.Equal(t, 200, code, string(body))
	var sg apigen.ComposerSuggestions
	require.NoError(t, json.Unmarshal(body, &sg))
	require.NotNil(t, sg.Scope)
	assert.Equal(t, "project:prj_a", *sg.Scope)
	assert.Equal(t, []string{"Ship it"}, sg.Phrases)
	require.Len(t, sg.Habits, 2)

	code, body = e.do("GET", "/api/v1/composer/suggestions", nil)
	require.Equal(t, 200, code, string(body))
	assert.JSONEq(t, `{"phrases":["Ship it"],"habits":[]}`, string(body), "首页只给常用语")
	code, _ = e.do("GET", "/api/v1/composer/suggestions?threadId="+ids.Thread(), nil)
	assert.Equal(t, 404, code)

	code, body = e.do("POST", "/api/v1/composer/shown", map[string]any{"threadId": th, "shown": []string{"跑一下测试", "部署到预发"}})
	require.Equal(t, 204, code, string(body))
	code, body = e.do("POST", "/api/v1/composer/feedback", map[string]any{"threadId": th, "accepted": "跑一下测试", "shown": []string{"跑一下测试", "部署到预发"}})
	require.Equal(t, 204, code, string(body))
	hs, err := e.st.Q.ListComposerHabits(ctx, "project:prj_a")
	require.NoError(t, err)
	stats := map[string][3]int64{}
	for _, h := range hs {
		stats[h.Key] = [3]int64{h.Shown, h.Taps, h.Ignores}
	}
	assert.Equal(t, [3]int64{1, 1, 0}, stats["跑一下测试"])
	assert.Equal(t, [3]int64{1, 0, 1}, stats["部署到预发"])

	code, body = e.do("POST", "/api/v1/composer/feedback", map[string]any{"threadId": th, "accepted": "", "shown": []string{}})
	assert.Equal(t, 400, code, string(body))
	code, _ = e.do("POST", "/api/v1/composer/shown", map[string]any{"threadId": "", "shown": []string{"x"}})
	assert.Equal(t, 400, code)
	code, _ = e.do("POST", "/api/v1/composer/shown", map[string]any{"threadId": ids.Thread(), "shown": []string{"x"}})
	assert.Equal(t, 404, code)

	before := e.changed.Load()
	code, _ = e.do("DELETE", "/api/v1/composer/habits", nil)
	assert.Equal(t, 204, code)
	assert.Equal(t, before+1, e.changed.Load())
	code, body = e.do("GET", "/api/v1/composer/suggestions?threadId="+th, nil)
	require.Equal(t, 200, code)
	require.NoError(t, json.Unmarshal(body, &sg))
	assert.Empty(t, sg.Habits)
}

func TestComposerUnavailable(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	srv := httptest.NewServer(api.NewRouter(&api.Server{Deps: api.Deps{Config: config.DefaultOrynd(), Store: st}}))
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/api/v1/composer/phrases")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, 501, resp.StatusCode)
}
