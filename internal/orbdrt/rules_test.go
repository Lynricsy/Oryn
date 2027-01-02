package orbdrt

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// 取规矩不耽误发消息：控制面不回时两秒就用上次那份，从没取到过才报错；控制面没有这个功能时不能一直照着旧的那份做。
func TestRulesGetFallsBackToLast(t *testing.T) {
	const other = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ac"
	cp := newFakeCP(t)
	var mode atomic.Value
	mode.Store("first")
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if method != string(apigen.MethodRulesGet) {
			return nil, false, nil
		}
		rule := apigen.LinkCtlRule{ID: "prl_a", Rev: 1, Text: "一"}
		switch mode.Load() {
		case "second":
			rule.Rev, rule.Text = 2, "二"
		case "none":
			return apigen.LinkCtlRulesGetResult{Rules: []apigen.LinkCtlRule{}}, true, nil
		case "hang":
			<-block
		case "broken":
			return nil, true, &link.CtlError{Code: "failed", Message: "database is locked"}
		case "gone":
			return nil, true, &link.CtlError{Code: link.CodeMethodNotFound, Message: "method not found"}
		}
		return apigen.LinkCtlRulesGetResult{Rules: []apigen.LinkCtlRule{rule}}, true, nil
	}
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	sock := orbsock.Path(rt.home)
	waitSock(t, sock)
	get := func(thread string) (string, error) {
		t.Helper()
		raw, err := orbsock.Call(t.Context(), sock, orbsock.MethodRulesGet, apigen.LinkCtlRulesGetParams{ThreadID: thread}, nil)
		return string(raw), err
	}
	const one, two = `{"rules":[{"id":"prl_a","rev":1,"text":"一","topic":""}]}`, `{"rules":[{"id":"prl_a","rev":2,"text":"二","topic":""}]}`

	got, err := get(thread1)
	require.NoError(t, err)
	assert.JSONEq(t, one, got)
	mode.Store("second")
	got, err = get(thread1)
	require.NoError(t, err)
	assert.JSONEq(t, two, got)

	mode.Store("broken")
	got, err = get(thread1)
	require.NoError(t, err)
	assert.JSONEq(t, two, got, "出错时用最近一次取到的")
	_, err = get(other)
	require.Error(t, err, "这条线程从没取到过，不能拿别的线程的")

	mode.Store("hang")
	start := time.Now()
	got, err = get(thread1)
	require.NoError(t, err)
	assert.JSONEq(t, two, got)
	assert.Less(t, time.Since(start), rulesTimeout+2*time.Second)

	mode.Store("gone")
	_, err = get(thread1)
	require.Error(t, err)

	// 取到「一条也没有」也要记住：之后断了线，不能又拿出更早的那份
	mode.Store("none")
	_, err = get(thread1)
	require.NoError(t, err)
	mode.Store("broken")
	got, err = get(thread1)
	require.NoError(t, err)
	assert.JSONEq(t, `{"rules":[]}`, got)

	_, err = get("../../etc/passwd")
	require.Error(t, err)
}

// 各种起跑方式下规矩都带到、不重复（testdata/rules_ext.ts）：崩溃后自动续跑、到点自己接着做、重试、受理前被拒。
func TestRulesInEveryStart(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跑不了扩展")
	}
	ext, err := filepath.Abs("assets/oryn-orb.ts")
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), bun, "testdata/rules_ext.ts", ext)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "ORYN_RUNNER=0", "ORYN_BARE=0")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.True(t, strings.HasSuffix(strings.TrimSpace(string(out)), "OK"), "%s", out)
}
