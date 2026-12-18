package api_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProviderLoginsRequireOwner(t *testing.T) {
	e := newH2Env(t)
	owner := h2DeviceToken(t, e)
	recovery := h2Cred{cookie: recoverySession(t, e), csrf: true}
	const base = "/api/v1/provider-logins"
	for _, op := range []struct{ method, path string }{
		{"GET", ""}, {"POST", "/refresh"}, {"POST", "/login"}, {"GET", "/login/id"}, {"DELETE", "/login/id"}, {"POST", "/login/id/code"}, {"DELETE", "/anthropic/accounts/1"}, {"POST", "/stencil/key"},
	} {
		r := e.do(op.method, base+op.path, recovery, nil)
		assert.Equal(t, 403, r.status, op.path)
	}
	assert.Equal(t, 401, e.do("GET", base, h2Cred{}, nil).status)
	assert.Equal(t, 501, e.do("GET", base, owner, nil).status)
}
