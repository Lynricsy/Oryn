package orbdrt

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M36 S6：orbd.sock 的 profile.list / profile.use 原样转成 ctl desktop.profile.list / desktop.profile.use，
// 控制面的拒绝码原样回到调用方；profile.use 的转发上限覆盖控制面切换 Profile 加启动浏览器的整段时间。
func TestSockProfileForward(t *testing.T) {
	cp := newFakeCP(t)
	type call struct {
		method string
		params map[string]any
	}
	calls := make(chan call, 8)
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if !strings.HasPrefix(method, "desktop.profile.") {
			return nil, false, nil
		}
		var m map[string]any
		_ = json.Unmarshal(params, &m)
		calls <- call{method, m}
		if method == string(apigen.MethodDesktopProfileList) {
			return apigen.LinkCtlProfileListResult{Profiles: []apigen.LinkCtlProfileListItem{{Name: "work", InUse: true}}}, true, nil
		}
		if m["name"] == "busy" {
			return nil, true, &link.CtlError{Code: "profile_in_use", Message: "the profile is in use by another orb"}
		}
		return apigen.LinkCtlProfileUseResult{
			Profile: &apigen.LinkCtlProfileUseProfile{Name: "work", Mode: apigen.BrowserProfileAccessReadonly},
			Browser: apigen.OrbBrowserStatusRunning,
		}, true, nil
	}
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	sock := orbsock.Path(rt.home)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	waitSock(t, sock)

	raw, err := orbsock.Call(ctx, sock, orbsock.MethodProfileList, apigen.LinkCtlProfileListParams{ThreadID: "T-a"}, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"profiles":[{"name":"work","current":false,"inUse":true}]}`, string(raw))
	c := <-calls
	assert.Equal(t, "desktop.profile.list", c.method)
	assert.Equal(t, map[string]any{"threadId": "T-a"}, c.params)

	ro := true
	raw, err = orbsock.Call(ctx, sock, orbsock.MethodProfileUse, apigen.LinkCtlProfileUseParams{ThreadID: "T-a", Name: "work", Readonly: &ro}, nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{"profile":{"name":"work","mode":"readonly"},"browser":"running"}`, string(raw))
	c = <-calls
	assert.Equal(t, "desktop.profile.use", c.method)
	assert.Equal(t, map[string]any{"threadId": "T-a", "name": "work", "readonly": true}, c.params)

	// name 为空串（none）原样带上
	_, err = orbsock.Call(ctx, sock, orbsock.MethodProfileUse, apigen.LinkCtlProfileUseParams{ThreadID: "T-a", Name: ""}, nil)
	require.NoError(t, err)
	c = <-calls
	assert.Equal(t, map[string]any{"threadId": "T-a", "name": ""}, c.params)

	_, err = orbsock.Call(ctx, sock, orbsock.MethodProfileUse, apigen.LinkCtlProfileUseParams{ThreadID: "T-a", Name: "busy"}, nil)
	var se *orbsock.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, orbsock.CodeProfileInUse, se.Code)
	<-calls

	// 参数解不开：invalid_params，不转发
	_, err = orbsock.Call(ctx, sock, orbsock.MethodProfileUse, map[string]any{"threadId": 1}, nil)
	require.ErrorAs(t, err, &se)
	assert.Equal(t, orbsock.CodeInvalidParams, se.Code)
	select {
	case c := <-calls:
		t.Fatalf("不该转发: %v", c)
	default:
	}
}

// profile.use 的转发上限：控制面切换 Profile 的整体上限（hookTimeout 150s）加 orbd 等浏览器就绪（browserStartWait），
// 不能比这更短；profile.list 用缺省上限。
func TestSockProfileUseTimeout(t *testing.T) {
	use := sockToCtl[orbsock.MethodProfileUse]
	assert.Equal(t, apigen.MethodDesktopProfileUse, use.method)
	assert.Equal(t, profileUseTimeout, use.timeout)
	assert.GreaterOrEqual(t, use.timeout, 150*time.Second+browserStartWait)
	assert.Zero(t, sockToCtl[orbsock.MethodProfileList].timeout)
}
