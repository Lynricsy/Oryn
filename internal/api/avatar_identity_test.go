package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestProjectIconAPI(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	var p struct {
		ID   string
		Icon *string
	}

	for _, bad := range []string{"ab", "🧪🧪", "a\nb", "\u0301"} {
		r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "bad", "icon": bad})
		assert.Equal(t, 400, r.status, "%q: %s", bad, r.body)
	}

	r := e.do("POST", "/api/v1/projects", c, map[string]any{"name": "p", "icon": "\U000F0668"})
	require.Equal(t, 201, r.status, string(r.body))
	r.json(t, &p)
	require.NotNil(t, p.Icon)
	assert.Equal(t, "\U000F0668", *p.Icon)

	url := "/api/v1/projects/" + p.ID
	// 未涉及 icon 的更新不动它
	r = e.do("PATCH", url, c, map[string]any{"color": "red"})
	require.Equal(t, 200, r.status)
	r.json(t, &p)
	assert.Equal(t, "\U000F0668", *p.Icon)

	r = e.do("PATCH", url, c, map[string]any{"icon": "👩‍💻"})
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &p)
	assert.Equal(t, "👩‍💻", *p.Icon)
	r = e.do("GET", url, c, nil)
	require.Equal(t, 200, r.status)
	r.json(t, &p)
	assert.Equal(t, "👩‍💻", *p.Icon)

	assert.Equal(t, 400, e.do("PATCH", url, c, map[string]any{"icon": "xy"}).status)

	// 空串清除
	r = e.do("PATCH", url, c, map[string]any{"icon": ""})
	require.Equal(t, 200, r.status, string(r.body))
	p.Icon = nil
	r.json(t, &p)
	assert.Nil(t, p.Icon)
	assert.NotContains(t, string(r.body), `"icon"`)
	row, err := e.st.Q.GetProject(context.Background(), p.ID)
	require.NoError(t, err)
	assert.Nil(t, row.Icon)
}

// agent、助手与用户三组身份的头像共用同一套校验与 handler，三条路由跑同一组用例。
func TestAvatarIdentityAPI(t *testing.T) {
	for _, path := range []string{"/api/v1/settings/agent-identity", "/api/v1/settings/assistant-identity", "/api/v1/settings/user-identity"} {
		t.Run(path, func(t *testing.T) { testAvatarIdentityAPI(t, path) })
	}
}

func testAvatarIdentityAPI(t *testing.T, path string) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("\x89PNG fake"))

	assert.Equal(t, 401, e.do("GET", path, h2Cred{}, nil).status)
	assert.Equal(t, 401, e.do("PUT", path, h2Cred{}, map[string]any{}).status)
	assert.Equal(t, 403, e.do("PUT", path, h2Cred{cookie: e.webSession()}, map[string]any{"avatarIcon": "🤖"}).status)

	r := e.do("GET", path, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{}`, ownIdentity(t, r.body))
	if path != assistantIdentityPath { // 助手身份在主 Bot 上，不依赖所有者行
		assert.Equal(t, 409, e.do("PUT", path, c, map[string]any{"avatarIcon": "🤖"}).status, "尚未初始化所有者")
	}

	require.NoError(t, e.st.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))

	for _, bad := range []map[string]any{
		{"avatarIcon": "🤖", "avatarImage": png},
		{"avatarIcon": "robot"},
		{"avatarIcon": "🤖\u0007"},
		{"avatarImage": "data:image/gif;base64,R0lGOD"},
		{"avatarImage": "data:image/svg+xml;base64,PHN2Zz4="},
		{"avatarImage": "https://example.com/a.png"},
		{"avatarImage": "data:image/png;base64,***"},
	} {
		r := e.do("PUT", path, c, bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	big := "data:image/webp;base64," + strings.Repeat("A", 128<<10)
	r = e.do("PUT", path, c, map[string]any{"avatarImage": big})
	assert.Equal(t, 413, r.status)
	assert.Equal(t, "too_large", r.code(t))

	r = e.do("PUT", path, c, map[string]any{"avatarIcon": " \U000F06A9 "})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, "{\"avatarIcon\":\"\U000F06A9\"}", ownIdentity(t, r.body), "首尾空白被去掉")
	r = e.do("GET", path, h2Cred{cookie: e.webSession()}, nil)
	require.Equal(t, 200, r.status)
	assert.JSONEq(t, "{\"avatarIcon\":\"\U000F06A9\"}", ownIdentity(t, r.body))

	// 整体替换：换成图片后图标被清除；空串等同省略
	r = e.do("PUT", path, c, map[string]any{"avatarImage": png, "avatarIcon": ""})
	require.Equal(t, 200, r.status, string(r.body))
	r = e.do("GET", path, c, nil)
	assert.JSONEq(t, `{"avatarImage":"`+png+`"}`, ownIdentity(t, r.body))

	// 都省略：恢复默认
	require.Equal(t, 200, e.do("PUT", path, c, map[string]any{}).status)
	r = e.do("GET", path, c, nil)
	assert.JSONEq(t, `{}`, ownIdentity(t, r.body))
}

// 两组列互不覆盖：写一个不影响另一个，恢复默认也只清自己那组。
func TestAvatarIdentitiesIndependent(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	require.NoError(t, e.st.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	const agent, user = "/api/v1/settings/agent-identity", "/api/v1/settings/user-identity"
	jpeg := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString([]byte("\xff\xd8 fake"))

	require.Equal(t, 200, e.do("PUT", agent, c, map[string]any{"avatarIcon": "🤖"}).status)
	assert.JSONEq(t, `{}`, ownIdentity(t, e.do("GET", user, c, nil).body), "写 agent 头像不影响用户头像")

	require.Equal(t, 200, e.do("PUT", user, c, map[string]any{"avatarImage": jpeg}).status)
	assert.JSONEq(t, `{"avatarIcon":"🤖"}`, ownIdentity(t, e.do("GET", agent, c, nil).body), "写用户头像不影响 agent 头像")
	assert.JSONEq(t, `{"avatarImage":"`+jpeg+`"}`, ownIdentity(t, e.do("GET", user, c, nil).body))

	require.Equal(t, 200, e.do("PUT", agent, c, map[string]any{}).status)
	assert.JSONEq(t, `{}`, ownIdentity(t, e.do("GET", agent, c, nil).body))
	assert.JSONEq(t, `{"avatarImage":"`+jpeg+`"}`, ownIdentity(t, e.do("GET", user, c, nil).body), "恢复 agent 默认不清用户头像")

	row, err := e.st.Q.GetOwnerUserIdentity(context.Background())
	require.NoError(t, err)
	assert.Nil(t, row.UserAvatarIcon)
	require.NotNil(t, row.UserAvatarImage)
	assert.Equal(t, jpeg, *row.UserAvatarImage)
}

// agent 与助手身份带名字：两条路由跑同一组名字用例。
func TestIdentityNameAPI(t *testing.T) {
	for _, path := range []string{"/api/v1/settings/agent-identity", "/api/v1/settings/assistant-identity"} {
		t.Run(path, func(t *testing.T) { testIdentityNameAPI(t, path) })
	}
}

func testIdentityNameAPI(t *testing.T, path string) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	assert.Equal(t, 401, e.do("PUT", path, h2Cred{}, map[string]any{"name": "Ling"}).status)
	assert.Equal(t, 403, e.do("PUT", path, h2Cred{cookie: e.webSession()}, map[string]any{"name": "Ling"}).status)
	var r h2Resp
	if path != assistantIdentityPath {
		r = e.do("PUT", path, c, map[string]any{"name": "Ling"})
		assert.Equal(t, 409, r.status, "尚未初始化所有者")
		assert.Equal(t, "conflict", r.code(t))
	}

	require.NoError(t, e.st.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))

	// 往返：名字与头像一起读写，首尾空白被去掉
	r = e.do("PUT", path, c, map[string]any{"name": "  昔涟 Cyrene \t", "avatarIcon": "🤖"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"name":"昔涟 Cyrene","avatarIcon":"🤖"}`, ownIdentity(t, r.body))
	r = e.do("GET", path, h2Cred{cookie: e.webSession()}, nil)
	require.Equal(t, 200, r.status)
	assert.JSONEq(t, `{"name":"昔涟 Cyrene","avatarIcon":"🤖"}`, ownIdentity(t, r.body))

	// 整体替换：不带 name 的 PUT 清除名字
	r = e.do("PUT", path, c, map[string]any{"avatarIcon": "🦊"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"avatarIcon":"🦊"}`, ownIdentity(t, r.body))
	assert.JSONEq(t, `{"avatarIcon":"🦊"}`, ownIdentity(t, e.do("GET", path, c, nil).body))

	// 40 个字符（多字节）可以，41 个不行；控制字符不行；纯空白等同省略
	forty := strings.Repeat("名", 40)
	r = e.do("PUT", path, c, map[string]any{"name": forty})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"name":"`+forty+`"}`, ownIdentity(t, r.body))
	for _, bad := range []string{strings.Repeat("a", 41), strings.Repeat("名", 41), "a\nb", "a\u0000b", "a\u007fb"} {
		r := e.do("PUT", path, c, map[string]any{"name": bad, "avatarIcon": "🤖"})
		assert.Equal(t, 400, r.status, "%q: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	assert.JSONEq(t, `{"name":"`+forty+`"}`, ownIdentity(t, e.do("GET", path, c, nil).body), "被拒的请求不改动已存的值")
	r = e.do("PUT", path, c, map[string]any{"name": "   "})
	require.Equal(t, 200, r.status)
	assert.JSONEq(t, `{}`, ownIdentity(t, r.body))
	assert.JSONEq(t, `{}`, ownIdentity(t, e.do("GET", path, c, nil).body))
}

// agent 与助手是两组列：写名字 / 头像互不影响，用户头像也不受影响。
func TestAgentAssistantIdentityIndependent(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	ctx := context.Background()
	require.NoError(t, e.st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	const agent, assistant, user = "/api/v1/settings/agent-identity", "/api/v1/settings/assistant-identity", "/api/v1/settings/user-identity"

	require.Equal(t, 200, e.do("PUT", agent, c, map[string]any{"name": "Agent", "avatarIcon": "🤖"}).status)
	assert.JSONEq(t, `{}`, ownIdentity(t, e.do("GET", assistant, c, nil).body), "助手返回原始值，不回落到 agent")
	require.Equal(t, 200, e.do("PUT", user, c, map[string]any{"avatarIcon": "🙂"}).status)

	require.Equal(t, 200, e.do("PUT", assistant, c, map[string]any{"name": "Helper"}).status)
	assert.JSONEq(t, `{"name":"Helper"}`, ownIdentity(t, e.do("GET", assistant, c, nil).body))
	assert.JSONEq(t, `{"name":"Agent","avatarIcon":"🤖"}`, ownIdentity(t, e.do("GET", agent, c, nil).body))

	require.Equal(t, 200, e.do("PUT", agent, c, map[string]any{}).status)
	assert.JSONEq(t, `{}`, ownIdentity(t, e.do("GET", agent, c, nil).body))
	assert.JSONEq(t, `{"name":"Helper"}`, ownIdentity(t, e.do("GET", assistant, c, nil).body), "清 agent 不清助手")
	assert.JSONEq(t, `{"avatarIcon":"🙂"}`, ownIdentity(t, e.do("GET", user, c, nil).body))

	// 写用户头像不碰 agent / 助手名字
	require.Equal(t, 200, e.do("PUT", agent, c, map[string]any{"name": "Agent"}).status)
	require.Equal(t, 200, e.do("PUT", user, c, map[string]any{}).status)
	row, err := e.st.Q.GetOwnerAgentIdentity(ctx)
	require.NoError(t, err)
	require.NotNil(t, row.AgentName)
	assert.Equal(t, "Agent", *row.AgentName)
	b, err := e.st.Q.GetPrimaryBot(ctx)
	require.NoError(t, err)
	require.NotNil(t, b.Name)
	assert.Equal(t, "Helper", *b.Name)
	assert.Nil(t, b.AvatarIcon)
}

const assistantIdentityPath = "/api/v1/settings/assistant-identity"

// 助手身份（主 Bot）多了头衔与 persona：往返、整体替换、上限与控制字符。
func TestAssistantIdentityTitlePersona(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)

	r := e.do("PUT", assistantIdentityPath, c, map[string]any{"name": "酒狐", "title": " 工程搭档 ", "persona": "\n说话简短。\n\t先给结论。\n"})
	require.Equal(t, 200, r.status, string(r.body))
	want := `{"name":"酒狐","title":"工程搭档","persona":"说话简短。\n\t先给结论。"}`
	assert.JSONEq(t, want, ownIdentity(t, r.body))
	assert.JSONEq(t, want, ownIdentity(t, e.do("GET", assistantIdentityPath, c, nil).body))

	for _, bad := range []map[string]any{
		{"title": strings.Repeat("头", 81)},
		{"title": "a\nb"},
		{"persona": "a\u0000b"},
	} {
		r := e.do("PUT", assistantIdentityPath, c, bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	r = e.do("PUT", assistantIdentityPath, c, map[string]any{"persona": strings.Repeat("字", 30001)})
	assert.Equal(t, 413, r.status)
	assert.Equal(t, "too_large", r.code(t))
	assert.JSONEq(t, want, ownIdentity(t, e.do("GET", assistantIdentityPath, c, nil).body), "被拒的请求不改动已存的值")

	r = e.do("PUT", assistantIdentityPath, c, map[string]any{"persona": strings.Repeat("字", 30000)})
	require.Equal(t, 200, r.status, "30000 个字符可以")
	r = e.do("PUT", assistantIdentityPath, c, map[string]any{"name": "酒狐"})
	require.Equal(t, 200, r.status)
	assert.JSONEq(t, `{"name":"酒狐"}`, ownIdentity(t, e.do("GET", assistantIdentityPath, c, nil).body), "整体替换：省略的头衔与 persona 被清除")
}

// ownIdentity 去掉主 Bot 缺省的白狐（没设过头像时由接口补上，见 TestAssistantDefaultAvatar），剩下的就是自己设过的字段。
func ownIdentity(t *testing.T, body []byte) string {
	t.Helper()
	var v map[string]any
	require.NoError(t, json.Unmarshal(body, &v))
	if v["avatarCharacter"] == identity.DefaultCharacter {
		delete(v, "avatarCharacter")
		delete(v, "avatarImage")
	}
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return string(out)
}

// 主 Bot 没设过头像时是白狐，两条身份接口一致；设过的不受影响，清除后又是白狐；专职 Bot 没设过时照旧留空，库里都不写。
func TestAssistantDefaultAvatar(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	get := func(path string) map[string]any {
		r := e.do("GET", path, c, nil)
		require.Equal(t, 200, r.status, string(r.body))
		var v map[string]any
		require.NoError(t, json.Unmarshal(r.body, &v))
		return v
	}
	fox := func(path string) {
		v := get(path)
		assert.Equal(t, "fox", v["avatarCharacter"], path)
		assert.Contains(t, v["avatarImage"], "data:image/webp;base64,", path)
	}
	fox(assistantIdentityPath)
	fox("/api/v1/bots/bot_primary")
	b, err := e.st.Q.GetPrimaryBot(context.Background())
	require.NoError(t, err)
	assert.Nil(t, b.AvatarCharacter)

	require.Equal(t, 200, e.do("PUT", assistantIdentityPath, c, map[string]any{"avatarIcon": "🦊"}).status)
	assert.Equal(t, map[string]any{"avatarIcon": "🦊"}, get(assistantIdentityPath))
	require.Equal(t, 200, e.do("PUT", assistantIdentityPath, c, map[string]any{}).status)
	fox(assistantIdentityPath)

	// 设置页改名字会把读出来的头像一起带回来：缺省的不写库
	v := get(assistantIdentityPath)
	v["name"] = "Ling"
	require.Equal(t, 200, e.do("PUT", assistantIdentityPath, c, v).status)
	fox(assistantIdentityPath)
	b, err = e.st.Q.GetPrimaryBot(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Ling", *b.Name)
	assert.Nil(t, b.AvatarCharacter)
	assert.Nil(t, b.AvatarImage)

	r := e.do("POST", "/api/v1/bots", c, map[string]any{"name": "Ada"})
	require.Equal(t, 201, r.status, string(r.body))
	assert.NotContains(t, string(r.body), "avatarCharacter")
}
