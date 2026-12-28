package repos

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// historyRepo 造一段有合入的历史（时间依次递增一小时，末两次在第二天）：
//
//	base ── direct ── M1(合并 feat：f1、f2) ── squash(#7) ── M2(GitHub 合并 #9：g1)
func historyRepo(t *testing.T, bare string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	gitCmd(t, "", "clone", "-q", bare, dir)
	at := time.Date(2026, 11, 3, 20, 30, 0, 0, time.UTC)
	shas := map[string]string{}
	stamp := func() []string {
		at = at.Add(time.Hour)
		d := fmt.Sprintf("%d +0000", at.Unix())
		t.Setenv("GIT_AUTHOR_DATE", d)
		t.Setenv("GIT_COMMITTER_DATE", d)
		return []string{"-C", dir}
	}
	commit := func(name, file, body, msg string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0o644))
		gitCmd(t, "", "-C", dir, "add", ".")
		gitCmd(t, "", append(stamp(), "commit", "-q", "-m", msg)...)
		shas[name] = strings.TrimSpace(gitCmd(t, "", "-C", dir, "rev-parse", "HEAD"))
	}
	merge := func(name, branch, msg string) {
		gitCmd(t, "", "-C", dir, "checkout", "-q", "main")
		gitCmd(t, "", append(stamp(), "merge", "-q", "--no-ff", "-m", msg, branch)...)
		shas[name] = strings.TrimSpace(gitCmd(t, "", "-C", dir, "rev-parse", "HEAD"))
	}
	gitCmd(t, "", "-C", dir, "checkout", "-q", "-B", "main")
	commit("direct", "a.txt", "1\n2\n3\n", "fix: direct")
	gitCmd(t, "", "-C", dir, "checkout", "-q", "-b", "feat")
	commit("f1", "b.txt", "1\n2\n", "feat: f1")
	commit("f2", "b.txt", "1\n2\n3\n", "feat: f2")
	merge("M1", "feat", "merge(web): land feat")
	commit("squash", "a.txt", "1\n3\n", "fix(web): trim (#7)")
	gitCmd(t, "", "-C", dir, "checkout", "-q", "-b", "gh")
	commit("g1", "c.txt", "x\n", "add c")
	merge("M2", "gh", "Merge pull request #9 from acme/gh\n\nfeat: 加上 c")
	gitCmd(t, "", "-C", dir, "push", "-q", "origin", "main")
	return shas
}

func TestCommitHistory(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	sha := historyRepo(t, e.fake.BarePath("acme/widgets"))
	pid := e.project(t, "https://github.com/acme/widgets")
	ctx := context.Background()
	e.settle(t, pid)

	// 分支末端由线程推送；squash 合并只能靠 PR 编号找到线程
	work, squash := e.thread(t, pid), e.thread(t, pid)
	at := func(name string) int64 {
		c, err := e.svc.Commit(ctx, pid, sha[name])
		require.NoError(t, err)
		return c.TS
	}
	e.exec(t, `INSERT INTO repo_commit_threads (project_id, sha, thread_id, source, linked_at) VALUES (?, ?, ?, 'push', 1)`, pid, sha["f2"], work)
	e.exec(t, `UPDATE projects SET github_repo_id = 42 WHERE id = ?`, pid)
	e.exec(t, `INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES (?, 42, 7, 1)`, squash)
	record := func(thread, id string, seq int, ts int64, data string) {
		e.exec(t, `INSERT INTO entries (thread_id, seq, file, entry_id, type, ts, payload) VALUES (?, ?, 'a.jsonl', ?, 'custom', ?, ?)`,
			thread, seq, id, ts, []byte(`{"type":"custom","customType":"oryn-model-source","data":`+data+`}`))
	}
	// 合并之后换了 role，不影响之前的提交
	record(work, "r1", 1, at("f1")-1000, `{"v":1,"source":"role","model":"p/m","role":"Mare","alias":"slow"}`)
	record(work, "r2", 2, at("M1")+1000, `{"v":1,"source":"role","model":"p/n","role":"Cyrene"}`)
	record(squash, "s1", 1, at("direct"), `{"v":1,"source":"manual","model":"p/m"}`)

	subjects := func(l apigen.ProjectRepoCommitList) (out []string) {
		for _, c := range l.Commits {
			out = append(out, c.Subject)
		}
		return out
	}
	list, err := e.svc.Commits(ctx, pid, CommitsQuery{FirstParent: true, Stats: true, Limit: new(4)})
	require.NoError(t, err)
	assert.Equal(t, []string{"Merge pull request #9 from acme/gh", "fix(web): trim (#7)", "merge(web): land feat", "fix: direct"}, subjects(list))
	require.NotNil(t, list.Total)
	mainline := *list.Total
	assert.Greater(t, mainline, int64(3))

	m2, sq, m1 := list.Commits[0], list.Commits[1], list.Commits[2]
	assert.Equal(t, "feat: 加上 c", *m2.Title)
	assert.Equal(t, 9, *m2.Pull)
	assert.Nil(t, m2.Thread)
	assert.Equal(t, apigen.ProjectRepoCommitStat{Files: 1, Additions: 1, Merged: 1, FirstSubject: new("add c")}, *m2.Stat)
	assert.Equal(t, squash, sq.Thread.ID)
	assert.Nil(t, sq.Role, "手动选的模型没有 role")
	assert.Equal(t, apigen.ProjectRepoCommitStat{Files: 1, Deletions: 1}, *sq.Stat)
	assert.Equal(t, work, m1.Thread.ID, "合并提交取它带进来的分支末端")
	assert.Equal(t, apigen.ProjectRepoRole{Role: "Mare", Alias: new("slow")}, *m1.Role, "取合入那一刻的 role")
	assert.Equal(t, apigen.ProjectRepoCommitStat{Files: 1, Additions: 3, Merged: 2, FirstSubject: new("feat: f1")}, *m1.Stat)

	// 详情与列表是同一套归属
	for _, c := range list.Commits {
		d, err := e.svc.Commit(ctx, pid, c.Sha)
		require.NoError(t, err)
		assert.Equal(t, c.Thread, d.Thread, c.Subject)
		assert.Equal(t, c.Role, d.Role, c.Subject)
		assert.Equal(t, c.Title, d.Title, c.Subject)
		assert.Equal(t, c.Stat, d.Stat, c.Subject)
	}

	inner, err := e.svc.Commits(ctx, pid, CommitsQuery{Merge: sha["M1"]})
	require.NoError(t, err)
	assert.Equal(t, []string{"feat: f2", "feat: f1"}, subjects(inner))
	assert.EqualValues(t, 2, *inner.Total)
	first, err := e.svc.Commits(ctx, pid, CommitsQuery{Merge: sha["M1"], Limit: new(1)})
	require.NoError(t, err)
	assert.EqualValues(t, 2, *first.Total)
	rest, err := e.svc.Commits(ctx, pid, CommitsQuery{Merge: sha["M1"], Limit: new(1), Cursor: *first.NextCursor})
	require.NoError(t, err)
	assert.Equal(t, []string{"feat: f1"}, subjects(rest))
	assert.Nil(t, rest.NextCursor)
	none, err := e.svc.Commits(ctx, pid, CommitsQuery{Merge: sha["direct"]})
	require.NoError(t, err)
	assert.Empty(t, none.Commits)

	for q, want := range map[string][]string{
		"MARE":         {"merge(web): land feat", "feat: f2"},
		"trim #7":      {"fix(web): trim (#7)"},
		sha["g1"][:8]:  {"add c"},
		"feat nothing": nil,
	} {
		got, err := e.svc.Commits(ctx, pid, CommitsQuery{Q: q})
		require.NoError(t, err)
		assert.Equal(t, want, subjects(got), "q=%s", q)
		assert.EqualValues(t, len(want), *got.Total)
	}
	mine, err := e.svc.Commits(ctx, pid, CommitsQuery{Who: "role:Mare", FirstParent: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"merge(web): land feat"}, subjects(mine))

	// 按请求的时区切天
	sh := time.FixedZone("CST", 8*3600)
	act, err := e.svc.Activity(ctx, pid, "", "", sh)
	require.NoError(t, err)
	assert.False(t, act.StatsPending)
	// 种子仓库的首个提交是今天的，排在最前
	assert.Equal(t, apigen.ProjectRepoActivityDay{Date: "2026-11-04", Count: 4, Additions: new(7), Deletions: new(1)}, act.Days[1])
	utc, err := e.svc.Activity(ctx, pid, "", "", time.UTC)
	require.NoError(t, err)
	assert.Equal(t, []int{3, 1}, []int{utc.Days[1].Count, utc.Days[2].Count})
	who, err := e.svc.Activity(ctx, pid, "", "role:Mare", sh)
	require.NoError(t, err)
	require.Len(t, who.Days, 1)
	assert.Equal(t, 1, who.Days[0].Count)
	assert.Equal(t, act.People, who.People)
	assert.Contains(t, act.People, apigen.ProjectRepoPersonActivity{Key: "role:Mare", Role: m1.Role, Name: m1.AuthorName, Email: "t@example.com", Count: 1})

	// default 就是没有指定：照旧看 role，没有记录的仍是作者
	e.exec(t, `UPDATE threads SET agent_role = 'default' WHERE id IN (?, ?)`, work, squash)
	list, err = e.svc.Commits(ctx, pid, CommitsQuery{FirstParent: true, Limit: new(4)})
	require.NoError(t, err)
	assert.Nil(t, list.Commits[1].Role)
	assert.Equal(t, *m1.Role, *list.Commits[2].Role)

	// 派线程时指定过 agent 的，不管当时用什么模型都算它做的
	e.exec(t, `UPDATE threads SET agent_role = 'reviewer' WHERE id IN (?, ?)`, work, squash)
	list, err = e.svc.Commits(ctx, pid, CommitsQuery{Who: "agent:reviewer", FirstParent: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"fix(web): trim (#7)", "merge(web): land feat"}, subjects(list))
	reviewer := apigen.ProjectRepoRole{Role: "reviewer", Agent: new(true)}
	assert.Equal(t, reviewer, *list.Commits[1].Role)
	act, err = e.svc.Activity(ctx, pid, "", "", sh)
	require.NoError(t, err)
	assert.Contains(t, act.People, apigen.ProjectRepoPersonActivity{Key: "agent:reviewer", Role: &reviewer, Name: sq.AuthorName, Email: "t@example.com", Count: 2})

	n, err := e.svc.Counts(ctx, pid)
	require.NoError(t, err)
	assert.Equal(t, apigen.ProjectRepoCounts{Commits: mainline + 3, Mainline: mainline, Branches: n.Branches, Tags: n.Tags}, n)
	assert.Positive(t, n.Branches)
}

// 算过的改动大小写进镜像目录：重启后直接读，不再跑 git；写坏的行跳过后重算。
func TestCommitStatsPersist(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	historyRepo(t, e.fake.BarePath("acme/widgets"))
	pid := e.project(t, "https://github.com/acme/widgets")
	ctx := context.Background()
	e.settle(t, pid)
	q := CommitsQuery{FirstParent: true, Stats: true}
	want, err := e.svc.Commits(ctx, pid, q)
	require.NoError(t, err)

	file := filepath.Join(e.svc.dir(pid), statsFileName)
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	numstats := func() (n int) {
		for _, c := range e.trace.forDir(pid) {
			if strings.Contains(strings.Join(c[0], " "), "--numstat") {
				n++
			}
		}
		return n
	}
	restart := func() { e.svc.statCaches = map[string]*statCache{} }

	restart()
	before := numstats()
	got, err := e.svc.Commits(ctx, pid, q)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, before, numstats())

	// 最后一行只写了一半
	lines := strings.SplitAfter(strings.TrimSuffix(string(b), "\n"), "\n")
	last := lines[len(lines)-1]
	require.NoError(t, os.WriteFile(file, []byte(strings.TrimSuffix(string(b), last+"\n")+last[:45]), 0o600))
	restart()
	got, err = e.svc.Commits(ctx, pid, q)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, before+1, numstats())
}
