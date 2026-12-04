package orbdrt

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// M36 S2：Profile 的「已登录 N 个站点」。

func TestSiteCount(t *testing.T) {
	cookie := func(domain string, extra map[string]any) map[string]any {
		c := map[string]any{"name": "n", "value": "v", "domain": domain, "path": "/", "session": false}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	cases := []struct {
		name    string
		cookies []map[string]any
		want    int
	}{
		{"同一可注册域的子域与带点域名合并", []map[string]any{cookie("a.example.co.uk", nil), cookie(".b.example.co.uk", nil)}, 1},
		{"私有公共后缀下的不同站点分开算", []map[string]any{cookie("x.github.io", nil), cookie("y.github.io", nil)}, 2},
		{"分区 Cookie 不计（partitionKey 的对象与字符串两种形态、只有 partitionKeyOpaque 的真与假）", []map[string]any{
			cookie("a.test", map[string]any{"partitionKey": map[string]any{"topLevelSite": "https://top.test", "hasCrossSiteAncestor": false}}),
			cookie("b.test", map[string]any{"partitionKey": "https://top.test"}),
			cookie("c.test", map[string]any{"partitionKey": nil}),
			cookie("d.test", map[string]any{"partitionKeyOpaque": true}),
			cookie("e.test", map[string]any{"partitionKeyOpaque": false}),
		}, 1},
		{"会话 Cookie 不计", []map[string]any{cookie("a.test", map[string]any{"session": true})}, 0},
		{"IP 字面量与单标签主机名按原样算", []map[string]any{cookie("192.168.1.10", nil), cookie("192.168.1.11", nil), cookie("localhost", nil)}, 3},
		{"大小写不同算同一个", []map[string]any{cookie("WWW.Example.com", nil), cookie(".example.COM", nil)}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := json.Marshal(tc.cookies)
			require.NoError(t, err)
			n, err := siteCount(b)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n)
		})
	}
	_, err := siteCount([]byte("not json"))
	assert.Error(t, err)
}

// 导出头 X-Oryn-Profile-Sites：关闭式导出在浏览器运行时先刷新计数；浏览器没运行时用标记里的值；
// 标记里没有值（新装载的 Profile）时不写这个头；活体导出用这次取到的 Cookie 重算。
func TestProfileExportSites(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	at := func(name, domain string, extra map[string]any) map[string]any {
		c := map[string]any{"name": name, "value": "v", "domain": domain, "path": "/", "expires": float64(time.Now().Add(24 * time.Hour).Unix())}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	export := func(mode string) http.Header {
		t.Helper()
		resp, b := o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {mode}}, nil, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
		return resp.Header
	}

	resp, b := putProfile(o, testProfileA, "Work", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	e.startBrowserHTTP(o)
	e.browserCDP("Storage.setCookies", map[string]any{"cookies": []any{
		at("a", "a.example.co.uk", nil),
		at("b", ".b.example.co.uk", nil),
		at("x", "x.github.io", nil),
		at("y", "y.github.io", nil),
		at("p", "partitioned.test", map[string]any{"partitionKey": map[string]any{"topLevelSite": "https://top.test", "hasCrossSiteAncestor": false}}),
		map[string]any{"name": "s", "value": "v", "domain": "session.test", "path": "/"},
	}}, nil)

	assert.Equal(t, "3", export("closed").Get("X-Oryn-Profile-Sites"), "关闭式导出前浏览器还在运行：先刷新计数")
	assert.Zero(t, e.rt.desk.browserPid(), "关闭式导出停掉了浏览器")
	raw, err := os.ReadFile(e.rt.desk.markerPath())
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"sites":3`, "计数记进标记，orbd 重启后仍在")
	assert.Equal(t, "3", export("live").Get("X-Oryn-Profile-Sites"), "浏览器没运行：用标记里的值")

	e.startBrowserHTTP(o)
	e.browserCDP("Storage.setCookies", map[string]any{"cookies": []any{at("z", "new.example.org", nil)}}, nil)
	assert.Equal(t, "4", export("live").Get("X-Oryn-Profile-Sites"), "活体导出用这次取到的 Cookie 重算")

	resp, b = putProfile(o, testProfileB, "Fresh", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	h := export("closed")
	assert.Empty(t, h.Values("X-Oryn-Profile-Sites"), "新装载、浏览器没运行过的 Profile 不知道站点数")
}
