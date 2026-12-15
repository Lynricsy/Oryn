package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunArgs(t *testing.T) {
	var out, errb bytes.Buffer
	assert.Equal(t, 0, run([]string{"--version"}, nil, &out, &errb))
	assert.Contains(t, out.String(), "orbd ")

	assert.Equal(t, 2, run(nil, nil, &out, &errb))
	assert.Equal(t, 2, run([]string{"bogus"}, nil, &out, &errb))

	t.Setenv("ORYN_URL", "")
	t.Setenv("ORYN_ORB_ID", "")
	t.Setenv("ORYN_ORB_TOKEN", "")
	errb.Reset()
	assert.Equal(t, 2, run([]string{"run"}, nil, &out, &errb))
	assert.Contains(t, errb.String(), "ORYN_ORB_TOKEN")
}

// TestRunInvalidOrbCA：ORYN_ORB_CA_PEM 解析失败时 orbd 启动失败（不退回系统根）。
func TestRunInvalidOrbCA(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ORYN_URL", "https://cp.invalid")
	t.Setenv("ORYN_ORB_ID", "orb-x")
	t.Setenv("ORYN_ORB_TOKEN", "oot_x")
	t.Setenv("ORYN_ORB_CA_PEM", "not a pem")
	var out, errb bytes.Buffer
	assert.Equal(t, 1, run([]string{"run"}, nil, &out, &errb))
	assert.Contains(t, errb.String(), "ORYN_ORB_CA_PEM")
}

// 不带 --runner 时 `orbd run` 不接受任何参数；runner 的参数与启动前置检查。
func TestRunRunnerFlags(t *testing.T) {
	geteuid = func() int { return 1000 } // 测试可能以 root 运行
	t.Cleanup(func() { geteuid = os.Geteuid })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ORYN_URL", "http://127.0.0.1:1")
	t.Setenv("ORYN_RUNNER_TOKEN", "")
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"run", "--dir", home}, "--dir requires --runner"},
		{[]string{"run", "--terminal", "--allow-root"}, "--allow-root, --terminal requires --runner"},
		{[]string{"run", "extra"}, `unexpected argument "extra"`},
		{[]string{"run", "--runner"}, "at least one --dir (or --any-dir)"},
		{[]string{"run", "--managed"}, "--managed requires --runner"},
		{[]string{"run", "--any-dir"}, "--any-dir requires --runner"},
		{[]string{"run", "--runner", "--any-dir", "--managed"}, "ORYN_RUNNER_TOKEN"},
		{[]string{"run", "--runner", "--dir", home}, "ORYN_RUNNER_TOKEN"},
		{[]string{"run", "--bogus"}, "flag provided but not defined"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		assert.Equal(t, 2, run(c.args, nil, &out, &errb), "%v", c.args)
		assert.Contains(t, errb.String(), c.want, "%v", c.args)
	}

	tok := filepath.Join(home, "tok")
	require.NoError(t, os.WriteFile(tok, []byte("oot_notarunner\n"), 0o600))
	var out, errb bytes.Buffer
	assert.Equal(t, 2, run([]string{"run", "--runner", "--dir", home, "--token-file", tok}, nil, &out, &errb))
	assert.Contains(t, errb.String(), `must start with "ort_"`)

	// root：没有 --allow-root 直接拒绝（在读令牌之前）。
	geteuid = func() int { return 0 }
	errb.Reset()
	assert.Equal(t, 2, run([]string{"run", "--runner", "--dir", home}, nil, &out, &errb))
	assert.Contains(t, errb.String(), "--allow-root")
	errb.Reset()
	assert.Equal(t, 2, run([]string{"run", "--runner", "--allow-root", "--dir", home, "--token-file", tok}, nil, &out, &errb))
	assert.Contains(t, errb.String(), "ort_", "with --allow-root startup proceeds to the token check")

	// 令牌正确但目录不存在：New 失败（退出码 1）。
	t.Setenv("ORYN_RUNNER_TOKEN", "ort_x")
	errb.Reset()
	assert.Equal(t, 1, run([]string{"run", "--runner", "--allow-root", "--dir", filepath.Join(home, "missing")}, nil, &out, &errb))
	assert.Contains(t, errb.String(), "--dir")
}

// --any-dir 可以代替 --dir；--managed 与 --any-dir 都落到 RunnerOptions。
func TestParseRunAnyDirManaged(t *testing.T) {
	var errb bytes.Buffer
	o, err := parseRun([]string{"--runner", "--any-dir", "--managed", "--terminal"}, &errb)
	require.NoError(t, err)
	assert.True(t, o.runner)
	assert.True(t, o.opts.AnyDir)
	assert.True(t, o.opts.Managed)
	assert.Empty(t, o.opts.Dirs)

	o, err = parseRun([]string{"--runner", "--dir", "/srv/a"}, &errb)
	require.NoError(t, err)
	assert.False(t, o.opts.AnyDir)
	assert.False(t, o.opts.Managed)
}

// 令牌在启动时（whoami）就被拒：--managed 退出码 3，手动运行的 runner 仍是 1。
func TestRunManagedUnauthorized(t *testing.T) {
	geteuid = func() int { return 1000 }
	t.Cleanup(func() { geteuid = os.Geteuid })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("ORYN_URL", srv.URL)
	t.Setenv("ORYN_RUNNER_TOKEN", "ort_revoked")
	t.Setenv("ORYN_EGRESS_ADDR", "127.0.0.1:0")
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"run", "--runner", "--any-dir", "--managed"}, 3},
		{[]string{"run", "--runner", "--any-dir"}, 1},
	} {
		t.Setenv("HOME", t.TempDir())
		var out, errb bytes.Buffer
		assert.Equal(t, c.want, run(c.args, nil, &out, &errb), "%v", c.args)
		assert.Contains(t, errb.String(), "rejected", "%v", c.args)
	}
}
