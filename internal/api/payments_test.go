package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/payments"
)

func TestPaymentsAPI(t *testing.T) {
	var assistant *api.Internal
	e := newH2EnvWith(t, func(s *api.Server) {
		path := filepath.Join(t.TempDir(), "alipay-bot")
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\ncase $1 in --version) echo 1.0;; check-wallet) echo available;; *) exit 1;; esac\n"), 0o755))
		svc, err := payments.New(payments.Config{
			Store: s.Store, Home: s.Auth.Home, Alipay: config.Alipay{BotPath: path}, AlipayHome: s.Config.AlipayHome(),
			LinkDir: s.Config.LinkDir(), LinkPort: s.Config.LinkPort(),
		})
		require.NoError(t, err)
		t.Cleanup(svc.Close)
		s.Payments = &api.PaymentsDeps{Service: svc}
		assistant = api.NewInternal(s)
	})
	const base = "/api/v1/payments"
	for _, op := range []struct{ method, path string }{
		{"PUT", "/settings"}, {"POST", "/alipay/wallet"}, {"POST", "/link/login"},
		{"DELETE", "/link/login"}, {"DELETE", "/link/account"},
	} {
		status, _, body, _ := assistant.Do(t.Context(), "thread", op.method, base+op.path, "application/json", nil, 4096)
		assert.Equal(t, 403, status, "%s %s: %s", op.method, op.path, body)
	}
	c := h2DeviceToken(t, e)
	for _, body := range []map[string]string{
		{"action": "bind"}, {"action": "bind", "code": "a\u3000b"},
		{"action": "bind", "code": strings.Repeat("1", 129)}, {"action": "pay"},
	} {
		r := e.do("POST", base+"/alipay/wallet", c, body)
		assert.Equal(t, 400, r.status)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	r := e.do("POST", base+"/alipay/wallet", c, map[string]string{"action": "status"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"failed":false,"text":"available","images":[]}`, string(r.body))
	r = e.do("PUT", base+"/settings", c, map[string]bool{"linkEnabled": true})
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "not_installed", r.code(t))
	r = e.do("POST", base+"/link/login", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "not_installed", r.code(t))
	r = e.do("POST", base+"/alipay/install", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "path_configured", r.code(t))
}

func TestPaymentsUnavailable(t *testing.T) {
	e := newH2Env(t)
	assert.Equal(t, 501, e.do("GET", "/api/v1/payments", h2DeviceToken(t, e), nil).status)
}

func TestPaymentsLoginVisibleOnlyToOwner(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	link := filepath.Join(bin, "link-cli")
	require.NoError(t, os.WriteFile(link, []byte(`#!/bin/sh
case "$*" in
  --version) echo 1.7.1;;
  'auth login '*) echo '[{"verification_url":"https://app.link.com/device/setup?code=abc","phrase":"private-word"}]';;
  'auth status '*) echo '[{"authenticated":false,"pending":true}]';;
esac
`), 0o755))
	var assistant *api.Internal
	e := newH2EnvWith(t, func(s *api.Server) {
		svc, err := payments.New(payments.Config{
			Store: s.Store, Home: s.Auth.Home, AlipayHome: s.Config.AlipayHome(),
			Link: config.Link{CLIPath: link}, LinkDir: s.Config.LinkDir(), LinkPort: s.Config.LinkPort(),
		})
		require.NoError(t, err)
		t.Cleanup(svc.Close)
		s.Payments = &api.PaymentsDeps{Service: svc}
		assistant = api.NewInternal(s)
	})
	const base = "/api/v1/payments"
	c := h2DeviceToken(t, e)
	r := e.do("POST", base+"/link/login", c, nil)
	require.Equal(t, 200, r.status)
	assert.Contains(t, string(r.body), "private-word")
	for _, op := range []struct {
		method, path string
		status       int
	}{{"GET", base, 200}, {"POST", base + "/alipay/install", 202}} {
		status, _, body, _ := assistant.Do(t.Context(), "thread", op.method, op.path, "", nil, 4096)
		require.Equal(t, op.status, status, string(body))
		assert.NotContains(t, string(body), `"login"`)
		assert.Contains(t, string(body), `"signed_out"`)
	}
	assert.Contains(t, string(e.do("GET", base, c, nil).body), "private-word")
}
