package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/github/ghhistory"
)

func ms(clock string) int64 {
	t, _ := time.Parse(time.RFC3339, "2026-12-01T"+clock+"Z")
	return t.UnixMilli()
}

// 检查跑完的时刻取合入之前最晚的一项：跳过的、合入之后才跑完的不算；没有检查时为 0。
func TestMergedPulls(t *testing.T) {
	e := newEnv(t)
	p := e.boundProject()
	e.fake.MergedPullPages = []string{
		`[{"number":7,"createdAt":"2026-12-01T02:00:00Z","mergedAt":"2026-12-01T05:00:00Z","headRefName":"a",
		  "first":{"nodes":[{"commit":{"committedDate":"2026-12-01T01:00:00Z"}}]},
		  "last":{"nodes":[{"commit":{"committedDate":"2026-12-01T03:00:00Z","statusCheckRollup":{"contexts":{"nodes":[
		    {"conclusion":"SUCCESS","completedAt":"2026-12-01T03:30:00Z"},{"createdAt":"2026-12-01T03:40:00Z"},
		    {"conclusion":"SKIPPED","completedAt":"2026-12-01T04:00:00Z"},{"conclusion":"SUCCESS","completedAt":"2026-12-01T06:00:00Z"}]}}}}]}}]`,
		`[{"number":3,"createdAt":"2026-12-01T01:00:00Z","mergedAt":"2026-12-01T02:00:00Z","headRefName":"b",
		  "first":{"nodes":[{"commit":{"committedDate":"2026-12-01T01:00:00Z"}}]},"last":{"nodes":[{"commit":{"committedDate":"2026-12-01T01:00:00Z","statusCheckRollup":null}}]}}]`,
	}
	got, next, ok, err := e.s.MergedPulls(e.ctx, p, "")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []ghhistory.Pull{{Number: 7, Branch: "a", Opened: ms("02:00:00"), First: ms("01:00:00"), Pushed: ms("03:00:00"), Checked: ms("03:40:00"), Merged: ms("05:00:00")}}, got)
	got, next, _, err = e.s.MergedPulls(e.ctx, p, next)
	require.NoError(t, err)
	assert.Empty(t, next)
	assert.Equal(t, []ghhistory.Pull{{Number: 3, Branch: "b", Opened: ms("01:00:00"), First: ms("01:00:00"), Pushed: ms("01:00:00"), Merged: ms("02:00:00")}}, got)

	_, _, ok, err = e.s.MergedPulls(e.ctx, e.project("https://gitlab.com/acme/widgets"), "")
	require.NoError(t, err)
	assert.False(t, ok, "不在 github.com：不查")
}

// 只收成功和失败的；取消的运行、跳过的检查、没有真正开始的都不算。
func TestFinishedRuns(t *testing.T) {
	e := newEnv(t)
	p := e.boundProject()
	e.fake.RunPages = []string{`[{"id":11,"run_attempt":2,"head_branch":"a","conclusion":"success","created_at":"2026-12-01T01:00:00Z"},
		{"id":12,"run_attempt":1,"head_branch":"b","conclusion":"cancelled","created_at":"2026-12-01T01:00:00Z"},
		{"id":13,"run_attempt":1,"head_branch":"c","conclusion":"action_required","created_at":"2026-12-01T01:00:00Z"}]`}
	e.fake.RunJobs = map[string]string{"11": `[
		{"name":"web","run_attempt":1,"conclusion":"failure","started_at":"2026-12-01T01:00:00Z","completed_at":"2026-12-01T01:01:40Z"},
		{"name":"web","run_attempt":2,"conclusion":"success","started_at":"2026-12-01T02:00:00Z","completed_at":"2026-12-01T02:01:00Z"},
		{"name":"ios","run_attempt":2,"conclusion":"skipped","started_at":"2026-12-01T02:00:00Z","completed_at":"2026-12-01T02:00:00Z"},
		{"name":"go","run_attempt":2,"conclusion":"cancelled","started_at":null,"completed_at":"2026-12-01T02:00:00Z"}]`}
	runs, more, err := e.s.FinishedRuns(e.ctx, p, 1)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, []ghhistory.Run{{ID: 11, Attempt: 2, Branch: "a", At: ms("01:00:00")}, {ID: 12, Attempt: 1, Branch: "b", At: ms("01:00:00")}}, runs)
	jobs, err := e.s.RunJobs(e.ctx, p, 11)
	require.NoError(t, err)
	assert.Equal(t, []ghhistory.Job{{Name: "web", Attempt: 1, Failed: true, Seconds: 100}, {Name: "web", Attempt: 2, Seconds: 60}}, jobs)
}
