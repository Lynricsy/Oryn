package api_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 改动 orb 内容的接口都取消闲置回收，只读的不取消。用不存在的 orb：登记在判定可用之前，随后都是 404。
func TestOrbWriteRoutesCancelReclaim(t *testing.T) {
	e := newOrbsEnv(t)
	const orb = "orb-missing"
	var got []string
	e.svc.SetReclaimCanceler(func(_ context.Context, id string) { got = append(got, id) })
	base := "/api/v1/orbs/" + orb
	path := map[string]any{"path": "a"}
	for _, c := range []struct {
		method, path string
		body         any
		write        bool
	}{
		{"PUT", "/fs/file?path=a", "x", true},
		{"POST", "/fs/mkdir", path, true},
		{"POST", "/fs/rename", map[string]any{"from": "a", "to": "b"}, true},
		{"POST", "/fs/delete", path, true},
		{"POST", "/git/stage", map[string]any{"paths": []string{"a"}}, true},
		{"POST", "/git/unstage", map[string]any{"paths": []string{"a"}}, true},
		{"POST", "/services/web/restart", nil, true},
		{"GET", "/fs/file?path=a", nil, false},
		{"GET", "/fs/list?path=a", nil, false},
		{"GET", "/git/status", nil, false},
	} {
		got = nil
		assert.Equal(t, 404, e.do(c.method, base+c.path, e.dev, c.body, nil), "%s %s", c.method, c.path)
		if c.write {
			assert.Equal(t, []string{orb}, got, "%s %s", c.method, c.path)
		} else {
			assert.Empty(t, got, "%s %s", c.method, c.path)
		}
	}
}
