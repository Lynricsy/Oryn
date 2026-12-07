package host

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestMain 让测试二进制兼任 agy-exec：带 agyExecHelperEnv 时把参数交给 ExecMain（exec_linux_test.go 用）。
func TestMain(m *testing.M) {
	if os.Getenv(agyExecHelperEnv) == "1" {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == ExecCommand {
			args = args[1:]
		}
		os.Exit(ExecMain(args, os.Stderr))
	}
	os.Exit(m.Run())
}

// agyExecHelperEnv 非空时测试二进制扮演 `orynd agy-exec`。
const agyExecHelperEnv = "ORYN_TEST_AGY_EXEC"

// fakeAgy 是测试用的 agy 替身（shell 脚本）。agy 的环境是从零构造的，替身经脚本所在目录里的文件拿指令、留痕迹：
//
//	mode     各子命令的行为开关（见脚本）
//	calls    每次调用追加一行参数
//	starts   acp 父进程每次启动追加一行 pid
//	code     登录时收到的授权码
const fakeAgyScript = `#!/bin/sh
d=$(dirname "$0")
echo "$*" >> "$d/calls"
mode=$(cat "$d/mode" 2>/dev/null)
[ "$1" = "--gemini_dir" ] && shift 2
case "$1" in
--version)
	echo "Antigravity CLI v1.5.22 (build abc)"
	exit 0 ;;
usage)
	case "$mode" in
	*usage-old*) echo 'error: unexpected argument "usage"' >&2; exit 2 ;;
	esac
	echo "starting"
	echo '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"id":"gemini-5h","name":"5 hours","window":"5h","remaining_fraction":0.25,"reset_time":"2026-12-07T10:00:00Z"}]}]}}}'
	exit 0 ;;
-p)
	case "$mode" in
	*print-fail*) echo '{"status":"ERROR","error":"You are not logged in"}'; exit 1 ;;
	esac
	echo '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"displayName":"Claude","buckets":[{"bucketId":"3p-7d","displayName":"7 days","remainingFraction":0.5,"resetTime":1765101600}]}]}}}'
	exit 0 ;;
acp)
	if [ "$2" = "--login" ]; then
		case "$mode" in
		*login-old*) echo "Usage: agy acp [flags]"; exit 2 ;;
		esac
		echo "Please visit the following URL to sign in:"
		echo "  https://accounts.google.com/o/oauth2/v2/auth?client_id=x&state=y"
		echo "Paste the authorization code:"
		read -r code
		echo "$code" > "$d/code"
		if [ "$code" = "good-code" ]; then echo "Signed in"; exit 0; fi
		echo "error: invalid_grant: bad code $code" >&2
		exit 1
	fi
	echo "$$" >> "$d/starts"
	echo "boot $$" >&2
	case "$mode" in
	*crash*) exit 3 ;;
	esac
	while read -r line; do echo "got $line"; done
	exit 0 ;;
esac
echo "unknown $*" >&2
exit 9
`

// newFakeAgy 写好替身并返回它的目录（mode 文件按需写）。
func newFakeAgy(t *testing.T, mode string) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "agy")
	require.NoError(t, os.WriteFile(bin, []byte(fakeAgyScript), 0o755))
	setMode(t, dir, mode)
	return bin, dir
}

func setMode(t *testing.T, dir, mode string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mode"), []byte(mode), 0o644))
}

// lines 读替身留的痕迹文件，每行一项。
func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	return strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(b)), " ", "_"))
}

// testHost 建一个直接执行替身（不经 agy-exec）的 Host。
func testHost(t *testing.T, agyPath string, opts Options) *Host {
	t.Helper()
	opts.SkipSandbox = true
	if opts.Log == nil {
		opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg := Config{Dir: t.TempDir(), AgyPath: agyPath, AllowHosts: []string{"*.googleapis.com", "antigravity.google"}}
	h, err := New(cfg, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	return h
}

// eventually 每 10 ms 查一次 cond，至多等 d。
func eventually(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, d, 10*time.Millisecond, msg)
}
