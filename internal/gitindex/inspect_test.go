package gitindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 各种索引格式都读得到最晚的 ctime、稀疏与拆分标志；读不懂、对不上校验值的一律报错，不猜。
func TestInspect(t *testing.T) {
	for _, c := range []struct{ name, format, version string }{
		{"版本 2", "sha1", "2"}, {"版本 3", "sha1", "3"}, {"版本 4", "sha1", "4"}, {"SHA-256", "sha256", "2"}, {"SHA-256 版本 4", "sha256", "4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-c", "index.version=" + c.version}, args...)...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
				return string(out)
			}
			write := func(p string) {
				t.Helper()
				p = filepath.Join(dir, filepath.FromSlash(p))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(p), 0o600))
			}
			read := func() []byte {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
				require.NoError(t, err)
				return b
			}
			inspect := func() Info {
				t.Helper()
				info, err := Inspect(read())
				require.NoError(t, err)
				return info
			}
			git("init", "-q", "--object-format="+c.format)
			for _, p := range []string{"a", "ab/1234567", "ab/12345678", "ab/" + strings.Repeat("长", 80), "later"} {
				write(p)
			}
			git("add", "a", "ab")
			if c.version == "3" { // 有扩展标志的条目才会写成版本 3
				git("add", "-N", "later")
			}
			time.Sleep(1100 * time.Millisecond) // 最后一条的 ctime 晚一秒：前面有一条读错位就取不到它
			write("z")
			git("add", "z")
			git("update-index", "--index-version", c.version)
			require.Equal(t, c.version, string('0'+read()[7]))
			m := regexp.MustCompile(`ctime: (\d+):`).FindStringSubmatch(git("ls-files", "--debug", "z"))
			require.Len(t, m, 2)
			last, err := strconv.ParseInt(m[1], 10, 64)
			require.NoError(t, err)
			require.Equal(t, Info{Newest: last}, inspect())

			git("update-index", "--skip-worktree", "ab/1234567")
			require.True(t, inspect().SkipWorktree)
			git("update-index", "--no-skip-worktree", "ab/1234567")
			require.False(t, inspect().SkipWorktree)
			git("update-index", "--split-index")
			require.True(t, inspect().Split)
			git("update-index", "--no-split-index")
			require.False(t, inspect().Split)

			b := read()
			b[20] ^= 1
			for _, bad := range [][]byte{nil, b, b[:len(b)-1], []byte("DIRC")} {
				_, err := Inspect(bad)
				require.Error(t, err)
			}
			git("read-tree", "--empty")
			require.Zero(t, inspect())
		})
	}
}
