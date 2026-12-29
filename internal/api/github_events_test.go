package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// connectGitHubUser 配好 OAuth App（webhook 基址 = 测试服务地址）并把我的账号连到 login。
func connectGitHubUser(t *testing.T, e *h2Env, fake *githubtest.Server, gh *github.Service, login string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, gh.SetOAuthApp(ctx, fake.OAuthApp.ClientID, fake.OAuthApp.ClientSecret, e.srv.URL))
	fake.AddUser(1, login, "")
	fake.GrantCode("c-"+login, login)
	raw, err := gh.BeginAuthorize(ctx, "user")
	require.NoError(t, err)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	_, err = gh.FinishAuthorize(ctx, "c-"+login, u.Query().Get("state"))
	require.NoError(t, err)
}

func TestGitHubWebhookEndpoint(t *testing.T) {
	e, fake, gh := newGitHubEnv(t)
	dev := h2DeviceToken(t, e)
	hook := e.srv.URL + "/api/v1/public/github/webhook"
	post := func(body []byte, h http.Header) int {
		req, err := http.NewRequest(http.MethodPost, hook, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header = h.Clone()
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "ping")
		req.Header.Set("X-GitHub-Delivery", "g-api")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	sig := func(v string) http.Header { return http.Header{"X-Hub-Signature-256": {v}} }
	body := []byte(`{"zen":"hi"}`)
	// 没有仓库 hook → 401；公开路由不需要会话
	assert.Equal(t, http.StatusUnauthorized, post(body, sig("sha256=00")))

	// 绑定后自动建仓库 hook
	connectGitHubUser(t, e, fake, gh, "owner")
	fake.AddRepo(githubtest.Repo{ID: 42, FullName: "Acme/Widgets", OwnerID: 900, Permissions: map[string]string{"owner": "admin"}})
	r := e.do("POST", "/api/v1/projects", dev, map[string]any{"name": "w", "repoUrl": "https://github.com/acme/widgets"})
	require.Equal(t, 201, r.status, string(r.body))
	h, ok := fake.HookOf("Acme/Widgets", hook)
	require.True(t, ok)

	// 仓库 hook 投递：经真实路由验签受理
	status, _ := fake.DeliverHook("Acme/Widgets", "issues", map[string]any{"action": "edited"})
	assert.Equal(t, http.StatusAccepted, status)
	signed := func(hookID, target int64) http.Header {
		return http.Header{
			"X-Hub-Signature-256":                  {githubtest.SignHook(h.Secret, body)},
			"X-Github-Hook-Id":                     {strconv.FormatInt(hookID, 10)},
			"X-Github-Hook-Installation-Target-Id": {strconv.FormatInt(target, 10)},
		}
	}
	assert.Equal(t, http.StatusUnauthorized, post(body, signed(h.ID+1, 42)), "hook id 不对")
	assert.Equal(t, http.StatusUnauthorized, post(body, signed(h.ID, 43)), "target id 不符")
	assert.Equal(t, http.StatusAccepted, post(body, signed(h.ID, 42)))

	// 没有 X-GitHub-Hook-ID（例如旧 App 的投递）一律 401
	assert.Equal(t, http.StatusUnauthorized, post([]byte(`{"zen":"x"}`), sig("sha256=00")))

	big := make([]byte, 26<<20)
	assert.Equal(t, http.StatusRequestEntityTooLarge, post(big, signed(h.ID, 42)))
}

func TestGitHubProjectHookLifecycle(t *testing.T) {
	e, fake, gh := newGitHubEnv(t)
	dev := h2DeviceToken(t, e)
	connectGitHubUser(t, e, fake, gh, "owner")
	fake.AddRepo(githubtest.Repo{ID: 42, FullName: "Acme/Widgets", OwnerID: 900, Permissions: map[string]string{"owner": "admin"}})
	create := func(name string) string {
		r := e.do("POST", "/api/v1/projects", dev, map[string]any{"name": name, "repoUrl": "https://github.com/acme/widgets"})
		require.Equal(t, 201, r.status, string(r.body))
		var p struct{ ID string }
		r.json(t, &p)
		return p.ID
	}
	hooks := func() int {
		fake.Lock()
		defer fake.Unlock()
		return len(fake.RepoHooks)
	}
	p1, p2, p3 := create("a"), create("b"), create("c")
	require.Equal(t, 1, hooks())

	// 还有其他项目绑定：删除、改到别的仓库都不删 hook
	assert.Equal(t, 204, e.do("DELETE", "/api/v1/projects/"+p1, dev, nil).status)
	assert.Equal(t, 1, hooks())
	r := e.do("PATCH", "/api/v1/projects/"+p2, dev, map[string]any{"repoUrl": "https://gitlab.com/acme/widgets"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.Equal(t, 1, hooks())
	// 最后一个绑定的项目归档：删除 hook
	r = e.do("PATCH", "/api/v1/projects/"+p3, dev, map[string]any{"archived": true})
	require.Equal(t, 200, r.status, string(r.body))
	assert.Equal(t, 0, hooks())
}

func TestGitHubProjectRebind(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
		want int64
	}{
		{"主动改地址", "https://github.com/acme/other", 100},
		{"改回原仓库", "https://github.com/neworg/widgets", 42},
		{"确认同名新仓库", "https://github.com/acme/widgets", 99},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, fake, gh := newGitHubEnv(t)
			c := web(e.webSession())
			connectGitHubUser(t, e, fake, gh, "owner")
			add := func(id int64, name string) {
				fake.AddRepo(githubtest.Repo{ID: id, FullName: name, Permissions: map[string]string{"owner": "admin"}})
			}
			add(42, "Acme/Widgets")
			add(100, "acme/other")
			id := createRepoProject(t, e, c, "w", "https://github.com/acme/widgets")
			path := "/api/v1/projects/" + id
			ctx := t.Context()
			body := map[string]any{"repoUrl": tc.url}
			if tc.want != 100 {
				fake.Rename("Acme/Widgets", "neworg/widgets")
				fake.Lock()
				delete(fake.Renamed, "acme/widgets")
				fake.Fail = map[string]int{"GET /repositories/42": 404}
				fake.Unlock()
				add(99, "acme/widgets")
				require.NoError(t, gh.BindProject(ctx, id))
				r := e.do("PATCH", path, c, map[string]any{"repoUrl": "https://github.com/acme/widgets", "description": "x"})
				require.Equal(t, 200, r.status, string(r.body))
				p, err := e.st.Q.GetProject(ctx, id)
				require.NoError(t, err)
				assert.Equal(t, new(int64(42)), p.GithubRepoID)
				assert.NotNil(t, p.GithubBindStatus)
				fake.Lock()
				fake.Fail = nil
				fake.Unlock()
				if tc.want == 99 {
					body["confirmRepoId"] = 100
					assert.Equal(t, 409, e.do("PATCH", path, c, body).status, "选择后名字又变了")
					body["confirmRepoId"] = 99
					assert.Equal(t, 403, e.do("PATCH", path, h2DeviceToken(t, e), body).status)
					p, err = e.st.Q.GetProject(ctx, id)
					require.NoError(t, err)
					assert.Equal(t, new(int64(42)), p.GithubRepoID)
					assert.NotNil(t, p.GithubBindStatus)
				}
			}
			r := e.do("PATCH", path, c, body)
			require.Equal(t, 200, r.status, string(r.body))
			p, err := e.st.Q.GetProject(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, &tc.want, p.GithubRepoID)
			assert.Nil(t, p.GithubBindStatus)
			assert.Equal(t, &tc.url, p.RepoUrl)
			h, err := e.st.Q.GetGithubHook(ctx, tc.want)
			require.NoError(t, err)
			assert.Equal(t, "active", h.Status)
		})
	}
}

func TestGitHubRebindOwnerOnly(t *testing.T) {
	ctx := t.Context()
	e, _ := newCoordEnv(t)
	fake := githubtest.New()
	t.Cleanup(fake.Close)
	box, err := secrets.New(bytes.Repeat([]byte{5}, 32))
	require.NoError(t, err)
	gh := github.New(github.Config{PublicURL: h2PublicURL, APIURL: fake.URL(), WebURL: fake.URL(), Box: box}, e.st, nil, nil)
	e.apiSrv.GitHub = &api.GitHubDeps{Service: gh}
	in := api.NewInternal(e.apiSrv)
	e.coordSvc.SetAPI(in)
	connectGitHubUser(t, &h2Env{srv: e.srv}, fake, gh, "owner")
	fake.AddRepo(githubtest.Repo{ID: 99, FullName: "acme/widgets", Permissions: map[string]string{"owner": "admin"}})
	const id = "prj_widgets"
	const url = "https://github.com/acme/widgets"
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: id, Name: "Widgets", RepoUrl: new(url), CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, e.st.Q.SetProjectGithub(ctx, db.SetProjectGithubParams{ID: id, GithubRepoID: new(int64(42))}))
	require.NoError(t, gh.BindProject(ctx, id))
	before, err := e.st.Q.GetProject(ctx, id)
	require.NoError(t, err)
	require.Equal(t, new(int64(42)), before.GithubRepoID)
	require.Equal(t, new("not_found"), before.GithubBindStatus)
	unchanged := func(t *testing.T) {
		t.Helper()
		p, err := e.st.Q.GetProject(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, before, p)
		cards, err := e.st.Q.ListPendingAssistantConfirmations(ctx)
		require.NoError(t, err)
		assert.Empty(t, cards)
	}
	unchanged(t)
	assistant, err := e.coordSvc.CreateConversation(ctx, threads.CoordinatorParams{})
	require.NoError(t, err)
	b, err := bots.New(bots.Config{}, e.st).Create(ctx, bots.CreateParams{Name: new("Scout"), CreatedBy: bots.CreatedByOwner})
	require.NoError(t, err)
	bot, err := e.coordSvc.CreateConversation(ctx, threads.CoordinatorParams{BotID: b.Bot.ID})
	require.NoError(t, err)
	sp, err := e.coordSvc.CreateSpace(ctx, apigen.SpaceCreate{Name: "Alpha"})
	require.NoError(t, err)
	body := map[string]any{"repoUrl": url, "confirmRepoId": 99}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	path := "/api/v1/projects/" + id
	for _, tc := range []struct{ name, thread, kind, space string }{
		{"助手", assistant.ID, threads.KindAssistant, ""},
		{"Bot", bot.ID, threads.KindAssistant, ""},
		{"协调者", sp.ThreadID, threads.KindSpace, sp.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, patch := range []map[string]any{
				body,
				{"repoUrl": url, "confirmRepoId": 99, "githubGates": map[string]bool{"push": true, "pr": true}},
			} {
				args, err := json.Marshal(map[string]any{"op": "updateProject", "args": map[string]any{"id": id, "body": patch}})
				require.NoError(t, err)
				r := e.coordSvc.HostToolCall(ctx, threads.HostToolCall{
					ThreadID: tc.thread, Kind: tc.kind, SpaceID: tc.space, Name: coord.ToolOryn, Args: args, OwnerTurn: true,
				})
				assert.True(t, r.IsError, r.Text)
				if tc.kind == threads.KindAssistant {
					assert.Contains(t, r.Text, "confirmRepoId can only be chosen by the owner")
				} else {
					assert.Contains(t, r.Text, "unknown_tool")
				}
				unchanged(t)
			}
			// 即便直接调用内部 REST，或以后重放旧确认卡，也必须在执行处拦住。
			status, _, out, _ := in.Do(ctx, tc.thread, "PATCH", path, "application/json", raw, 4096)
			assert.Equal(t, 403, status, string(out))
			unchanged(t)
		})
	}
	t.Run("访问令牌", func(t *testing.T) {
		svc, err := auth.NewService(e.st, t.TempDir(), h2PublicURL)
		require.NoError(t, err)
		_, tok, err := svc.CreateAccessToken(ctx, auth.AccessTokenInput{
			Name: "agent", Scopes: auth.ScopeThreadsWrite | auth.ScopeThreadsMetaRead | auth.ScopeThreadsContentsRead, ExpiresIn: auth.AccessTokenDefaultTTL,
		})
		require.NoError(t, err)
		s := &api.Server{Deps: api.Deps{Config: e.apiSrv.Config, Store: e.st, AuthMiddleware: auth.Middleware(e.st)}}
		s.GitHub = e.apiSrv.GitHub
		s.Auth = &api.AuthDeps{Service: svc}
		srv := httptest.NewServer(api.NewRouter(s))
		defer srv.Close()
		r := (&h2Env{t: t, srv: srv}).do("PATCH", path, h2Cred{bearer: tok}, body)
		assert.Equal(t, 403, r.status, string(r.body))
		assert.Equal(t, "token_forbidden", r.code(t))
		unchanged(t)
	})
}

func TestGitHubTriggersAPI(t *testing.T) {
	e, fake, gh := newGitHubEnv(t)
	dev := h2DeviceToken(t, e)
	connectGitHubUser(t, e, fake, gh, "owner")
	fake.AddRepo(githubtest.Repo{ID: 42, FullName: "Acme/Widgets", OwnerID: 900})
	r := e.do("POST", "/api/v1/projects", dev, map[string]any{"name": "w", "repoUrl": "https://github.com/acme/widgets"})
	require.Equal(t, 201, r.status, string(r.body))
	var p struct{ ID string }
	r.json(t, &p)
	base := "/api/v1/projects/" + p.ID + "/github/triggers"

	r = e.do("POST", base, dev, map[string]any{"name": "m", "event": "mention", "prompt": "p"})
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "github_agent_required", r.code(t))
	r = e.do("POST", base, dev, map[string]any{"name": "l", "event": "issue_labeled", "prompt": "p"})
	assert.Equal(t, 400, r.status)
	assert.Equal(t, "invalid_request", r.code(t))

	r = e.do("POST", base, dev, map[string]any{"name": "Triage", "event": "issue_labeled", "label": "oryn", "prompt": "Triage {{url}}", "announce": false})
	require.Equal(t, 201, r.status, string(r.body))
	var tr struct {
		ID       string
		Label    string
		Announce bool
		Enabled  bool
	}
	r.json(t, &tr)
	assert.Regexp(t, `^ght_[0-9A-Z]{26}$`, tr.ID)
	assert.Equal(t, "oryn", tr.Label)
	assert.False(t, tr.Announce)
	assert.True(t, tr.Enabled)

	r = e.do("PATCH", "/api/v1/github/triggers/"+tr.ID, dev, map[string]any{"enabled": false})
	require.Equal(t, 200, r.status, string(r.body))
	r.json(t, &tr)
	assert.False(t, tr.Enabled)

	r = e.do("GET", base, dev, nil)
	require.Equal(t, 200, r.status)
	var list struct{ Triggers []struct{ ID string } }
	r.json(t, &list)
	require.Len(t, list.Triggers, 1)
	assert.Equal(t, tr.ID, list.Triggers[0].ID)

	assert.Equal(t, 204, e.do("DELETE", "/api/v1/github/triggers/"+tr.ID, dev, nil).status)
	assert.Equal(t, 404, e.do("DELETE", "/api/v1/github/triggers/"+tr.ID, dev, nil).status)
}

// touchReader 记录请求体是否被读过。
type touchReader struct{ read atomic.Bool }

func (r *touchReader) Read([]byte) (int, error) {
	r.read.Store(true)
	return 0, io.EOF
}

// 读体之前先排除：不存在的 hook 直接 401，读体预算满时直接 503，两者都不读请求体。
func TestGitHubWebhookRejectsBeforeReadingBody(t *testing.T) {
	e, fake, gh := newGitHubEnv(t)
	dev := h2DeviceToken(t, e)
	connectGitHubUser(t, e, fake, gh, "owner")
	fake.AddRepo(githubtest.Repo{ID: 42, FullName: "Acme/Widgets", OwnerID: 900, Permissions: map[string]string{"owner": "admin"}})
	r := e.do("POST", "/api/v1/projects", dev, map[string]any{"name": "w", "repoUrl": "https://github.com/acme/widgets"})
	require.Equal(t, 201, r.status, string(r.body))
	h, ok := fake.HookOf("Acme/Widgets", e.srv.URL+"/api/v1/public/github/webhook")
	require.True(t, ok)

	s := &api.Server{}
	s.GitHub = &api.GitHubDeps{Service: gh}
	send := func(hookID int64, length int64) (int, bool) {
		body := &touchReader{}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/public/github/webhook", body)
		req.ContentLength = length
		req.Header.Set("X-GitHub-Hook-ID", strconv.FormatInt(hookID, 10))
		rec := httptest.NewRecorder()
		s.ReceiveGitHubWebhook(rec, req)
		return rec.Code, body.read.Load()
	}

	code, read := send(h.ID+1, 10)
	assert.Equal(t, http.StatusUnauthorized, code)
	assert.False(t, read, "不存在的 hook 不读体")

	hold, ok := gh.ReserveWebhookBody(github.WebhookMaxBody)
	require.True(t, ok)
	hold2, ok := gh.ReserveWebhookBody(github.WebhookMaxBody)
	require.True(t, ok)
	code, read = send(h.ID, github.WebhookMaxBody)
	assert.Equal(t, http.StatusServiceUnavailable, code, "在途字节预算满")
	assert.False(t, read, "超预算时不读体")
	code, read = send(h.ID, -1)
	assert.Equal(t, http.StatusServiceUnavailable, code, "未声明长度按上限预占")
	assert.False(t, read)
	hold()
	hold2()
	code, read = send(h.ID, 10)
	assert.Equal(t, http.StatusUnauthorized, code, "预算恢复后照常读体、验签")
	assert.True(t, read)
}
