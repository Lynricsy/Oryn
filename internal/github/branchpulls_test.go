package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 逐页取完；冲突、草稿、检查各项个数按 GitHub 的枚举归类，跳过的不算；没有 PR 的分支不出现。
func TestBranchPulls(t *testing.T) {
	e := newEnv(t)
	p := e.boundProject()
	e.fake.BranchPullPages = []string{
		`[{"name":"a","associatedPullRequests":{"nodes":[{"number":7,"title":"feat: a","state":"OPEN","isDraft":true,"url":"https://github.com/acme/widgets/pull/7","mergeable":"CONFLICTING",
		  "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{
		    "checkRunCountsByState":[{"state":"SUCCESS","count":9},{"state":"SKIPPED","count":4},{"state":"TIMED_OUT","count":1},{"state":"IN_PROGRESS","count":2}],
		    "statusContextCountsByState":[{"state":"ERROR","count":1},{"state":"PENDING","count":1}]}}}}]}}]}},
		  {"name":"none","associatedPullRequests":{"nodes":[]}}]`,
		`[{"name":"b","associatedPullRequests":{"nodes":[{"number":3,"title":"b","state":"MERGED","isDraft":false,"url":"https://github.com/acme/widgets/pull/3","mergeable":"UNKNOWN","commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}}]}}]`,
	}
	got, err := e.s.BranchPulls(e.ctx, p)
	require.NoError(t, err)
	assert.Equal(t, map[string]apigen.ProjectRepoPull{
		"a": {Number: 7, Title: "feat: a", State: apigen.RepoPullOpen, Draft: true, URL: "https://github.com/acme/widgets/pull/7", Conflict: new(true),
			Checks: &apigen.ProjectRepoChecks{State: apigen.RepoChecksFailure, Passed: new(9), Failed: new(2), Pending: new(3)}},
		"b": {Number: 3, Title: "b", State: apigen.RepoPullMerged, URL: "https://github.com/acme/widgets/pull/3"},
	}, got)

	got, err = e.s.BranchPulls(e.ctx, e.project("https://gitlab.com/acme/widgets"))
	require.NoError(t, err)
	assert.Nil(t, got, "不在 github.com：不查")
}
