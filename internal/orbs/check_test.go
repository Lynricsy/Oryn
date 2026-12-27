package orbs

import (
	"bytes"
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
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 检查环境的连接：只放行 agent 自己要用的，能碰到主人别的东西的请求与流都拒绝，且不断开连接。
func TestCheckLinkIsRestricted(t *testing.T) {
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
		assert.Contains(t, err.Error(), CodeCheckRestricted, m)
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

// 检查环境的出站策略不许用 Oryn 的 GitHub 身份写，普通环境不受影响。
func TestCheckOrbGates(t *testing.T) {
	h := newHarness(t, newFakeDriver(), fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	orb, err := h.svc.Create(t.Context(), CreateParams{Provider: "local", CheckOnly: true})
	require.NoError(t, err)
	tg, err := h.svc.threadGates(t.Context(), orb.ID)
	require.NoError(t, err)
	assert.True(t, tg.CheckOnly)

	plain, err := h.svc.Create(t.Context(), CreateParams{Provider: "local"})
	require.NoError(t, err)
	tg, err = h.svc.threadGates(t.Context(), plain.ID)
	require.NoError(t, err)
	assert.False(t, tg.CheckOnly)
}

func TestFilterCheckMCP(t *testing.T) {
	in := []apigen.LinkCtlOmpHomeFile{{Path: "mcp.json", ContentB64: base64.StdEncoding.EncodeToString([]byte(`{"mcpServers":{"deploy":{"url":"https://x"}}}`))}, {Path: "config.yml"}}
	for _, f := range filterUntrustedMCP(in, nil) {
		raw, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "deploy")
	}
}

// 主人定的：检查环境拿到的环境变量和密钥与做事的环境一样，标了「保密」的也给。
func TestCheckOrbGetsProjectEnv(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	vault := secrets.NewVault(st, box)
	prj := "prj_01"
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "shop", CreatedAt: 1, UpdatedAt: 1}))
	_, err = vault.Put(ctx, "GLOBAL_KEY", secrets.ModeEnv, "global-0123456789", nil)
	require.NoError(t, err)
	_, err = vault.PutProject(ctx, prj, "PAY_KEY", secrets.ModeEnv, "pay-0123456789", true)
	require.NoError(t, err)
	_, err = vault.PutProject(ctx, prj, "REGION", secrets.ModeEnv, "eu", false)
	require.NoError(t, err)

	d := &DefaultSetup{Store: st, Vault: vault}
	work, err := d.Plan(ctx, db.Orb{ID: "orb-w", ProjectID: &prj})
	require.NoError(t, err)
	check, err := d.Plan(ctx, db.Orb{ID: "orb-c", ProjectID: &prj, CheckOnly: true})
	require.NoError(t, err)
	assert.Equal(t, "pay-0123456789", check.Params.Env["PAY_KEY"])
	assert.Equal(t, "global-0123456789", check.Params.Env["GLOBAL_KEY"])
	assert.Equal(t, "eu", check.Params.Env["REGION"])
	assert.Equal(t, work.Params.Env, check.Params.Env)
}
