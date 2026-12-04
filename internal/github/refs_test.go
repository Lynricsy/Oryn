package github

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

func TestListRefs(t *testing.T) {
	e := newEnv(t)
	prj := e.boundProject()
	t0 := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	e.fake.AddIssue(githubtest.Issue{RepoID: 42, Number: 7, Title: "Login broken", Author: "alice", UpdatedAt: t0})
	e.fake.AddIssue(githubtest.Issue{RepoID: 42, Number: 3, Title: "Old", State: "closed", UpdatedAt: t0})
	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 12, Title: "Fix login redirect", UpdatedAt: t0.Add(time.Hour)}})
	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 13, Title: "Merged one", UpdatedAt: t0.Add(-time.Hour)}, MergedAt: t0})

	refs, err := e.s.ListRefs(e.ctx, prj, "")
	require.NoError(t, err)
	require.Len(t, refs, 3)
	assert.EqualValues(t, 12, refs[0].Number)
	assert.Equal(t, apigen.Pull, refs[0].Kind)
	assert.Equal(t, apigen.GitHubRefStateOpen, refs[0].State)
	assert.Equal(t, t0.Add(time.Hour).UnixMilli(), refs[0].UpdatedAt)
	assert.EqualValues(t, 7, refs[1].Number)
	assert.Equal(t, apigen.Issue, refs[1].Kind)
	assert.Equal(t, e.fake.URL()+"/Acme/Widgets/issues/7", refs[1].URL)
	assert.Equal(t, apigen.GitHubRefStateMerged, refs[2].State)

	refs, err = e.s.ListRefs(e.ctx, prj, " 7 ")
	require.NoError(t, err)
	require.Len(t, refs, 1)
	assert.EqualValues(t, 7, refs[0].Number)

	refs, err = e.s.ListRefs(e.ctx, prj, "99")
	require.NoError(t, err)
	assert.Empty(t, refs)

	e.fake.ResetCalls()
	refs, err = e.s.ListRefs(e.ctx, prj, "login")
	require.NoError(t, err)
	require.Len(t, refs, 2)
	calls := e.fake.CallsTo("GET", "/search/issues")
	require.Len(t, calls, 1)
	q, err := url.ParseQuery(calls[0].Query)
	require.NoError(t, err)
	assert.Equal(t, "login repo:acme/widgets", q.Get("q"))

	_, err = e.s.ListRefs(e.ctx, e.project("https://github.com/acme/other"), "")
	assert.Equal(t, "github_not_bound", err.(*Error).Code)
}
