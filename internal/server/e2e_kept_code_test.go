package server

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 没推送的代码因为冲突没放回，之后冲突没了：看差异不动仓库、不往对话里写；点放回才放，并告诉 agent 一次。
func TestE2EKeptCodeCompare(t *testing.T) {
	r := newCopiesRig(t, "")
	id := r.create()
	dir := filepath.Join(r.drv.HomeDir(r.thread(id).OrbID), "workspace", "repo")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, out)
		return string(out)
	}
	write := func(name, s string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644))
	}
	code := func() (out apigen.KeptCode) {
		r.rest("GET", "/api/v1/threads/"+id+"/kept-code", nil, &out, http.StatusOK)
		return out
	}
	restore := func(kept, mode string) (res apigen.KeptRestoreResult) {
		t.Helper()
		r.rest("POST", "/api/v1/threads/"+id+"/kept-code/"+kept+"/restore", map[string]any{"mode": mode}, &res, http.StatusOK)
		return res
	}

	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	git("init", "-q", "-b", "main")
	write("a.txt", "mine\n")
	git("add", ".")
	git("commit", "-q", "-m", "mine")
	write("new.txt", "new\n")
	r.say(id)
	require.Eventually(t, func() bool { c := code(); return c.Pending == nil && len(c.Repos) == 1 }, time.Minute, 50*time.Millisecond)

	// 误删后又新建了一个，里面有同名文件
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	git("init", "-q", "-b", "main")
	write("new.txt", "in the way\n")
	r.say(id)
	var kept string
	require.Eventually(t, func() bool {
		for _, k := range code().Repos {
			if !k.Current {
				kept = k.ID
			}
		}
		return kept != ""
	}, time.Minute, 50*time.Millisecond)
	require.Equal(t, apigen.KeptRestoreResultStateChoose, restore(kept, "auto").State)

	look := func() string {
		files, err := filepath.Glob(filepath.Join(dir, "*"))
		require.NoError(t, err)
		return fmt.Sprint(files, git("status", "--porcelain", "-b"), git("for-each-ref"), git("stash", "list"), r.entries(id))
	}
	compare := func(want apigen.KeptRestoreResultState) {
		t.Helper()
		before := look()
		res := restore(kept, "compare")
		assert.Equal(t, want, res.State)
		require.NotNil(t, res.Patch)
		assert.Contains(t, *res.Patch, "+new")
		time.Sleep(500 * time.Millisecond) // 真写进对话的话，这时已经到了
		assert.Equal(t, before, look())
		assert.Equal(t, "idle", r.thread(id).State)
	}
	compare(apigen.KeptRestoreResultStateChoose)
	require.NoError(t, os.Remove(filepath.Join(dir, "new.txt")))
	compare(apigen.KeptRestoreResultStateReady)

	n := r.entries(id)
	require.Equal(t, apigen.KeptRestoreResultStateRestored, restore(kept, "auto").State)
	assert.Contains(t, git("log", "--format=%s"), "mine")
	assert.Contains(t, git("status", "--porcelain"), "?? new.txt")
	require.Eventually(t, func() bool { return r.entries(id) > n && r.thread(id).State == "idle" }, time.Minute, 50*time.Millisecond, "放回之后告诉 agent")
}
