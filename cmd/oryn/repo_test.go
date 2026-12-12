package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// runRepo 执行 `oryn repo …` 并复位各子命令的 flag。
func runRepo(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"repo"}, args...))
	t.Cleanup(func() { root.SetOut(nil); root.SetErr(nil); root.SetArgs(nil) })
	_ = repoLsCmd.Flags().Set("json", "false")
	_ = repoAddCmd.Flags().Set("json", "false")
	err := root.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

func TestRepoLs(t *testing.T) {
	res := apigen.LinkCtlRepoListResult{
		Mounted: []apigen.LinkCtlRepoMounted{
			{Name: "core", Path: "~/workspace/linked/core", Project: "Core", Repo: new("acme/core"), State: apigen.LinkCtlRepoMountedStateReady},
			{Name: "web", Path: "~/workspace/linked/web", Project: "Web", State: apigen.LinkCtlRepoMountedStateFailed, Error: new("git clone: 404")},
		},
		Available: []apigen.LinkCtlRepoAvailable{{Name: "docs", Project: "Docs", Note: "用户文档"}},
	}
	f := startFakeOrbd(t, func(_ context.Context, method string, _ json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodRepoList, method)
		return res, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, _, err := runRepo(t, "ls")
	require.NoError(t, err)
	assert.Contains(t, out, "core  ready")
	assert.Contains(t, out, "failed (git clone: 404)")
	assert.Contains(t, out, "~/workspace/linked/web")
	assert.Contains(t, out, "docs  Docs     -     用户文档")
	assert.JSONEq(t, `{"threadId":"T-caller"}`, string(f.reqs[0].Params))

	out, _, err = runRepo(t, "ls", "--json")
	require.NoError(t, err)
	var got apigen.LinkCtlRepoListResult
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, res, got)
}

// repo add：打印路径与状态；failed 退出码 1 并打印原因；pending 提示稍后查看；控制面拒绝是调用错误（退出码 2）。
func TestRepoAdd(t *testing.T) {
	f := startFakeOrbd(t, func(_ context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		require.Equal(t, orbsock.MethodRepoAdd, method)
		var p apigen.LinkCtlRepoAddParams
		require.NoError(t, json.Unmarshal(params, &p))
		r := apigen.LinkCtlRepoAddResult{Name: p.Name, Path: "~/workspace/linked/" + p.Name, State: apigen.LinkCtlRepoAddResultStateReady}
		switch p.Name {
		case "broken":
			r.State, r.Error = apigen.LinkCtlRepoAddResultStateFailed, new("git clone: repository not found")
		case "slow":
			r.State = apigen.LinkCtlRepoAddResultStatePending
		case "nope":
			return nil, orbsock.Errorf("invalid_params", "project has no linked repository nope")
		}
		return r, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, _, err := runRepo(t, "add", "core")
	require.NoError(t, err)
	assert.Equal(t, "~/workspace/linked/core\tready\n", out)
	assert.JSONEq(t, `{"threadId":"T-caller","name":"core"}`, string(f.reqs[0].Params))

	_, _, err = runRepo(t, "add", "broken")
	var ec *exitCodeError
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 1, ec.code)
	assert.ErrorContains(t, err, "repository not found")

	_, errOut, err := runRepo(t, "add", "slow")
	require.NoError(t, err)
	assert.Contains(t, errOut, "oryn repo ls")

	_, _, err = runRepo(t, "add", "nope")
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.ErrorContains(t, err, "nope")
}

// orb 内 `thread new`：--no-link 发 `linked: []`，--link 可重复，都不给时不带 linked；两者同时给是调用错误。
func TestOrbThreadNewLink(t *testing.T) {
	f := startFakeOrbd(t, func(context.Context, string, json.RawMessage, *orbsock.Responder) (any, error) {
		return apigen.LinkCtlThreadInfo{ID: "T-child"}, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")
	run := func(args ...string) error {
		threadNewOpts = threadNewOptions{}
		threadNewCmd.Flags().VisitAll(func(f *pflag.Flag) { f.Changed = false })
		root.SetArgs(append([]string{"thread", "new", "做"}, args...))
		t.Cleanup(func() {
			root.SetArgs(nil)
			threadNewOpts = threadNewOptions{}
			threadNewCmd.Flags().VisitAll(func(f *pflag.Flag) { f.Changed = false })
		})
		return root.ExecuteContext(context.Background())
	}
	stdout := os.Stdout
	devnull, err := os.Open(os.DevNull)
	require.NoError(t, err)
	os.Stdout = devnull
	t.Cleanup(func() { os.Stdout = stdout; _ = devnull.Close() })

	require.NoError(t, run())
	require.NoError(t, run("--no-link"))
	require.NoError(t, run("--link", "core", "--link", "docs"))
	require.Len(t, f.reqs, 3)
	assert.JSONEq(t, `{"threadId":"T-caller","prompt":"做"}`, string(f.reqs[0].Params))
	assert.JSONEq(t, `{"threadId":"T-caller","prompt":"做","linked":[]}`, string(f.reqs[1].Params))
	assert.JSONEq(t, `{"threadId":"T-caller","prompt":"做","linked":["core","docs"]}`, string(f.reqs[2].Params))

	err = run("--link", "core", "--no-link")
	var ec *exitCodeError
	require.ErrorAs(t, err, &ec)
	assert.Equal(t, 2, ec.code)
	assert.Len(t, f.reqs, 3, "调用错误不发请求")
}

// linkedMount：仓库顶层是 ~/workspace/linked/<名> 时取挂载名（家目录经符号链接也认），主仓库与更深的目录不算。
func TestLinkedMount(t *testing.T) {
	real := t.TempDir()
	home := filepath.Join(t.TempDir(), "home")
	require.NoError(t, os.Symlink(real, home))
	require.NoError(t, os.MkdirAll(filepath.Join(real, "workspace", "linked", "core"), 0o755))
	t.Setenv("HOME", home)

	assert.Equal(t, "core", linkedMount(filepath.Join(home, "workspace", "linked", "core")))
	assert.Equal(t, "core", linkedMount(filepath.Join(real, "workspace", "linked", "core")))
	assert.Empty(t, linkedMount(filepath.Join(home, "workspace", "repo")))
	assert.Empty(t, linkedMount(filepath.Join(home, "workspace", "linked", "core", "sub")))
	assert.Empty(t, linkedMount(filepath.Join(home, "workspace", "linked")))
}
