package api_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/onepassword"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// fakeSigninOp 是只会登录与列出一个登录项的假 op；主密码不是 good-pass 时登录失败并回显收到的凭据。
const fakeSigninOp = `#!/bin/sh
case "$1 $2" in
"--version "*) echo 2.43.0;;
"account add") IFS= read -r pw
  if [ "$pw" != "good-pass" ]; then echo "[ERROR] 2026/12/15 08:00:00 Couldn't sign in ($pw $OP_SECRET_KEY)" >&2; exit 1; fi
  echo 'export OP_SESSION_abc="tok"';;
"item list") echo '[{"id":"i1","title":"GitHub","vault":{"id":"v1"},"urls":[{"href":"github.com"}]}]';;
*) exit 0;;
esac
`

func TestOnePasswordAPI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var assistant *api.Internal
	var dataDir string
	e := newH2EnvWith(t, func(s *api.Server) {
		dataDir = s.Config.DataDir
		box, err := secrets.LoadOrCreate(dataDir)
		require.NoError(t, err)
		svc, err := onepassword.New(onepassword.Config{Store: s.Store, Box: box, DataDir: dataDir, Platform: "plan9/386"})
		require.NoError(t, err)
		s.OnePassword = &api.OnePasswordDeps{Service: svc}
		assistant = api.NewInternal(s)
	})
	const base = "/api/v1/passwords/onepassword"
	input := map[string]string{"address": "my.1password.com", "email": "me@example.com", "secretKey": "A3-KEY-123", "password": "good-pass"}

	// 写操作只接受主人的客户端
	for _, op := range []struct{ method, path string }{{"PUT", base}, {"DELETE", base}, {"POST", base + "/install"}} {
		status, _, body, _ := assistant.Do(t.Context(), "thread", op.method, op.path, "application/json", nil, 4096)
		assert.Equal(t, 403, status, "%s %s: %s", op.method, op.path, body)
	}
	status, _, body, _ := assistant.Do(t.Context(), "thread", "GET", base, "", nil, 4096)
	require.Equal(t, 200, status, string(body))
	assert.JSONEq(t, `{"cli":{"installable":false,"managed":false}}`, string(body))

	c := h2DeviceToken(t, e)
	r := e.do("PUT", base, c, input)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "op_not_installed", r.code(t))
	r = e.do("POST", base+"/install", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "unsupported_platform", r.code(t))

	bin := filepath.Join(dataDir, "onepassword", "bin", "op")
	require.NoError(t, os.MkdirAll(filepath.Dir(bin), 0o700))
	require.NoError(t, os.WriteFile(bin, []byte(fakeSigninOp), 0o755))

	bad := map[string]string{"address": "my.1password.com", "email": "me@example.com", "secretKey": "A3-KEY-123", "password": "wrong-pass"}
	r = e.do("PUT", base, c, bad)
	assert.Equal(t, 422, r.status)
	assert.Equal(t, "signin_failed", r.code(t))
	assert.NotContains(t, string(r.body), "wrong-pass")
	assert.NotContains(t, string(r.body), "A3-KEY-123")

	r = e.do("PUT", base, c, input)
	require.Equal(t, 200, r.status, string(r.body))
	assert.Contains(t, string(r.body), `"signedIn":true`)
	assert.Contains(t, string(r.body), `"loginCount":1`)
	assert.NotContains(t, string(r.body), "good-pass")
	assert.NotContains(t, string(r.body), "A3-KEY-123")

	r = e.do("DELETE", base, c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.NotContains(t, string(r.body), `"account"`)
}

func TestOnePasswordUnavailable(t *testing.T) {
	e := newH2Env(t)
	assert.Equal(t, 501, e.do("GET", "/api/v1/passwords/onepassword", h2DeviceToken(t, e), nil).status)
}
