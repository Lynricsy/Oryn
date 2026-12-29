package orbdrt

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 另一个工作区先推基线，且使用完全相同的作者、时间和标题，不能按提交元数据猜归属。
func advanceRemote(f *undoFixture, name string) {
	f.t.Helper()
	other := filepath.Join(f.t.TempDir(), "peer")
	f.git("clone", "-q", "-b", "main", f.git("remote", "get-url", "origin"), other)
	writeFile(f.t, filepath.Join(other, name), "别人写的\n")
	gitIn(f.t, f.r.home, other, "add", "-A")
	gitIn(f.t, f.r.home, other, "commit", "-qm", "first")
	gitIn(f.t, f.r.home, other, "push", "-q", "origin", "main")
}

func TestTurnShippedRebase(t *testing.T) {
	for _, mode := range []string{"plain", "conflict", "squash", "drop", "twice", "pull", "merge", "abort", "expired", "off", "two-pushes", "unrelated", "before-turn"} {
		t.Run(mode, func(t *testing.T) {
			f := newShipFixture(t, map[string]string{"a": "base\n"})
			commit := func(path, msg string) {
				f.write(path, "本轮\n")
				f.git("add", path)
				f.git("commit", "-qm", msg)
			}
			if mode == "off" {
				f.git("config", "core.logAllRefUpdates", "false")
				f.remove(".git/logs")
			}
			if mode == "before-turn" {
				commit("earlier", "first")
			}
			f.turn("t", func() {
				commit("a", "first")
				if mode == "two-pushes" {
					f.git("push", "-q", "origin", "main")
				}
				commit("b", "second")
				if mode == "conflict" || mode == "abort" {
					advanceRemote(f, "a")
				} else {
					advanceRemote(f, "theirs")
				}
				_, err := gitTry(f.r.home, f.top, "push", "-q", "origin", "main")
				require.Error(t, err)
				if mode != "pull" {
					f.git("fetch", "-q", "origin")
				}
				switch mode {
				case "conflict", "abort":
					_, err := gitTry(f.r.home, f.top, "rebase", "origin/main")
					require.Error(t, err)
					if mode == "abort" {
						f.git("rebase", "--abort")
						return
					}
					f.write("a", "解决冲突\n")
					f.git("add", "a")
					f.git("-c", "core.editor=true", "rebase", "--continue")
				case "squash", "drop":
					t.Setenv("GIT_SEQUENCE_EDITOR", "sed -i '2s/^pick/"+mode+"/'")
					f.git("-c", "core.editor=true", "rebase", "-i", "origin/main")
					require.Equal(t, "1", f.git("rev-list", "--count", "origin/main..HEAD"))
				case "pull":
					f.git("pull", "--rebase", "origin", "main")
				case "merge":
					f.git("merge", "-q", "--no-edit", "origin/main")
				case "unrelated":
					f.git("reset", "--hard", "origin/main")
					commit("extra", "first")
				default:
					f.git("rebase", "-q", "origin/main")
					if mode == "twice" {
						advanceRemote(f, "theirs-again")
						f.git("fetch", "-q", "origin")
						f.git("rebase", "-q", "origin/main")
					}
				}
				f.git("push", "-q", "origin", "main")
				if mode == "expired" {
					f.git("reflog", "expire", "--expire=now", "--all")
				}
			})
			got := f.shipped("t")
			if mode != "abort" {
				assert.True(t, got.Landed && got.Pushed)
			}
			switch mode {
			case "plain", "pull", "conflict", "twice", "two-pushes":
				assert.Equal(t, []string{"a", "b"}, got.Committed)
				assert.Equal(t, "head_moved", f.unavailable("t"))
			default:
				assert.Nil(t, got.Committed)
			}
		})
	}
}

func TestTurnShippedRebaseBoundaries(t *testing.T) {
	f := newShipFixture(t, nil)
	f.turn("t", func() {
		f.write("mine", "x\n")
		f.git("add", "mine")
		f.git("commit", "-qm", "first")
		advanceRemote(f, "upstream")
		f.git("pull", "--rebase", "origin", "main")
		f.git("push", "-q", "origin", "main")
		f.write("later", "y\n")
		f.git("add", "later")
		f.git("commit", "-qm", "later")
		f.git("push", "-q", "origin", "main")
	})
	f.turn("next", func() {
		f.write("next", "z\n")
		f.git("add", "next")
		f.git("commit", "-qm", "next")
	})
	assert.Equal(t, []string{"later", "mine"}, f.shipped("t").Committed)
	advanceRemote(f, "between")
	f.git("fetch", "origin")
	f.git("switch", "-q", "--detach", "origin/main")
	f.wake("next", func() {})
	assert.Nil(t, f.shipped("next").Committed, "段间切换不能算到本轮")
	f.git("reflog", "expire", "--expire=now", "--all")
	assert.Nil(t, f.shipped("t").Committed, "收拍后的日志已清理")
}

func TestTurnShippedRebaseLinked(t *testing.T) {
	f := newShipFixture(t, nil)
	lib := f.r.linkedMountDir("lib")
	f.git("clone", "-q", "-b", "main", f.git("remote", "get-url", "origin"), lib)
	writeFile(t, f.r.linkedReposPath(), `[{"mount":"lib","ok":true}]`)
	f.repos = append(f.repos, turnRepo{mount: "lib", top: lib})
	f.turn("t", func() {
		f.write("main-only", "x")
		f.git("add", "-A")
		f.git("commit", "-qm", "main")
		advanceRemote(f, "other")
		f.git("pull", "--rebase", "origin", "main")
		f.git("push", "-q", "origin", "main")
		writeFile(t, filepath.Join(lib, "lib-only"), "y")
		gitIn(t, f.r.home, lib, "add", "-A")
		gitIn(t, f.r.home, lib, "commit", "-qm", "lib")
		gitIn(t, f.r.home, lib, "pull", "--rebase", "origin", "main")
		gitIn(t, f.r.home, lib, "push", "-q", "origin", "main")
	})
	res := shipGet[apigen.GitTurnShipped](f, f.r.handleGitTurnShipped, "t")
	require.Len(t, res.Repos, 2)
	assert.Equal(t, []string{"main-only"}, res.Repos[0].Committed)
	assert.Equal(t, []string{"lib-only"}, res.Repos[1].Committed)
}
