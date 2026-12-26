package repos

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func TestTagGroup(t *testing.T) {
	for name, want := range map[string]struct {
		prefix       string
		pre, version bool
	}{
		"v0.4.0":              {"", false, true},
		"1.2":                 {"", false, true},
		"v0.1.0-rc.12":        {"", true, true},
		"v2.0.0b1":            {"", true, true},
		"v1.0.0+linux":        {"", false, true},
		"desktop-v0.1.0-rc.3": {"desktop", true, true},
		"@scope/pkg@1.2.3":    {"@scope/pkg", false, true},
		"desktop-updater":     {"", false, false},
	} {
		prefix, pre, version := tagGroup(name)
		assert.Equal(t, want.prefix, prefix, name)
		assert.Equal(t, want.pre, pre, name)
		assert.Equal(t, want.version, version, name)
	}
}

func TestTagsAndCompare(t *testing.T) {
	e := newTestEnv(t, nil, nil, fakeGitHub{releases: map[string]string{"v0.2.0": "## 新功能\n- c"}})
	bare := e.fake.BarePath("acme/widgets")
	sha := historyRepo(t, bare)
	base := gitCmd(t, bare, "rev-list", "--count", sha["direct"])
	gitCmd(t, bare, "tag", "v0.1.0", sha["direct"])
	gitCmd(t, bare, "tag", "v0.2.0-rc.1", sha["M1"])
	gitCmd(t, bare, "tag", "desktop-v0.1.0", sha["M1"])
	gitCmd(t, bare, "tag", "-a", "-m", "第二版", "v0.2.0", sha["squash"])
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	ctx := context.Background()

	list, err := e.svc.Tags(ctx, pid)
	require.NoError(t, err)
	by := map[string]apigen.ProjectRepoTag{}
	for _, tag := range list.Tags {
		by[tag.Name] = tag
	}
	n := func(commits, mainline int) *apigen.ProjectRepoRangeCount {
		return &apigen.ProjectRepoRangeCount{Commits: commits, Mainline: mainline}
	}
	assert.Equal(t, "v0.2.0", *list.Latest)
	assert.Equal(t, n(2, 1), list.Unreleased, "v0.2.0 之后：M2 与它带进来的 g1")
	assert.Equal(t, "v0.1.0", *by["v0.2.0"].Previous, "正式版跳过中间的预发布")
	assert.Equal(t, sha["squash"], by["v0.2.0"].Commit, "附注标签取它指向的提交")
	assert.Equal(t, n(4, 2), by["v0.2.0"].Count)
	assert.Equal(t, "v0.1.0", *by["v0.2.0-rc.1"].Previous, "预发布接着更早的正式版")
	assert.Equal(t, n(3, 1), by["v0.2.0-rc.1"].Count)
	assert.Nil(t, by["desktop-v0.1.0"].Previous, "别的系列各算各的")
	assert.Equal(t, base, gitCmd(t, bare, "rev-list", "--count", "v0.1.0"))
	assert.Positive(t, by["v0.1.0"].Count.Commits, "第一版从头算起")

	got, err := e.svc.Compare(ctx, pid, "v0.1.0", "v0.2.0")
	require.NoError(t, err)
	require.Len(t, got.Commits, 2)
	assert.Equal(t, "fix(web): trim (#7)", got.Commits[0].Subject)
	assert.Equal(t, 2, got.Commits[1].Stat.Merged)
	assert.Equal(t, 4, got.Total)
	assert.Equal(t, 2, got.Mainline)
	// a.txt 少一行，b.txt 新增三行，都在根目录
	assert.Equal(t, []int{2, 3, 1}, []int{got.Files, got.Additions, got.Deletions})
	assert.Equal(t, []apigen.ProjectRepoArea{{Files: 2, Lines: 4}}, got.Areas)
	assert.False(t, got.StatsPending)

	all, err := e.svc.Compare(ctx, pid, "", "")
	require.NoError(t, err)
	assert.Nil(t, all.From)
	assert.Equal(t, sha["M2"], all.To)
	_, err = e.svc.Compare(ctx, pid, "nope", "")
	assert.Equal(t, "ref_not_found", errCode(err))
}

// 说明先取 GitHub Release，没有或问不到时取附注标签自己的；轻量标签没有说明（不把提交说明当成它的），只重复版本号的不算。
func TestReleaseNotes(t *testing.T) {
	e := newTestEnv(t, nil, nil, fakeGitHub{releases: map[string]string{"v0.2.0": "## 新功能", "v0.3.0": ""}, avatarErr: limitedErr{}})
	bare := e.fake.BarePath("acme/widgets")
	sha := historyRepo(t, bare)
	gitCmd(t, bare, "tag", "v0.1.0", sha["f1"])
	gitCmd(t, bare, "tag", "-a", "-m", "第一版\n\n- a", "v0.1.1", sha["f1"])
	gitCmd(t, bare, "tag", "-a", "-m", "Widgets 0.1.2", "v0.1.2", sha["f1"])
	gitCmd(t, bare, "tag", "-a", "-m", "标签自己的", "v0.2.0", sha["f1"])
	gitCmd(t, bare, "tag", "v0.3.0", sha["f1"])
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	ctx := context.Background()
	limited := &apigen.ProjectRepoPullsIssue{Reason: apigen.RepoPullsRateLimited}
	url := "https://github.com/acme/widgets/releases/tag/v0.2.0"
	for tag, want := range map[string]apigen.ProjectRepoReleaseNotes{
		"v0.1.0": {Issue: limited},
		"v0.1.1": {Body: new("第一版\n\n- a"), Issue: limited},
		"v0.1.2": {Issue: limited},
		"v0.2.0": {Body: new("## 新功能"), URL: &url},
		"v0.3.0": {},
	} {
		got, err := e.svc.ReleaseNotes(ctx, pid, tag, false)
		require.NoError(t, err, tag)
		assert.Equal(t, want, got, tag)
	}
	for tag, code := range map[string]string{"nope": "ref_not_found", "v*": "invalid_request", "v0.1": "ref_not_found"} {
		_, err := e.svc.ReleaseNotes(ctx, pid, tag, false)
		assert.Equal(t, code, errCode(err), tag)
	}
}

// 没问到的只记一会儿：手动重试马上再问；问到之后不重复问。
func TestReleaseNotesRetry(t *testing.T) {
	gh := &flakyNotes{fail: true}
	e := newTestEnv(t, nil, nil, gh)
	bare := e.fake.BarePath("acme/widgets")
	gitCmd(t, bare, "tag", "v1.0.0", historyRepo(t, bare)["f1"])
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	get := func(retry bool) apigen.ProjectRepoReleaseNotes {
		t.Helper()
		got, err := e.svc.ReleaseNotes(context.Background(), pid, "v1.0.0", retry)
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, apigen.RepoPullsRateLimited, get(false).Issue.Reason)
	gh.fail = false
	assert.NotNil(t, get(false).Issue, "刚失败过，不马上再问")
	assert.Equal(t, "说明", *get(true).Body)
	assert.Equal(t, "说明", *get(true).Body)
	assert.Equal(t, 2, gh.calls)
}

type flakyNotes struct {
	fakeGitHub
	fail  bool
	calls int
}

func (f *flakyNotes) ReleaseNotes(context.Context, string, string) (string, string, error) {
	f.calls++
	if f.fail {
		return "", "", limitedErr{}
	}
	return "说明", "https://github.com/acme/widgets/releases/tag/v1.0.0", nil
}
