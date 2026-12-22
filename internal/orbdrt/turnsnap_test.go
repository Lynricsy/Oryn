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
