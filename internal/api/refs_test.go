package api_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/refs"
)

// POST /threads/{id}/refs/resolve（M51）：要鉴权；按位置一一回 ThreadRef，别名按该线程展开，不合法与不存在一律 unavailable；
// 超过 100 个或单个超过 512 字节 → 400 invalid_request（边界值本身可以）；线程不存在 → 404。
func TestResolveThreadRefsAPI(t *testing.T) {
	e := newH2EnvWith(t, func(s *api.Server) { s.Refs = &api.RefsDeps{Service: refs.New(refs.Config{Store: s.Store})} })
	c := h2DeviceToken(t, e)
	_, err := e.st.DB.ExecContext(context.Background(), `INSERT INTO threads (id, title, title_source, state, state_changed_at,
		session_dir, created_at, updated_at, kind) VALUES ('T-1', 'Fix login', 'auto', 'idle', 0, '/a', 1, 1, 'work')`)
	require.NoError(t, err)
	path := "/api/v1/threads/T-1/refs/resolve"

	assert.Equal(t, 401, e.do("POST", path, h2Cred{}, map[string]any{"refs": []string{}}).status)

	r := e.do("POST", path, c, map[string]any{"refs": []string{"oryn://thread/self", "oryn://thread/T-nope", "oryn://nope/x", "x"}})
	require.Equal(t, 200, r.status, string(r.body))
	var out apigen.ThreadRefsResolveResult
	r.json(t, &out)
	require.Len(t, out.Refs, 4)
	assert.Equal(t, apigen.ThreadRefOk, out.Refs[0].Status)
	assert.Equal(t, "T-1", *out.Refs[0].ID)
	assert.Equal(t, "Fix login", *out.Refs[0].Title)
	assert.Equal(t, "/t/T-1", *out.Refs[0].Href)
	for i, want := range []string{"thread", "nope", ""} {
		got := out.Refs[i+1]
		assert.Equal(t, apigen.ThreadRefUnavailable, got.Status, got.Ref)
		assert.Equal(t, want, got.Kind, got.Ref)
	}

	// 空列表与缺省字段都回空数组
	r = e.do("POST", path, c, map[string]any{})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"refs":[]}`, string(r.body))

	// 边界：恰好 100 个、恰好 512 字节可以；再多一个 / 一个字节 → 400
	many := make([]string, refs.MaxResolve)
	for i := range many {
		many[i] = "oryn://thread/self"
	}
	long := "oryn://thread/" + strings.Repeat("a", refs.MaxRefBytes-len("oryn://thread/"))
	assert.Equal(t, 200, e.do("POST", path, c, map[string]any{"refs": many}).status)
	assert.Equal(t, 200, e.do("POST", path, c, map[string]any{"refs": []string{long}}).status)
	r = e.do("POST", path, c, map[string]any{"refs": append(many, "oryn://thread/self")})
	assert.Equal(t, 400, r.status)
	assert.Equal(t, "invalid_request", r.code(t))
	r = e.do("POST", path, c, map[string]any{"refs": []string{long + "a"}})
	assert.Equal(t, 400, r.status)
	assert.Equal(t, "invalid_request", r.code(t))

	r = e.do("POST", "/api/v1/threads/T-missing/refs/resolve", c, map[string]any{"refs": []string{"oryn://thread/self"}})
	assert.Equal(t, 404, r.status)
	assert.Equal(t, "not_found", r.code(t))
}
