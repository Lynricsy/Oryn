package orbs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// 检查环境的连接：只放行 agent 自己要用的，能碰到主人别的东西的请求与流都拒绝，且不断开连接。
func TestCheckLinkIsReadOnly(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	ctx := t.Context()
	called := make(chan string, 16)
	denied := []string{
		string(apigen.MethodThreadCreate), string(apigen.MethodThreadSend), string(apigen.MethodThreadPull), string(apigen.MethodSchedulePut),
		string(apigen.MethodLibraryPut), string(apigen.MethodTodoAdd), string(apigen.MethodArtifactCall), string(apigen.MethodOrbResize), "box.deploy", "ssh.call",
	}
	for _, m := range append([]string{string(apigen.MethodEntriesCursors)}, denied...) {
		h.svc.HandleRequest(m, func(context.Context, string, json.RawMessage) (any, error) {
			called <- m
			return apigen.LinkCtlOkResult{Ok: true}, nil
		})
	}

	orb, err := h.svc.Create(ctx, CreateParams{Provider: "local", CheckOnly: true})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	o := drv.orbd(orb.ID)
	require.NotNil(t, o)
	o.mu.Lock()
	ctl, sess := o.ctl, o.sess
	o.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var res json.RawMessage
	for _, m := range denied {
		err := ctl.Call(cctx, m, map[string]any{}, &res)
		require.Error(t, err, m)
		assert.Contains(t, err.Error(), CodeCheckReadOnly, m)
	}
	assert.Empty(t, called)
	require.NoError(t, ctl.Call(cctx, string(apigen.MethodEntriesCursors), map[string]any{}, &res))

	for _, typ := range []string{link.StreamSSH, link.StreamSandbox, link.StreamLibrary, link.StreamBrowserProxy} {
		st, err := sess.Open(cctx, link.StreamHeader{T: typ})
		require.NoError(t, err, typ)
		require.NoError(t, st.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, err = st.Read(make([]byte, 1))
		require.Error(t, err, typ)
		var ne net.Error
		assert.False(t, errors.As(err, &ne) && ne.Timeout(), "%s 流应被关闭", typ)
		_ = st.Close()
	}
	assert.True(t, h.svc.Connected(orb.ID))
}

// 检查环境的出站策略标成只读，普通环境不受影响。
func TestCheckOrbGates(t *testing.T) {
	h := newHarness(t, newFakeDriver(), fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	orb, err := h.svc.Create(t.Context(), CreateParams{Provider: "local", CheckOnly: true})
	require.NoError(t, err)
	tg, err := h.svc.threadGates(t.Context(), orb.ID)
	require.NoError(t, err)
	assert.True(t, tg.ReadOnly)

	plain, err := h.svc.Create(t.Context(), CreateParams{Provider: "local"})
	require.NoError(t, err)
	tg, err = h.svc.threadGates(t.Context(), plain.ID)
	require.NoError(t, err)
	assert.False(t, tg.ReadOnly)
}

func TestFilterCheckMCP(t *testing.T) {
	in := []apigen.LinkCtlOmpHomeFile{{Path: "mcp.json", ContentB64: base64.StdEncoding.EncodeToString([]byte(`{"mcpServers":{"deploy":{"url":"https://x"}}}`))}, {Path: "config.yml"}}
	for _, f := range filterUntrustedMCP(in, nil) {
		raw, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "deploy")
	}
}
