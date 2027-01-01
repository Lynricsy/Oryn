package orbdrt

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 不手调拍摄函数：实际加载 orbd 下发的扩展，首个 bash 一获放行就覆盖同一路径，
// 经本地控制口拍摄，最后跨 link 从 HTTP 接口回看。若只在 agent_end 异步拍摄，第一轮就会串入第二轮。
func TestTurnSnapshotBarrier(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("需要 bun 执行 agent 扩展")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("需要 bash 执行工具写入")
	}
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	o := newOrbHTTP(t, cp, rt)
	f := newGitFixture(t, rt.home)
	setWorkdir(rt, f.repo)
	linked := rt.linkedMountDir("extra")
	gitIn(t, rt.home, rt.home, "clone", "-q", f.origin, linked)
	writeFile(t, rt.linkedReposPath(), `[{"mount":"extra","ok":true}]`)
	startAgent(t, cp, thread1, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, "testdata/turn_snapshots.ts", rt.extensionPath(), f.repo, linked)
	cmd.Env = append(os.Environ(), "HOME="+rt.home, "ORYN_THREAD_ID="+thread1, "ORYN_ARTIFACT_SOCK="+orbsock.Path(rt.home), "ORYN_RUNNER=0")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	for _, repo := range []struct{ mount, initial string }{{"", "changed"}, {"extra", "orig"}} {
		q := url.Values{"path": {"a.txt"}}
		if repo.mount != "" {
			q.Set("mount", repo.mount)
		}
		for _, tc := range []struct{ turn, from, to string }{{"first", repo.initial, "one"}, {"second", "one", "two"}, {"steer", "two", "three"}} {
			q.Set("turn", tc.turn)
			var res apigen.GitSnapshotDiff
			o.json(http.MethodGet, "/git/snapshot-diff", q, nil, http.StatusOK, &res)
			require.True(t, res.Available, "%s %s: %+v", repo.mount, tc.turn, res)
			require.NotNil(t, res.Diff)
			require.Contains(t, res.Diff.Patch, "\n-"+tc.from+"\n+"+tc.to+"\n")
		}
		q.Set("from", "first")
		q.Set("turn", "steer")
		span := snapshotDiffOf(t, o, q)
		require.NotNil(t, span.Diff)
		require.Contains(t, span.Diff.Patch, "\n-"+repo.initial+"\n+three\n")
		q.Del("from")
		q.Del("path")
		for _, turn := range []string{"overrun", "late"} {
			q.Set("turn", turn)
			late := snapshotDiffOf(t, o, q)
			require.False(t, late.Available, turn)
			require.NotNil(t, late.Reason)
			require.Equal(t, "misaligned", string(*late.Reason), turn)
		}
		q.Set("turn", "text")
		var text apigen.GitSnapshotDiff
		o.json(http.MethodGet, "/git/snapshot-diff", q, nil, http.StatusOK, &text)
		require.True(t, text.Available)
		require.NotNil(t, text.Files)
		require.Empty(t, *text.Files)
	}
}

// 收尾之后 agent 又被叫起来。经真实扩展与本地控制口走一遍，看每一轮最后列出哪些文件。
func TestTurnSnapshotResume(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("需要 bun 执行 agent 扩展")
	}
	for _, tc := range []struct {
		name   string
		args   []string
		killed []string
		reason string
	}{
		{name: "killed", reason: "incomplete"},
		{name: "revived", args: []string{"revive"}, killed: []string{"killed-1", "killed-2", "killed-3"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			rt := startRuntime(t, cp, nil)
			o := newOrbHTTP(t, cp, rt)
			f := newGitFixture(t, rt.home)
			setWorkdir(rt, f.repo)
			startAgent(t, cp, thread1, nil)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, bun, append([]string{"testdata/turn_resume.ts", rt.extensionPath(), f.repo}, tc.args...)...)
			cmd.Env = append(os.Environ(), "HOME="+rt.home, "ORYN_THREAD_ID="+thread1, "ORYN_ARTIFACT_SOCK="+orbsock.Path(rt.home), "ORYN_RUNNER=0")
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)

			files := func(turn string) ([]string, string) {
				var res apigen.GitSnapshotDiff
				o.json(http.MethodGet, "/git/snapshot-diff", url.Values{"turn": {turn}}, nil, http.StatusOK, &res)
				if !res.Available {
					require.NotNil(t, res.Reason)
					return nil, string(*res.Reason)
				}
				names := []string{}
				for _, c := range *res.Files {
					names = append(names, c.Path)
				}
				return names, ""
			}
			for turn, want := range map[string][]string{
				"again":       {"again-2"},
				"read":        {"read-1", "read-2"},
				"next":        {"next-1"},
				"after-skill": {"after-skill-1"},
				"steered":     {"steered-1", "steered-2"},
				"cleared":     {"cleared-1"},
				"restart":     {"restart-1", "restart-2"},
				"after-late":  {"after-late-1"},
				"killed":      tc.killed,
			} {
				got, reason := files(turn)
				if turn == "killed" && tc.reason != "" {
					require.Equal(t, tc.reason, reason, turn)
					continue
				}
				require.Empty(t, reason, turn)
				require.Equal(t, want, got, turn)
			}
			_, reason := files("late")
			require.Equal(t, "misaligned", reason)
			p, _, err := rt.previewUndo(t.Context(), []turnRepo{{top: f.repo}}, []string{"again"})
			require.NoError(t, err)
			require.Empty(t, p.Repos[0].Unavailable)
			require.False(t, p.Repos[0].Mixed)
			p, _, err = rt.previewUndo(t.Context(), []turnRepo{{top: f.repo}}, []string{"killed"})
			require.NoError(t, err)
			if tc.reason != "" {
				require.Equal(t, tc.reason, string(p.Repos[0].Unavailable[0].Reason))
			} else {
				require.True(t, p.Repos[0].Mixed, "中断期间说不清是谁改的")
			}
		})
	}
}
