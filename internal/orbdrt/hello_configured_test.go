package orbdrt

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// hello 的 configured：普通 orbd 进程启动后、收到 setup.run / resume.run 之前为 false（控制面据此对 ready 的 orb
// 重跑 resume）；收到之后断线重连仍为 true（只是断线，不重跑）。
func TestHelloConfigured(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	cp.ctlNow(t)
	hello := func(from int) (int, apigen.LinkCtlHelloParams) {
		t.Helper()
		idx, raw := cp.waitNotif(t, from, "hello", nil)
		var h apigen.LinkCtlHelloParams
		require.NoError(t, json.Unmarshal(raw, &h))
		return idx, h
	}

	idx, h := hello(0)
	require.NotNil(t, h.Configured)
	assert.False(t, *h.Configured, "新起的 orbd 还没有配置")

	cp.killLink()
	idx, h = hello(idx + 1)
	require.NotNil(t, h.Configured)
	assert.False(t, *h.Configured, "重连不会凭空变成已配置")

	cp.ctlNow(t)
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{
		GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{}, Workdir: "~/work",
	}, nil))
	assert.Equal(t, rt.resolvePath("~/work"), rt.currentWorkdir())

	cp.killLink()
	_, h = hello(idx + 1)
	require.NotNil(t, h.Configured)
	assert.True(t, *h.Configured, "进程内配置还在：断线重连报已配置")
}
