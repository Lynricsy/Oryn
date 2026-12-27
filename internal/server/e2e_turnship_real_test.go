package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 真实 omp 走通交付：一轮改完文件，下一轮由 agent 提交推送，前后都说得出带的是哪些文件。
func TestE2ETurnShipRealOmp(t *testing.T) {
	r := newRealRig(t, &doLLM{})
	r.create()
	orb := r.idle(r.id).OrbID
	dir := filepath.Join(r.drv.HomeDir(orb), "workspace")
	origin := filepath.Join(t.TempDir(), "origin.git")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	const id = "-c user.name=T -c user.email=t@example.com"
	git := func(args string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, strings.Fields(args)...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	write := func(p, s string) { require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644)) }
	git("init -q -b main")
	write("a.txt", "1\n")
	write("b.txt", "1\n")
	git("add .")
	git(id + " commit -qm base")
	git("init -q --bare " + origin)
	git("remote add origin " + origin)
	git("push -q origin main")
	write("b.txt", "主人先改的\n")

	say := func(text string) (turn string) {
		t.Helper()
		r.prompt(r.id, text)
		rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
		require.NoError(t, err)
		for _, e := range rows {
			if strings.Contains(string(e.Payload), `"role":"user"`) && strings.Contains(string(e.Payload), text) {
				turn = e.EntryID
			}
		}
		require.NotEmpty(t, turn)
		return turn
	}
	api := func(path, turn string) string {
		return "/api/v1/orbs/" + orb + "/git/" + path + "?thread=" + r.id + "&turn=" + turn
	}
	states := func(turn string) map[string]string {
		m := map[string]string{}
		require.Eventually(t, func() bool { // 收拍比回合结束晚一点
			var res apigen.GitTurnShip
			r.rest("GET", api("turn-ship", turn), nil, &res, 200)
			if len(res.Repos) == 0 {
				return false
			}
			assert.False(t, res.Repos[0].Unsure)
			for _, f := range res.Repos[0].Files {
				m[f.Path] = string(f.State)
				if f.Earlier {
					m[f.Path] += " earlier"
				}
			}
			return true
		}, time.Minute, 50*time.Millisecond)
		return m
	}

	one := say("改文件 DO(echo 2 > a.txt; echo 2 >> b.txt; echo n > n.txt)")
	assert.Equal(t, map[string]string{"a.txt": "to_commit", "b.txt": "to_commit earlier", "n.txt": "to_commit"}, states(one))

	two := say("交付 DO(git checkout -q -b fix; git add a.txt n.txt; git " + id + " commit -qm x; git push -q origin fix)")
	var got apigen.GitTurnShipped
	require.Eventually(t, func() bool {
		r.rest("GET", api("turn-shipped", two), nil, &got, 200)
		return len(got.Repos) == 1 && got.Repos[0].Known
	}, time.Minute, 50*time.Millisecond)
	res := got.Repos[0]
	assert.True(t, res.Moved && res.Pushed)
	assert.Equal(t, []string{"a.txt", "n.txt"}, res.Committed)
	assert.Equal(t, []string{"b.txt"}, res.Left)
	assert.False(t, res.Landed, "只推到了别的分支")
	assert.Equal(t, map[string]string{"a.txt": "pushed", "b.txt": "to_commit earlier", "n.txt": "pushed"}, states(one))
	git("push -q origin fix:main")
	assert.Equal(t, map[string]string{"a.txt": "landed", "b.txt": "to_commit earlier", "n.txt": "landed"}, states(one))
}
