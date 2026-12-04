package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// runProfile 执行 `oryn profile …` 并复位各子命令的 flag。
func runProfile(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"profile"}, args...))
	t.Cleanup(func() { root.SetOut(nil); root.SetArgs(nil) })
	_ = profileLsCmd.Flags().Set("json", "false")
	_ = profileUseCmd.Flags().Set("readonly", "false")
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func TestProfileCmdOutsideOrb(t *testing.T) {
	t.Setenv("ORYN_ORB", "")
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	for _, args := range [][]string{{"ls"}, {"use", "work"}, {"none"}} {
		_, err := runProfile(t, args...)
		assert.Equal(t, 2, exitCode(err), args)
		assert.ErrorContains(t, err, "只能在 orb 内使用", args)
	}
	// 有显式 API 凭据时同样按 orb 外处理
	t.Setenv("ORYN_ORB", "1")
	t.Setenv("ORYN_API_TOKEN", "odt_x")
	_, err := runProfile(t, "ls")
	assert.Equal(t, 2, exitCode(err))
}

func TestProfileCmdUse(t *testing.T) {
	var mu sync.Mutex
	reply := apigen.LinkCtlProfileUseResult{
		Profile: &apigen.LinkCtlProfileUseProfile{Name: "工作账号", Mode: apigen.BrowserProfileAccessExclusive},
		Browser: apigen.OrbBrowserStatusRunning,
	}
	var rejectWith *orbsock.Error
	f := startFakeOrbd(t, func(_ context.Context, method string, _ json.RawMessage, _ *orbsock.Responder) (any, error) {
		assert.Equal(t, orbsock.MethodProfileUse, method)
		mu.Lock()
		defer mu.Unlock()
		if rejectWith != nil {
			return nil, rejectWith
		}
		return reply, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")
	set := func(r apigen.LinkCtlProfileUseResult, e *orbsock.Error) {
		mu.Lock()
		reply, rejectWith = r, e
		mu.Unlock()
	}
	params := func() string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return string(f.reqs[len(f.reqs)-1].Params)
	}

	out, err := runProfile(t, "use", "工作账号")
	require.NoError(t, err)
	assert.Equal(t, "profile 工作账号 exclusive\nbrowser running\n", out, "结果没有 proxy 时不打印 proxy 行")
	assert.JSONEq(t, `{"threadId":"T-caller","name":"工作账号"}`, params())

	set(apigen.LinkCtlProfileUseResult{
		Profile: &apigen.LinkCtlProfileUseProfile{Name: "工作账号", Mode: apigen.BrowserProfileAccessReadonly},
		Browser: apigen.OrbBrowserStatusRunning, Proxy: new("家里 (via profile)"),
	}, nil)
	out, err = runProfile(t, "use", "工作账号", "--readonly")
	require.NoError(t, err)
	assert.Equal(t, "profile 工作账号 readonly\nbrowser running\nproxy 家里 (via profile)\n", out)
	assert.JSONEq(t, `{"threadId":"T-caller","name":"工作账号","readonly":true}`, params())

	set(apigen.LinkCtlProfileUseResult{Browser: apigen.OrbBrowserStatusRunning}, nil)
	out, err = runProfile(t, "none")
	require.NoError(t, err)
	assert.Equal(t, "profile none\nbrowser running\n", out)
	assert.JSONEq(t, `{"threadId":"T-caller","name":""}`, params())

	// 控制面的拒绝与启动失败：退出码 1
	for _, code := range []string{orbsock.CodeProfileNotAllowed, orbsock.CodeControlUser, orbsock.CodeAutomationOrb, orbsock.CodeBrowserFailed} {
		set(reply, orbsock.Errorf(code, "rejected: %s", code))
		_, err = runProfile(t, "use", "工作账号")
		assert.Equal(t, 1, exitCode(err), code)
		assert.ErrorContains(t, err, code)
	}
	set(reply, orbsock.Errorf(orbsock.CodeProfileInUse, "the profile is in use by another orb"))
	_, err = runProfile(t, "use", "工作账号")
	assert.Equal(t, 1, exitCode(err))
	assert.EqualError(t, err, `profile "工作账号" is in use by another orb; run "oryn profile use 工作账号 --readonly" for a read-only copy (changes are not saved), or ask the owner to take it over in Oryn`)
	_, err = runProfile(t, "use", "my work")
	assert.ErrorContains(t, err, `run "oryn profile use 'my work' --readonly"`, "名字带空格时提示里的命令加引号")

	// 调用错误：退出码 2
	for _, code := range []string{orbsock.CodeForbidden, orbsock.CodeInvalidParams} {
		set(reply, orbsock.Errorf(code, "bad"))
		_, err = runProfile(t, "use", "工作账号")
		assert.Equal(t, 2, exitCode(err), code)
	}
	n := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.reqs) }
	before := n()
	_, err = runProfile(t, "use", "  ")
	assert.Equal(t, 2, exitCode(err), "空名字")
	assert.Equal(t, before, n(), "不发请求")
}

func TestProfileCmdLs(t *testing.T) {
	sites := int64(12)
	result := apigen.LinkCtlProfileListResult{Profiles: []apigen.LinkCtlProfileListItem{
		{Name: "home"},
		{Name: "个人", Current: true, Mode: new(apigen.BrowserProfileAccessReadonly), InUse: true, SiteCount: &sites},
		{Name: "work", InUse: true, ProxyName: new("家里")},
	}}
	var mu sync.Mutex
	f := startFakeOrbd(t, func(_ context.Context, method string, _ json.RawMessage, _ *orbsock.Responder) (any, error) {
		assert.Equal(t, orbsock.MethodProfileList, method)
		mu.Lock()
		defer mu.Unlock()
		return result, nil
	})
	t.Setenv("ORYN_THREAD_ID", "T-caller")
	t.Setenv("ORYN_API_TOKEN", "")

	out, err := runProfile(t, "ls")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 4, out)
	assert.Equal(t, []string{"NAME", "CURRENT", "IN", "USE", "SITES", "PROXY"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"home", "-", "no", "-", "-"}, strings.Fields(lines[1]))
	assert.Equal(t, []string{"个人", "readonly", "yes", "(readonly", "only)", "~12", "-"}, strings.Fields(lines[2]))
	assert.Equal(t, []string{"work", "-", "yes", "(readonly", "only)", "-", "家里"}, strings.Fields(lines[3]))
	f.mu.Lock()
	assert.JSONEq(t, `{"threadId":"T-caller"}`, string(f.reqs[0].Params))
	f.mu.Unlock()

	out, err = runProfile(t, "ls", "--json")
	require.NoError(t, err)
	want, err := json.Marshal(result)
	require.NoError(t, err)
	assert.JSONEq(t, string(want), out)

	mu.Lock()
	result = apigen.LinkCtlProfileListResult{Profiles: []apigen.LinkCtlProfileListItem{}}
	mu.Unlock()
	out, err = runProfile(t, "ls")
	require.NoError(t, err)
	assert.Contains(t, out, "没有可以选用的 Profile")
}
