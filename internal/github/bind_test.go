package github

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// project 建一个仓库地址为 repoURL 的项目。
func (e *testEnv) project(repoURL string) string {
	e.t.Helper()
	id := ids.New("prj")
	var u *string
	if repoURL != "" {
		u = &repoURL
	}
	require.NoError(e.t, e.st.Q.CreateProject(e.ctx, db.CreateProjectParams{ID: id, Name: id, RepoUrl: u, CreatedAt: 1, UpdatedAt: 1}))
	return id
}

func (e *testEnv) getProject(id string) db.Project {
	e.t.Helper()
	p, err := e.st.Q.GetProject(e.ctx, id)
	require.NoError(e.t, err)
	return p
}

// widgets 在假服务上建 Acme/Widgets（id 42）。
func (e *testEnv) widgets() *githubtest.Repo {
	e.t.Helper()
	return e.fake.AddRepo(githubtest.Repo{ID: 42, FullName: "Acme/Widgets", OwnerID: 900})
}

// userEnv 配好 OAuth App 并连接我的账号 owner。
func (e *testEnv) userEnv() {
	e.t.Helper()
	e.oauthApp()
	e.fake.AddUser(1, "owner", "The Owner")
	require.NoError(e.t, e.connect(slotUser, "c-owner", "owner"))
}

func TestBindProject(t *testing.T) {
	e := newEnv(t)
	e.widgets()
	// 我的账号未连接：什么都不做
	p := e.project("https://github.com/acme/widgets.git")
	require.NoError(t, e.s.BindProject(e.ctx, p))
	assert.Nil(t, ProjectGitHubAPI(e.getProject(p), nil))

	e.userEnv()
	require.NoError(t, e.s.BindProject(e.ctx, p))
	row := e.getProject(p)
	require.NotNil(t, row.GithubRepoID)
	assert.EqualValues(t, 42, *row.GithubRepoID)
	assert.Nil(t, row.GithubBindStatus)
	api := ProjectGitHubAPI(row, nil)
	require.NotNil(t, api)
	assert.Equal(t, "acme/widgets", api.FullName)
	assert.True(t, api.Bound)
	assert.Nil(t, api.BindStatus)
	assert.True(t, api.Listen.Reviews && api.Listen.Comments && api.Listen.Ci)
	repoID := int64(42)
	bound, err := e.st.Q.ListProjectsByGithubRepo(e.ctx, &repoID)
	require.NoError(t, err)
	assert.Len(t, bound, 1)

	// 非 github.com、路径不是两段：不绑定、也没有原因
	gitlab := e.project("https://gitlab.com/acme/widgets")
	deep := e.project("https://github.com/acme/widgets/extra")
	for _, id := range []string{gitlab, deep} {
		require.NoError(t, e.s.BindProject(e.ctx, id))
		assert.Nil(t, ProjectGitHubAPI(e.getProject(id), nil), id)
	}

	// 读不到的仓库：未绑定，原因 not_found
	other := e.project("https://github.com/acme/other")
	require.NoError(t, e.s.BindProject(e.ctx, other))
	api = ProjectGitHubAPI(e.getProject(other), nil)
	require.NotNil(t, api)
	assert.False(t, api.Bound)
	require.NotNil(t, api.BindStatus)
	assert.EqualValues(t, "not_found", *api.BindStatus)

	// 组织限制 / SSO：保留仓库 id，暂停接收事件；恢复后清空原因
	for _, kind := range []string{"org_restricted", "sso_required"} {
		e.fake.Lock()
		e.fake.Repos[0].Restricted = kind
		e.fake.Unlock()
		require.NoError(t, e.s.BindProject(e.ctx, p))
		row = e.getProject(p)
		assert.Equal(t, &repoID, row.GithubRepoID, kind)
		require.NotNil(t, row.GithubBindStatus, kind)
		assert.Equal(t, kind, *row.GithubBindStatus)
		bound, err = e.st.Q.ListProjectsByGithubRepo(e.ctx, &repoID)
		require.NoError(t, err)
		assert.Empty(t, bound, kind)
		plan := &orbs.DefaultSetup{Store: e.st}
		_, err = plan.Plan(e.ctx, db.Orb{ProjectID: &p})
		require.ErrorContains(t, err, map[string]string{"org_restricted": "组织管理员", "sso_required": "SSO"}[kind])
		e.fake.Lock()
		e.fake.Repos[0].Restricted = ""
		e.fake.Unlock()
		require.NoError(t, e.s.BindProjects(e.ctx))
		row = e.getProject(p)
		assert.Equal(t, &repoID, row.GithubRepoID)
		assert.Nil(t, row.GithubBindStatus)
		bound, err = e.st.Q.ListProjectsByGithubRepo(e.ctx, &repoID)
		require.NoError(t, err)
		require.Len(t, bound, 1)
		assert.Equal(t, p, bound[0].ID)
		ready, err := plan.Plan(e.ctx, db.Orb{ProjectID: &p})
		require.NoError(t, err)
		require.NotNil(t, ready.Params.Repo)
		assert.Equal(t, *row.RepoUrl, ready.Params.Repo.URL)
	}

	// 仓库地址改成非 GitHub：清空绑定
	require.NoError(t, e.st.Q.SetProjectRepoURL(e.ctx, db.SetProjectRepoURLParams{RepoUrl: new("https://gitlab.com/x/y"), GithubPrevUrls: "[]", UpdatedAt: 2, ID: p}))
	require.NoError(t, e.s.BindProject(e.ctx, p))
	assert.Nil(t, ProjectGitHubAPI(e.getProject(p), nil))
}

func TestBindRetakenName(t *testing.T) {
	e := newTriggerEnv(t)
	e.trustRule(apigen.IssueOpened)
	e.nameRetaken()
	require.NoError(t, e.s.BindProject(e.ctx, e.prj))
	row := e.getProject(e.prj)
	assert.Equal(t, new(int64(42)), row.GithubRepoID)
	assert.Equal(t, new("https://github.com/neworg/widgets"), row.RepoUrl)
	plan, err := (&orbs.DefaultSetup{Store: e.st}).Plan(e.ctx, db.Orb{ProjectID: &e.prj})
	require.NoError(t, err)
	require.NotNil(t, plan.Params.Repo)
	assert.Equal(t, "https://github.com/neworg/widgets", plan.Params.Repo.URL)
	other := issuesEvent("opened", assocIssue(9, "acme", "OWNER", "b"), "acme", "")
	other["repository"] = map[string]any{"id": 99, "full_name": "acme/widgets"}
	e.deliver("issues", other)
	assert.Empty(t, e.ct.created())

	// 迟到的改名通知不能把地址倒回旧仓库。
	e.deliver("repository", map[string]any{"action": "renamed", "repository": repoJSON()})
	assert.Equal(t, row.RepoUrl, e.getProject(e.prj).RepoUrl)
	assert.Equal(t, "neworg/widgets", e.hookRow(42).FullName)
}

func TestBindUnavailable(t *testing.T) {
	for _, code := range []int{403, 404} {
		t.Run(itoa(int64(code)), func(t *testing.T) {
			e := newTriggerEnv(t)
			e.trustRule(apigen.IssueOpened)
			e.nameRetaken()
			e.fake.Lock()
			e.fake.Fail = map[string]int{"GET /repositories/42": code}
			e.fake.Unlock()
			require.NoError(t, e.s.BindProject(e.ctx, e.prj))
			e.restart()
			require.NoError(t, e.s.BindProjects(e.ctx))
			require.NoError(t, e.s.ResyncHooks(e.ctx))
			p := e.getProject(e.prj)
			assert.Equal(t, new(int64(42)), p.GithubRepoID)
			assert.NotNil(t, p.GithubBindStatus)
			api := ProjectGitHubAPI(p, nil)
			require.NotNil(t, api)
			assert.False(t, api.Bound)
			assert.EqualValues(t, 42, api.RepoID)
			assert.NotNil(t, api.BindStatus)
			plan, err := (&orbs.DefaultSetup{Store: e.st}).Plan(e.ctx, db.Orb{ProjectID: &e.prj})
			assert.Error(t, err)
			assert.Nil(t, plan.Params.Repo)
			for id, full := range map[int64]string{42: "neworg/widgets", 99: "acme/widgets"} {
				ev := issuesEvent("opened", assocIssue(id, "owner", "OWNER", "b"), "owner", "")
				ev["repository"] = map[string]any{"id": id, "full_name": full}
				g := e.deliver("issues", ev)
				assert.Equal(t, "ignored:no_trigger", e.delivery(g).Outcome, full)
			}
			assert.Empty(t, e.ct.created())
			assert.EqualValues(t, 42, e.hookRow(42).RepoID)
		})
	}
}

func TestBindDeleted(t *testing.T) {
	e := newEnv(t)
	e.hookEnv()
	id := e.bindWidgets()
	h := e.hookRow(42)
	e.fake.Lock()
	e.fake.Repos = nil
	e.fake.Unlock()
	require.NoError(t, e.s.BindProject(e.ctx, id))
	e.restart()
	p := e.getProject(id)
	assert.Equal(t, new(int64(42)), p.GithubRepoID)
	assert.Equal(t, new("not_found"), p.GithubBindStatus)
	assert.Equal(t, h.HookID, e.hookRow(42).HookID)
}

func TestBindRetryByID(t *testing.T) {
	for _, code := range []int{429, 503} {
		t.Run(itoa(int64(code)), func(t *testing.T) {
			e := newTriggerEnv(t)
			e.nameRetaken()
			e.fake.Lock()
			e.fake.Fail = map[string]int{"GET /repositories/42": code}
			e.fake.Unlock()
			assert.Error(t, e.s.BindProject(e.ctx, e.prj))
			p := e.getProject(e.prj)
			assert.Equal(t, new(int64(42)), p.GithubRepoID)
			assert.Nil(t, p.GithubBindStatus)
			e.fake.Lock()
			e.fake.Fail = nil
			e.fake.Unlock()
			require.NoError(t, e.s.BindProjects(e.ctx))
			assert.Equal(t, new("https://github.com/neworg/widgets"), e.getProject(e.prj).RepoUrl)
		})
	}
}

func TestLateOwnerActions(t *testing.T) {
	e := newTaskEnv(t, apigen.GitHubTriggerInput{})
	e.nameRetaken()
	e.deliver("issues", issuesEvent("labeled", assocIssue(7, "alice", "MEMBER", "b"), "acme", "accepted"))
	assert.False(t, e.threadIssue(7).ImplAuthorized)
	comment := issueCommentEvent(7, false, "acme", "go ahead")
	comment["comment"].(map[string]any)["author_association"] = "OWNER"
	e.deliver("issue_comment", comment)
	assert.False(t, e.threadIssue(7).ImplAuthorized)
	e.trigger(apigen.GitHubTriggerInput{Name: "label", Event: apigen.IssueLabeled, Label: new("triage"), Prompt: "p"})
	e.deliver("issues", issuesEvent("labeled", assocIssue(8, "alice", "MEMBER", "b"), "acme", "triage"))
	assert.Len(t, e.ct.created(), 1, "只建了最初的任务")
}

func TestProjectGitHubAPIHookStatus(t *testing.T) {
	repoID, url, reason := int64(42), "https://github.com/acme/widgets", "not_found"
	bound := db.Project{RepoUrl: &url, GithubRepoID: &repoID}
	hook := func(id int64, status string) *db.GithubHook {
		return &db.GithubHook{RepoID: id, FullName: "acme/widgets", Status: status}
	}

	// 已绑定、没有 hook 行：省略 hookStatus
	api := ProjectGitHubAPI(bound, nil)
	require.NotNil(t, api)
	assert.Nil(t, api.HookStatus)
	// 每个状态都按原值映射（与 Hooks 一致）
	for _, st := range []string{"active", "no_admin", "org_restricted", "sso_required", "error"} {
		api = ProjectGitHubAPI(bound, hook(42, st))
		require.NotNil(t, api.HookStatus, st)
		assert.EqualValues(t, st, *api.HookStatus)
		assert.True(t, api.HookStatus.Valid(), st)
	}
	// 别的仓库的 hook 行不算
	assert.Nil(t, ProjectGitHubAPI(bound, hook(7, "active")).HookStatus)
	// 未绑定（只有原因）：不带 hookStatus
	api = ProjectGitHubAPI(db.Project{RepoUrl: &url, GithubBindStatus: &reason}, hook(42, "active"))
	require.NotNil(t, api)
	assert.Nil(t, api.HookStatus)
}

func TestBindProjectFollowsRename(t *testing.T) {
	e := newEnv(t)
	e.userEnv()
	e.widgets()
	p := e.project("https://github.com/acme/widgets.git")
	require.NoError(t, e.s.BindProject(e.ctx, p))
	require.NoError(t, e.st.Q.UpsertGithubPull(e.ctx, db.UpsertGithubPullParams{
		RepoID: 42, Number: 1, RepoFullName: "Acme/Widgets", Title: "t", State: "open", HeadRef: "h", HeadSha: "s",
		BaseRef: "main", AuthorLogin: "a", HtmlUrl: "u", UpdatedAt: 1,
	}))
	th := e.thread(p, 0)
	require.NoError(t, e.st.Q.UpsertGithubWatch(e.ctx, db.UpsertGithubWatchParams{
		Kind: "pull", RepoID: 42, FullName: "Acme/Widgets", Number: 1, ThreadID: th, Slot: "user",
	}))

	e.fake.Rename("Acme/Widgets", "acme/gadgets")
	require.NoError(t, e.s.BindProject(e.ctx, p))
	row := e.getProject(p)
	assert.Equal(t, "https://github.com/acme/gadgets", *row.RepoUrl)
	var prev []string
	require.NoError(t, json.Unmarshal([]byte(row.GithubPrevUrls), &prev))
	assert.Equal(t, []string{"https://github.com/acme/widgets.git"}, prev)
	assert.Equal(t, "acme/gadgets", ProjectGitHubAPI(row, nil).FullName)
	pull, err := e.st.Q.GetGithubPull(e.ctx, db.GetGithubPullParams{RepoID: 42, Number: 1})
	require.NoError(t, err)
	assert.Equal(t, "acme/gadgets", pull.RepoFullName)

	// 对象级 watch 的键跟着改名（否则新旧名字下各轮询一份）
	w, err := e.st.Q.GetGithubWatch(e.ctx, db.GetGithubWatchParams{Kind: "pull", FullName: "acme/gadgets", Number: 1})
	require.NoError(t, err)
	assert.Equal(t, th, w.ThreadID)
	// 已是新名：不再写
	require.NoError(t, e.s.BindProject(e.ctx, p))
	assert.Equal(t, row.GithubPrevUrls, e.getProject(p).GithubPrevUrls)
}

func TestFollowRenameKeepsFivePrevURLs(t *testing.T) {
	e := newEnv(t)
	e.userEnv()
	e.fake.AddRepo(githubtest.Repo{ID: 42, FullName: "acme/n0"})
	p := e.project("https://github.com/acme/n0")
	require.NoError(t, e.s.BindProject(e.ctx, p))
	from := "acme/n0"
	for _, n := range []string{"n1", "n2", "n3", "n4", "n5", "n6", "n1"} {
		e.fake.Rename(from, "acme/"+n)
		from = "acme/" + n
		require.NoError(t, e.s.BindProject(e.ctx, p))
	}
	var prev []string
	require.NoError(t, json.Unmarshal([]byte(e.getProject(p).GithubPrevUrls), &prev))
	assert.Equal(t, []string{
		"https://github.com/acme/n2", "https://github.com/acme/n3", "https://github.com/acme/n4",
		"https://github.com/acme/n5", "https://github.com/acme/n6",
	}, prev)
	assert.Equal(t, "https://github.com/acme/n1", *e.getProject(p).RepoUrl)
}

// 连接我的账号后在后台重新绑定全部项目。
func TestBindProjectsOnConnect(t *testing.T) {
	e := newEnv(t)
	e.widgets()
	p := e.project("https://github.com/Acme/Widgets")
	e.userEnv()
	assert.Nil(t, e.getProject(p).GithubRepoID, "绑定在任务队列里")
	e.drain()
	row := e.getProject(p)
	require.NotNil(t, row.GithubRepoID)
	assert.EqualValues(t, 42, *row.GithubRepoID)
}
