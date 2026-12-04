package workstate_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/github/githubtest"
	"github.com/Lynricsy/Oryn/internal/repos"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/workstate"
)

type pubs struct{}

func (pubs) Publish(context.Context, string) {}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// 外部仓库的镜像是惰性建的：项目还没有镜像时，第一次采样就请求克隆并给出 pending，克隆完成（Changed）后
// 重新核对成 unpushed。没有这一步，没打开过项目页的项目永远只有 unverified、不会提醒。
func TestColdMirrorThenUnpushed(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("没有 git")
	}
	ctx := context.Background()
	fake := githubtest.New()
	t.Cleanup(fake.Close)
	fake.GitRoot = t.TempDir()
	require.NoError(t, fake.InitRepo("acme/widgets"))
	data := t.TempDir()
	st, err := store.Open(ctx, data)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	w := workstate.New(st, pubs{})
	rs, err := repos.New(repos.Config{Dir: filepath.Join(data, "repos"), GitHubWebURL: fake.URL(), Changed: w.ProjectChanged}, st, nil, nil)
	require.NoError(t, err)
	t.Cleanup(rs.Close)
	w.SetRepos(rs)
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	url, pid := "https://github.com/acme/widgets", "prj_a"
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: pid, Name: "a", RepoUrl: &url, CreatedAt: 1, UpdatedAt: 1}))
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{ID: "T", ProjectID: &pid, Title: "t", TitleSource: "auto",
		State: "idle", SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work"}))

	// orb 里的工作区：从上游克隆，在 main 之上本地提交一次，不推送
	work := t.TempDir()
	git(t, work, "clone", "-q", fake.BarePath("acme/widgets"), ".")
	boundary := git(t, work, "rev-parse", "HEAD")
	git(t, work, "commit", "-q", "--allow-empty", "-m", "local")
	head := git(t, work, "rev-parse", "HEAD")

	require.NoError(t, w.Record(ctx, "T", pid, workstate.Sample{
		Head: head, Boundary: boundary, Commits: []string{head}, SampledAt: time.Now().UnixMilli(),
	}))
	row, err := st.Q.GetThreadWorkState(ctx, "T")
	require.NoError(t, err)
	assert.NotEqual(t, workstate.StateUnverified, row.State, "镜像缺失时请求克隆，而不是放弃核对")

	require.Eventually(t, func() bool {
		row, err := st.Q.GetThreadWorkState(ctx, "T")
		return err == nil && row.State == workstate.StateUnpushed && row.Unpushed != nil && *row.Unpushed == 1
	}, 20*time.Second, 20*time.Millisecond, "克隆完成后重新核对出 1 个未推送提交")

	// 推上去之后（推送事件 → Kick → 同步完成）变成已推送
	git(t, work, "push", "-q", "origin", "HEAD:refs/heads/feature")
	rs.Kick(pid)
	require.Eventually(t, func() bool {
		row, err := st.Q.GetThreadWorkState(ctx, "T")
		return err == nil && row.State == workstate.StatePushed
	}, 20*time.Second, 20*time.Millisecond)
}
