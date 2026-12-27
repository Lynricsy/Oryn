package gitindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 各种索引格式都读得到最晚的 ctime；读不懂、对不上校验值的一律报错，不猜。
func TestNewest(t *testing.T) {
	for _, c := range []struct{ name, format, version string }{
		{"版本 2", "sha1", "2"}, {"版本 3", "sha1", "3"}, {"版本 4", "sha1", "4"}, {"SHA-256", "sha256", "2"}, {"SHA-256 版本 4", "sha256", "4"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			git := func(args ...string) {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-c", "index.version=" + c.version}, args...)...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
			}
			git("init", "-q", "--object-format="+c.format)
			names := []string{"a", "ab/1234567", "ab/12345678", "ab/" + strings.Repeat("长", 80), "z"}
			before := time.Now().Add(-time.Second).Unix()
			for _, p := range names {
				p = filepath.Join(dir, filepath.FromSlash(p))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(p), 0o600))
			}
			git("add", "-A")
			if c.version == "3" { // 有扩展标志的条目才会写成版本 3
				require.NoError(t, os.WriteFile(filepath.Join(dir, "later"), nil, 0o600))
				git("add", "-N", "later")
			}
			git("update-index", "--index-version", c.version)
			b, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
			require.NoError(t, err)
			require.Equal(t, c.version, string('0'+b[7]))
			got, err := Newest(b)
			require.NoError(t, err)
			require.GreaterOrEqual(t, got, before)
			require.LessOrEqual(t, got, time.Now().Unix())

			git("read-tree", "--empty")
			empty, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
			require.NoError(t, err)
			got, err = Newest(empty)
			require.NoError(t, err)
			require.Zero(t, got)

			b[20] ^= 1
			for _, bad := range [][]byte{nil, b, b[:len(b)-1], []byte("DIRC")} {
				_, err := Newest(bad)
				require.Error(t, err)
			}
		})
	}
}
