package desktop

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// callbacks 记录 BindingChanged / ProfileProxyChanged 的调用。
type callbacks struct {
	mu       sync.Mutex
	bindings []string
	profiles []string
}

func (c *callbacks) install(s *Service) {
	s.cfg.BindingChanged = func(_ context.Context, orbID string) {
		c.mu.Lock()
		c.bindings = append(c.bindings, orbID)
		c.mu.Unlock()
	}
	s.cfg.ProfileProxyChanged = func(_ context.Context, profileID string) {
		c.mu.Lock()
		c.profiles = append(c.profiles, profileID)
		c.mu.Unlock()
	}
}

func (c *callbacks) take() (bindings, profiles []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	bindings, profiles = c.bindings, c.profiles
	c.bindings, c.profiles = nil, nil
	return bindings, profiles
}

func (e *env) proxy(name string) string {
	e.t.Helper()
	id := ids.BrowserProxy()
	require.NoError(e.t, e.st.Q.CreateBrowserProxy(e.ctx, db.CreateBrowserProxyParams{ID: id, Name: name, Scheme: "http", Host: "proxy.example", Port: 3128, Now: 1}))
	return id
}

// M36 S5：Profile 绑定出口代理——proxyId 往返（空串解除，不存在 404），视图带 proxyName；绑定的代理变了才通知
// ProfileProxyChanged；SetOrbProfile 写了新绑定、删除 Profile 清掉了 orb 的绑定时通知 BindingChanged。
func TestProfileProxy(t *testing.T) {
	e := newEnv(t)
	var cb callbacks
	cb.install(e.svc)
	home := e.proxy("家里")
	p := e.profile("work")

	v, err := e.svc.Update(e.ctx, p, apigen.BrowserProfilePatch{ProxyID: &home})
	require.NoError(t, err)
	require.NotNil(t, v.ProxyID)
	assert.Equal(t, home, *v.ProxyID)
	require.NotNil(t, v.ProxyName)
	assert.Equal(t, "家里", *v.ProxyName)
	_, profiles := cb.take()
	assert.Equal(t, []string{p}, profiles)

	_, err = e.svc.Update(e.ctx, p, apigen.BrowserProfilePatch{ProxyID: &home, Name: new("work2")})
	require.NoError(t, err)
	_, profiles = cb.take()
	assert.Empty(t, profiles, "代理没变不通知")

	missing := ids.BrowserProxy()
	_, err = e.svc.Update(e.ctx, p, apigen.BrowserProfilePatch{ProxyID: &missing})
	var de *Error
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "proxy_not_found", de.Code)
	assert.Equal(t, http.StatusNotFound, de.Status)
	assert.Equal(t, home, *e.get(p).ProxyID, "失败不改")
	_, err = e.svc.Update(e.ctx, ids.BrowserProfile(), apigen.BrowserProfilePatch{ProxyID: &home})
	require.ErrorAs(t, err, &de)
	assert.Equal(t, "profile_not_found", de.Code)

	list, err := e.svc.List(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "家里", *list[0].ProxyName)

	none := ""
	v, err = e.svc.Update(e.ctx, p, apigen.BrowserProfilePatch{ProxyID: &none})
	require.NoError(t, err)
	assert.Nil(t, v.ProxyID)
	assert.Nil(t, v.ProxyName)
	assert.Nil(t, e.get(p).ProxyID)
	_, profiles = cb.take()
	assert.Equal(t, []string{p}, profiles)

	// SetOrbProfile：写了新绑定才通知。
	a := e.orb("A")
	require.NoError(t, e.svc.SetOrbProfile(e.ctx, a, "", p, ""))
	bindings, _ := cb.take()
	assert.Equal(t, []string{a}, bindings)
	require.NoError(t, e.svc.SetOrbProfile(e.ctx, a, "", p, ""))
	bindings, _ = cb.take()
	assert.Empty(t, bindings, "同一绑定不重写、不通知")
	require.NoError(t, e.svc.SetOrbProfile(e.ctx, a, "", "", ""))
	bindings, _ = cb.take()
	assert.Equal(t, []string{a}, bindings)

	// 删除 Profile：只读使用者与没持有租约的独占绑定都被清掉，逐台通知。
	reader, idle := e.orb("R"), e.orb("I")
	e.bind(reader, p, apigen.BrowserProfileModeReadonly)
	e.bind(idle, p, "")
	require.NoError(t, e.svc.Delete(e.ctx, p))
	bindings, _ = cb.take()
	assert.ElementsMatch(t, []string{reader, idle}, bindings)
}
