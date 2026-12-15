package orbdrt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// M8 真机验收 B9 / B13 / B18 / B21 的回归：Profile 保存要拿到浏览器里最新的 Cookie。
// fakedesk 的 chromium 与真 Chromium 一样，内存里的 Cookie 只在正常关闭（Browser.close）时落盘，SIGTERM 会丢。

// archiveFiles 把 tar.gz 解成 名字 → 内容。
func archiveFiles(t *testing.T, b []byte) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	tr := tar.NewReader(gz)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		data, err := io.ReadAll(tr)
		require.NoError(t, err)
		out[h.Name] = string(data)
	}
}

// browserCDP 对运行中的浏览器发一条浏览器级 CDP 命令。
func (e *deskEnv) browserCDP(method string, params, result any) {
	e.t.Helper()
	ws := e.rt.desk.devtoolsWS()
	require.NotEmpty(e.t, ws, "browser running")
	require.NoError(e.t, cdpCall(context.Background(), ws, method, params, result))
}

// cookieNames 返回浏览器当前的 Cookie（name=value）。
func (e *deskEnv) cookieNames() []string {
	e.t.Helper()
	var res struct {
		Cookies []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"cookies"`
	}
	e.browserCDP("Storage.getCookies", nil, &res)
	var out []string
	for _, c := range res.Cookies {
		out = append(out, c.Name+"="+c.Value)
	}
	return out
}

func (e *deskEnv) startBrowserHTTP(o *orbHTTP) {
	e.t.Helper()
	var snap apigen.LinkCtlDesktopStateParams
	o.json(http.MethodPost, "/desktop/browser/start", nil, nil, http.StatusOK, &snap)
	require.Equal(e.t, apigen.OrbBrowserStatusRunning, snap.Browser)
}

func persistentCookie(name, value string) map[string]any {
	return map[string]any{"name": name, "value": value, "domain": "example.test", "path": "/", "expires": float64(time.Now().Add(24 * time.Hour).Unix())}
}

// 停机 / 删除前的关闭式保存：浏览器经 Browser.close 落盘后再归档（B9 / B13 / B18 / B21）。
func TestDesktopClosedExportFlushesCookies(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := putProfile(o, testProfileA, "Work", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	e.startBrowserHTTP(o)
	e.browserCDP("Storage.setCookies", map[string]any{"cookies": []any{persistentCookie("sid", "fresh")}}, nil)

	resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"closed"}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	files := archiveFiles(t, b)
	assert.Contains(t, files["Default/fake-cookies.json"], `"value":"fresh"`, "the cookie the browser had in memory reached the archive")
	assert.NotContains(t, files, cookieSnapshotRel, "closed export relies on the browser's own flush")
	_, err := os.Stat(e.profile("Default", "exit-term"))
	assert.ErrorIs(t, err, os.ErrNotExist, "no SIGTERM (it loses unflushed cookies)")
}

// 冻结前 / 接管前的活体保存：浏览器继续运行，Cookie 经 CDP 快照进归档；装载后首次启动时回灌。
func TestDesktopLiveExportCookieSnapshot(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := putProfile(o, testProfileA, "Work", nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	e.startBrowserHTTP(o)
	pid := e.rt.desk.browserPid()
	e.browserCDP("Storage.setCookies", map[string]any{"cookies": []any{
		persistentCookie("sid", "live"),
		persistentCookie("a", "first"),
		map[string]any{"name": "tmp", "value": "session-only", "domain": "example.test", "path": "/"},
	}}, nil)

	resp, live := o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"live"}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(live))
	assert.Equal(t, pid, e.rt.desk.browserPid(), "the browser keeps running")
	files := archiveFiles(t, live)
	assert.NotContains(t, files, "Default/fake-cookies.json", "nothing was flushed to disk yet")
	snap := files[cookieSnapshotRel]
	require.NotEmpty(t, snap, "cookie snapshot in the live archive")
	var cookies []map[string]any
	require.NoError(t, json.Unmarshal([]byte(snap), &cookies))
	var names []string
	for _, c := range cookies {
		names = append(names, c["name"].(string)+"="+c["value"].(string))
	}
	assert.Equal(t, []string{"a=first", "sid=live"}, names, "persistent cookies only, sorted")
	// 快照的字节只随 Cookie 变化（控制面按归档摘要去重）。
	again, err := liveCookies(context.Background(), e.rt.desk.devtoolsWS())
	require.NoError(t, err)
	assert.Equal(t, snap, string(again))

	// 另一份 Profile 目录（相当于另一台 orb）装载这份活体归档，浏览器第一次启动即带上这些 Cookie。
	resp, b = putProfile(o, testProfileB, "Copy", nil, live)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	_, err = os.Stat(e.profile("Default", "oryn-cookies.json"))
	require.NoError(t, err, "snapshot waits on disk until the browser starts")
	e.startBrowserHTTP(o)
	assert.ElementsMatch(t, []string{"a=first", "sid=live"}, e.cookieNames())
	_, err = os.Stat(e.profile("Default", "oryn-cookies.json"))
	assert.ErrorIs(t, err, os.ErrNotExist, "snapshot consumed")

	// 回灌后关闭式保存：Cookie 已由浏览器自己落盘，归档里不再有快照。
	resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"closed"}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	files = archiveFiles(t, b)
	assert.Contains(t, files["Default/fake-cookies.json"], `"value":"live"`)
	assert.NotContains(t, files, cookieSnapshotRel)
}

// 装载后浏览器还没启动过：待回灌的快照原样进归档（活体与关闭式都一样）。
func TestDesktopExportKeepsPendingCookieSnapshot(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	pending := `[{"name":"sid","value":"pending"}]`
	resp, b := putProfile(o, testProfileA, "Work", nil, archiveOf(t, map[string]string{cookieSnapshotRel: pending, "Default/Cookies": "x"}))
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	for _, mode := range []string{"live", "closed"} {
		resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {mode}}, nil, nil)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
		assert.Equal(t, pending, archiveFiles(t, b)[cookieSnapshotRel], mode)
	}
}

// orbd 选好 DevTools 端口、释放之后，别的进程抢先占住 127.0.0.1 上的这个端口并冒充浏览器（/json/version 指回自己）：
// 真 Chromium 此时退到 [::1] 的同一端口并照样打出 `DevTools listening on`。orbd 只认本次浏览器在 stderr 报出的
// 127.0.0.1:port 端点，所以判启动失败、杀掉浏览器，冒充者收不到任何连接，待回灌的 Cookie 快照原样留在磁盘上；
// 下次启动另选端口，快照照常回灌。
func TestDesktopDevtoolsPortTakenNoCookieRestore(t *testing.T) {
	var conns atomic.Int32
	impostor := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"webSocketDebuggerUrl": "ws://" + r.Host + "/devtools/browser/impostor"})
	}))
	impostor.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	impostor.Start()
	t.Cleanup(impostor.Close)
	taken := impostor.Listener.Addr().(*net.TCPAddr).Port
	var useTaken atomic.Bool
	useTaken.Store(true)
	e := newDeskEnv(t, func(c *Config) {
		c.DesktopDevtoolsPort = func() (int, error) {
			if useTaken.Load() {
				return taken, nil
			}
			return devtoolsPortArg()
		}
	})
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	pending, err := json.Marshal([]any{persistentCookie("sid", "pending")})
	require.NoError(t, err)
	resp, b := putProfile(o, testProfileA, "Work", nil, archiveOf(t, map[string]string{cookieSnapshotRel: string(pending), "Default/Cookies": "x"}))
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))

	resp, b = o.do(http.MethodPost, "/desktop/browser/start", nil, nil, nil)
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode, string(b))
	assert.Contains(t, string(b), "127.0.0.1:"+strconv.Itoa(taken))
	assert.Zero(t, conns.Load(), "nothing ever talks to the process holding the port")
	assert.Zero(t, e.rt.desk.browserPid(), "the browser that could not take the port was killed")
	assert.Empty(t, e.rt.desk.devtoolsWS())
	_, err = os.Stat(e.profile(filepath.FromSlash(cookieSnapshotRel)))
	require.NoError(t, err, "the cookie snapshot was not handed to anyone and waits for the next start")

	useTaken.Store(false)
	e.startBrowserHTTP(o)
	assert.NotEqual(t, taken, e.rt.desk.devtoolsPort())
	assert.Equal(t, []string{"sid=pending"}, e.cookieNames())
	_, err = os.Stat(e.profile(filepath.FromSlash(cookieSnapshotRel)))
	assert.ErrorIs(t, err, os.ErrNotExist, "snapshot consumed by the real browser")
	assert.Zero(t, conns.Load())
}

// devtoolsWatch 只认第一行 `DevTools listening on`（可跨多次 Write、带 \r），超长行整行跳过；
// devtoolsEndpoint 只接受 ws://127.0.0.1:<所选端口>/devtools/browser/<id>。
func TestDevtoolsEndpointFromStderr(t *testing.T) {
	w := newDevtoolsWatch()
	for _, chunk := range []string{
		"[1:2:ERROR:x.cc] noise\n" + strings.Repeat("y", devtoolsLineMax+10),
		"DevTools listening on ws://evil/ in an overlong line\n",
		"\nDevTools listen", "ing on ws://127.0.0.1:4242/devtools/browser/ab-cd\r\n",
		"DevTools listening on ws://127.0.0.1:9/devtools/browser/second\n",
	} {
		n, err := w.Write([]byte(chunk))
		require.NoError(t, err)
		require.Equal(t, len(chunk), n)
	}
	require.Len(t, w.ch, 1)
	assert.Equal(t, "ws://127.0.0.1:4242/devtools/browser/ab-cd", <-w.ch)
	assert.Empty(t, w.ch, "only the first line counts")

	ok, err := devtoolsEndpoint("ws://127.0.0.1:4242/devtools/browser/ab-cd", 4242)
	require.NoError(t, err)
	assert.Equal(t, "ws://127.0.0.1:4242/devtools/browser/ab-cd", ok)
	for _, bad := range []string{
		"ws://[::1]:4242/devtools/browser/ab-cd", // 127.0.0.1 被占时 Chromium 的退路
		"ws://127.0.0.1:4243/devtools/browser/ab-cd",
		"ws://localhost:4242/devtools/browser/ab-cd",
		"wss://127.0.0.1:4242/devtools/browser/ab-cd",
		"ws://u@127.0.0.1:4242/devtools/browser/ab-cd",
		"ws://127.0.0.1:4242/devtools/page/ab-cd",
		"ws://127.0.0.1:4242/devtools/browser/",
		"ws://127.0.0.1:4242/devtools/browser/ab-cd?x=1",
	} {
		_, err := devtoolsEndpoint(bad, 4242)
		assert.Error(t, err, bad)
	}
}

// Go 审查 high #3：导出用与还原相同的条目数与解包字节上限，超限在输出之前 413，不交出无法装载的归档。
func TestDesktopExportEnforcesRestoreLimits(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := putProfile(o, testProfileA, "Work", nil, archiveOf(t, map[string]string{
		"Default/a": "12345", "Default/b": "67890", "Default/c": "abcde", "Local State": "{}",
	}))
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))

	export := func() (*http.Response, []byte) {
		return o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"closed"}}, nil, nil)
	}
	oldEntries, oldBytes := maxProfileEntries, maxProfileUnpackedBytes
	t.Cleanup(func() { maxProfileEntries, maxProfileUnpackedBytes = oldEntries, oldBytes })

	maxProfileEntries = 3
	resp, b = export()
	assert.Equal(t, "too_large", o.errCode(resp, b, http.StatusRequestEntityTooLarge), "4 files > 3")
	maxProfileEntries = oldEntries

	maxProfileUnpackedBytes = 16
	resp, b = export()
	assert.Equal(t, "too_large", o.errCode(resp, b, http.StatusRequestEntityTooLarge), "17 bytes > 16")

	// 写归档的过程本身也守着上限（预估之后文件又变大时中途失败，而不是交出超限的归档）。
	err := writeProfileArchive(io.Discard, e.profile(), nil)
	var ae *apiError
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, "too_large", ae.code)
	err = writeProfileArchive(io.Discard, t.TempDir(), []byte(strings.Repeat("c", 17)))
	require.ErrorAs(t, err, &ae, "the cookie snapshot counts too")

	maxProfileUnpackedBytes = 17
	resp, b = export()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	dst := t.TempDir() + "/profile"
	require.NoError(t, extractProfileArchive(bytes.NewReader(b), dst), "an exported archive always restores")
}

// 安全审查 F1：user namespace 不可用时退回 --no-sandbox，但不再加 --test-type（保留 Chromium 的警告条）。
func TestDesktopBrowserArgsWithoutUserNS(t *testing.T) {
	e := newDeskEnv(t, func(c *Config) { c.DesktopUserNS = func() bool { return false } })
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := o.do(http.MethodDelete, "/desktop/profile", nil, nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	e.startBrowserHTTP(o)
	pid := e.rt.desk.browserPid()
	assert.Equal(t, []string{
		"--user-data-dir=" + e.profile(), "--remote-debugging-port=" + strconv.Itoa(e.rt.desk.devtoolsPort()), "--no-first-run", "--no-default-browser-check",
		"--password-store=basic", "--use-angle=gl", "--ignore-gpu-blocklist", "--disable-gpu-compositing",
		"--no-sandbox", "--hide-crash-restore-bubble", "--start-maximized", "about:blank",
	}, procArgs(t, pid)[1:])
}

// orbd 意外退出（guest-init 重启前 SIGKILL 掉上一代的 Chromium）后，同一 HOME 上的新一代 orbd 仍把「自上次装载 /
// 关闭式导出以来浏览器启动过」的独占副本报为 dirty（OD4-03）；控制面 keep 装载不清它，关闭式导出之后才清。
func TestDesktopDirtySurvivesOrbdRestart(t *testing.T) {
	home := t.TempDir()
	t.Run("gen1", func(t *testing.T) {
		e := newDeskEnv(t, func(c *Config) { c.Home = home })
		e.wait("display ready", displayIs(true))
		o := newOrbHTTP(t, e.cp, e.rt)
		resp, b := putProfile(o, testProfileA, "Work", nil, nil)
		require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
		assert.False(t, e.marker().Dirty)
		e.startBrowserHTTP(o)
		require.True(t, e.rt.desk.snapshot().Dirty)
		assert.True(t, e.marker().Dirty, "dirty 落进标记")
		// 浏览器已把登录态写进 Profile 目录
		p := e.profile("Default", "Local Storage", "leveldb", "000003.log")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("logged-in"), 0o600))
		pid := e.rt.desk.browserPid()
		require.Positive(t, pid)
		_ = procgroup.Kill(pid)
		e.wait("browser stopped", browserIs(apigen.OrbBrowserStatusStopped))
	})

	e := newDeskEnv(t, func(c *Config) { c.Home = home })
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	st := e.rt.desk.snapshot()
	require.NotNil(t, st.ProfileID)
	assert.True(t, st.Dirty, "新一代 orbd 恢复 dirty")

	// 控制面 BeforeReady 的 keep 装载（同一修订）不清 dirty
	resp, b := putProfile(o, testProfileA, "Work", url.Values{"keep": {"1"}, "mode": {"exclusive"}}, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	assert.True(t, e.rt.desk.snapshot().Dirty, "keep 装载后仍有东西可存")

	// 关闭式导出后清零并落盘
	resp, b = o.do(http.MethodGet, "/desktop/profile/export", url.Values{"mode": {"closed"}}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	assert.Equal(t, "logged-in", archiveFiles(t, b)["Default/Local Storage/leveldb/000003.log"])
	assert.False(t, e.rt.desk.snapshot().Dirty)
	assert.False(t, e.marker().Dirty)
}
