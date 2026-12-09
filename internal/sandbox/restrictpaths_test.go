//go:build linux

package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pathsHelperEnv 携带 RestrictPaths 助手进程的参数（JSON）；非空即表示当前进程是助手。
const pathsHelperEnv = "ORYN_RESTRICT_PATHS_HELPER"

// pathsHelperArgs 是父测试交给 RestrictPaths 助手的参数与要试的操作。
type pathsHelperArgs struct {
	ReadWrite []string `json:"rw"`
	ReadOnly  []string `json:"ro"`
	Exec      []string `json:"exec"`
	// Read / Write / Run 是要尝试的读文件、在目录里建文件、执行程序；结果按顺序记成 "ok" 或错误文本。
	Read  []string `json:"read"`
	Write []string `json:"write"`
	Run   []string `json:"run"`
}

// pathsHelperResult 是助手打印到 stdout 的一行 JSON。
type pathsHelperResult struct {
	Applied bool     `json:"applied"`
	Error   string   `json:"error,omitempty"`
	Read    []string `json:"read"`
	Write   []string `json:"write"`
	Run     []string `json:"run"`
}

func outcome(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

// TestHelperRestrictPaths 只在助手进程里运行：施加 RestrictPaths 后逐项尝试并汇报。
func TestHelperRestrictPaths(t *testing.T) {
	raw := os.Getenv(pathsHelperEnv)
	if raw == "" {
		t.Skip("helper process only")
	}
	var a pathsHelperArgs
	var res pathsHelperResult
	defer func() {
		b, _ := json.Marshal(res)
		_, _ = os.Stdout.Write(append([]byte("RESULT "), append(b, '\n')...))
	}()
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		res.Error = err.Error()
		return
	}
	applied, err := RestrictPaths(a.ReadWrite, a.ReadOnly, a.Exec)
	res.Applied = applied
	if err != nil {
		res.Error = err.Error()
		return
	}
	for _, p := range a.Read {
		_, err := os.ReadFile(p)
		res.Read = append(res.Read, outcome(err))
	}
	for _, d := range a.Write {
		res.Write = append(res.Write, outcome(os.WriteFile(filepath.Join(d, "probe"), []byte("x"), 0o600)))
	}
	for _, p := range a.Run {
		res.Run = append(res.Run, outcome(exec.Command(p).Run()))
	}
}

// RestrictPaths 在子进程里施加：白名单里的读、写、执行照常，白名单外的读文件、建文件与执行都被 Landlock 挡住（EACCES）。
func TestRestrictPaths(t *testing.T) {
	if abi, err := Probe(); err != nil || abi < 1 {
		if requireSandbox() {
			t.Fatalf("Landlock 不可用：%v", err)
		}
		t.Skipf("Landlock 不可用：%v", err)
	}
	trueBin, err := exec.LookPath("true")
	require.NoError(t, err)
	execPaths, err := ExecPaths(trueBin)
	require.NoError(t, err)

	base := t.TempDir()
	rw := filepath.Join(base, "rw")
	ro := filepath.Join(base, "ro")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{rw, ro, outside} {
		require.NoError(t, os.Mkdir(d, 0o700))
	}
	roFile := filepath.Join(ro, "allowed.txt")
	single := filepath.Join(base, "single.txt") // 单个文件的只读规则：它所在的目录不在白名单里
	secret := filepath.Join(outside, "secret.txt")
	for _, f := range []string{roFile, single, secret} {
		require.NoError(t, os.WriteFile(f, []byte("data"), 0o600))
	}
	// 白名单外的可执行文件：内容与 true 相同，只是路径不在 exec 名单里
	deniedTrue := filepath.Join(outside, "true")
	src, err := os.Open(execPaths[0])
	require.NoError(t, err)
	dst, err := os.OpenFile(deniedTrue, os.O_CREATE|os.O_WRONLY, 0o755)
	require.NoError(t, err)
	_, err = io.Copy(dst, src)
	require.NoError(t, err)
	require.NoError(t, errors.Join(src.Close(), dst.Close()))

	args, err := json.Marshal(pathsHelperArgs{
		ReadWrite: []string{rw, "/dev/null"},
		// 动态链接的 true 要读的共享库
		ReadOnly: []string{ro, single, "/usr/lib", "/usr/lib64", "/lib", "/lib64", "/etc/ld.so.cache", filepath.Join(base, "missing")},
		Exec:     execPaths,
		Read:     []string{roFile, single, secret},
		Write:    []string{rw, ro, outside},
		Run:      []string{execPaths[0], deniedTrue},
	})
	require.NoError(t, err)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRestrictPaths$", "-test.v=false")
	cmd.Env = append(os.Environ(), pathsHelperEnv+"="+string(args))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, "helper failed: %s\n%s", out, stderr.String())
	var res pathsHelperResult
	var found bool
	for line := range strings.SplitSeq(string(out), "\n") {
		if rest, ok := strings.CutPrefix(line, "RESULT "); ok {
			require.NoError(t, json.Unmarshal([]byte(rest), &res))
			found = true
		}
	}
	require.True(t, found, "no RESULT line in helper output: %s", out)
	require.Empty(t, res.Error)
	require.True(t, res.Applied)

	assert.Equal(t, "ok", res.Read[0], "只读目录里的文件可读")
	assert.Equal(t, "ok", res.Read[1], "单个文件的只读规则生效")
	assert.Contains(t, res.Read[2], "permission denied", "白名单外的文件读不到")
	assert.Equal(t, "ok", res.Write[0], "读写目录可建文件")
	assert.Contains(t, res.Write[1], "permission denied", "只读目录不能建文件")
	assert.Contains(t, res.Write[2], "permission denied", "白名单外的目录不能建文件")
	assert.Equal(t, "ok", res.Run[0], "exec 名单里的程序可执行")
	assert.Contains(t, res.Run[1], "permission denied", "名单外的程序不能执行")
	_, err = os.Stat(filepath.Join(rw, "probe"))
	assert.NoError(t, err, "读写目录里的文件确实写到了盘上")
}
