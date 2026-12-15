package orbdrt

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 真跑 oryn-orb.ts 的 browser_login（testdata/browser_login.ts）：桌面启用时注册、sock 请求参数、结果文本、错误码说明与桌面指引。
func TestBrowserLoginTool(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("没有 bun，跳过扩展实跑检查")
	}
	// Bun 的 os.homedir() 在启动时就取定 HOME，脚本里改 process.env.HOME 不影响扩展的 desktopEnabled()：
	// 由这里给一个带 desktop.yml 的临时 HOME，不依赖本机家目录的桌面状态。
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(home+"/.oryn/core", 0o755))
	require.NoError(t, os.WriteFile(home+"/.oryn/core/desktop.yml", nil, 0o644))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bun, "testdata/browser_login.ts", "assets/oryn-orb.ts")
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "browser_login.ts 失败：\n%s", string(out))
	assert.Equal(t, "OK", strings.TrimSpace(string(out)))
}

// 代填登录用的假凭据：结果、错误信息里都不应出现。
const (
	loginTestUser = "alice@example.com"
	loginTestPass = "s3cr3t-Pa55!word"
	loginTestOTP  = "482913"
)

// login.list / login.fill 在 orbd 一侧的拒绝：参数无效（不需要桌面）、桌面未启用、浏览器没在运行、用户接管桌面。
func TestLoginSockRejects(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	for _, c := range []struct {
		method string
		params map[string]any
	}{
		{orbsock.MethodLoginList, map[string]any{"threadId": "../x"}},
		{orbsock.MethodLoginFill, map[string]any{"threadId": libThread, "field": "login"}},
		{orbsock.MethodLoginFill, map[string]any{"threadId": libThread, "id": "v:i", "field": "password"}},
	} {
		_, err := sockCall(t, rt, c.method, c.params, nil)
		assert.Equal(t, orbsock.CodeInvalidParams, sockErrCode(err), "%v", c.params)
	}
	_, err := sockCall(t, rt, orbsock.MethodLoginList, orbsock.LoginListParams{ThreadID: libThread}, nil)
	assert.Equal(t, orbsock.CodeNotSupported, sockErrCode(err))

	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	_, err = sockCall(t, e.rt, orbsock.MethodLoginList, orbsock.LoginListParams{ThreadID: libThread}, nil)
	assert.Equal(t, orbsock.CodeNoBrowser, sockErrCode(err))

	e.rt.desk.takeControl()
	_, err = sockCall(t, e.rt, orbsock.MethodLoginFill, orbsock.LoginFillParams{ThreadID: libThread, ID: "v:i", Field: apigen.LoginFieldLogin}, nil)
	assert.Equal(t, orbsock.CodeControlUser, sockErrCode(err))
}

// realChromium 起一个无头的真 Chromium（--remote-debugging-port=0），返回它的浏览器级 DevTools 端点。找不到 Chromium
// 时跳过；ORYN_REQUIRE_CHROMIUM=1 时改为失败。
//
// Chromium 自成进程组。t 结束时 SIGKILL 整组，并等到 stderr 读到 EOF（组内各子进程与组外的 crashpad 都继承了它，
// EOF 即它们全部退出）才轮到 t.TempDir 删 Profile：只杀主进程的话，网络服务等子进程在主进程被回收后才因 IPC 断开
// 而正常退出，退出前还会写 Default/（Network Persistent State、Reporting and NEL-journal），与删除赛跑。
//
// 等端点的时限：本机冷启动约 0.1s，CI（ubuntu-24.04 的 rest 片，与其它包的编译、测试同时跑）上实测 7s、8s、17s，
// 也出现过超过 30s 的；Chromium 先退出时立刻失败，失败信息带上 stderr 末尾。
func realChromium(t *testing.T) string {
	t.Helper()
	var bin string
	for _, n := range []string{"chromium", "chromium-browser", "google-chrome-stable", "google-chrome"} {
		if p, err := realLookPath(n); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		if os.Getenv("ORYN_REQUIRE_CHROMIUM") == "1" {
			t.Fatal("ORYN_REQUIRE_CHROMIUM=1，但找不到 Chromium")
		}
		t.Skip("chromium not installed")
	}
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0",
		"--user-data-dir="+t.TempDir(), "--no-first-run", "--no-default-browser-check", "--disable-gpu", "--no-sandbox",
		"--disable-extensions", "about:blank")
	procgroup.Set(cmd)
	stderr, err := cmd.StderrPipe()
	require.NoError(t, err)
	start := time.Now()
	require.NoError(t, cmd.Start())
	var (
		mu   sync.Mutex
		tail []string // stderr 的最后几行，失败时附上
	)
	ws := make(chan string, 1)
	done := make(chan struct{}) // stderr 已读到 EOF，主进程已回收
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() { // 读到底：不读的话 Chromium 写 stderr 会阻塞
			line := sc.Text()
			if ep, ok := strings.CutPrefix(line, "DevTools listening on "); ok {
				select {
				case ws <- ep:
				default:
				}
			}
			mu.Lock()
			if tail = append(tail, line); len(tail) > 20 {
				tail = tail[1:]
			}
			mu.Unlock()
		}
		_ = cmd.Wait()
	}()
	t.Cleanup(func() {
		_ = procgroup.Kill(cmd.Process.Pid)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("chromium processes still hold stderr 10s after SIGKILL")
		}
	})
	stderrTail := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(tail, "\n")
	}
	select {
	case ep := <-ws:
		t.Logf("chromium reported its DevTools endpoint after %s", time.Since(start).Round(time.Millisecond))
		return ep
	case <-done:
		t.Fatalf("chromium exited during startup: %v\nstderr:\n%s", cmd.ProcessState, stderrTail())
	case <-time.After(60 * time.Second):
		t.Fatalf("chromium did not report its DevTools endpoint within 60s\nstderr:\n%s", stderrTail())
	}
	return ""
}

// loginPages 是测试登录页。
var loginPages = map[string]string{
	// 普通登录页：前面有搜索框，用户名框有旧值。
	"/login": `<form><input type="search" name="q" placeholder="Search">
<input id="user" name="user" autocomplete="username" value="old">
<input id="pw" type="password" name="password"><button>Sign in</button></form>`,
	// 受控输入：值只经 input 事件进状态，定时把 DOM 改回状态（像 React）；不触发 input 的写法会被改回去。
	"/react": `<div><input id="user" type="email" name="email"><input id="pw" type="password" name="password"></div>
<script>
window.appState = { email: "", password: "" };
for (const el of document.querySelectorAll("input")) el.addEventListener("input", () => { appState[el.name] = el.value; });
setInterval(() => { for (const el of document.querySelectorAll("input")) if (el.value !== appState[el.name]) el.value = appState[el.name]; }, 20);
</script>`,
	// 多步登录的第一步：只有用户名框。
	"/step1": `<form><input id="user" name="identifier" type="text" placeholder="Email or phone"><button>Next</button></form>`,
	// 分格 OTP：输入后自动跳到下一格。
	"/otp": `<div id="cells">` + strings.Repeat(`<input type="text" inputmode="numeric" maxlength="1">`, 6) + `</div>
<script>
const cells = Array.from(document.querySelectorAll("#cells input"));
cells.forEach((el, i) => el.addEventListener("input", () => { if (el.value && cells[i + 1]) cells[i + 1].focus(); }));
window.code = () => cells.map((c) => c.value).join("");
</script>`,
	// 单个验证码框。
	"/otp1": `<input id="code" name="code" autocomplete="one-time-code" inputmode="numeric">`,
	// 没有可填的字段。
	"/blank": `<p>hello</p>`,
}

func loginServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := loginPages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<!doctype html><html><body>%s</body></html>", body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// loginBrowser 是测试里直接驱动真 Chromium 的 CDP 连接。
type loginBrowser struct {
	t *testing.T
	c *cdpSession
}

func (b *loginBrowser) call(sess, method string, params, result any) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(b.t, b.c.call(ctx, sess, method, params, result), method)
}

// open 在新窗口里开一个标签打开 url（每个窗口的前台标签都可见），等到加载完，返回 targetId 与会话；t 结束时关掉
// （每个子测试只看到自己的标签）。
func (b *loginBrowser) open(t *testing.T, url string) (string, string) {
	t.Helper()
	var tg struct {
		TargetID string `json:"targetId"`
	}
	b.call("", "Target.createTarget", map[string]any{"url": url, "newWindow": true}, &tg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = b.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": tg.TargetID}, nil)
	})
	var at struct {
		SessionID string `json:"sessionId"`
	}
	b.call("", "Target.attachToTarget", map[string]any{"targetId": tg.TargetID, "flatten": true}, &at)
	// 新标签先是已加载完的 about:blank，要等到导航到 url 之后。
	require.Eventually(t, func() bool {
		var res struct {
			Result struct {
				Value any `json:"value"`
			} `json:"result"`
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := b.c.call(ctx, at.SessionID, "Runtime.evaluate", map[string]any{"expression": "location.href + ' ' + document.readyState", "returnByValue": true}, &res)
		return err == nil && res.Result.Value == url+" complete"
	}, 10*time.Second, 20*time.Millisecond)
	return tg.TargetID, at.SessionID
}

// eval 在页面主世界里求值（按值返回）。
func (b *loginBrowser) eval(sess, expr string) any {
	b.t.Helper()
	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	b.call(sess, "Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, &res)
	return res.Result.Value
}

// loginCP 是假控制面的 login.list / login.get 应答，记下收到的参数。
type loginCP struct {
	mu     sync.Mutex
	lists  []apigen.LinkCtlLoginListParams
	gets   []apigen.LinkCtlLoginGetParams
	origin string // 非空时 login.get 回这个 origin（模拟页面与登录项不符）
	getErr *link.CtlError
}

func (l *loginCP) handle(method string, params json.RawMessage) (any, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch method {
	case string(apigen.MethodLoginList):
		var p apigen.LinkCtlLoginListParams
		_ = json.Unmarshal(params, &p)
		l.lists = append(l.lists, p)
		o, _ := webOrigin(p.URL)
		return apigen.LinkCtlLoginListResult{Origin: o, Logins: []apigen.LinkCtlLoginItem{
			{ID: "v1:i1", Title: "Example", Username: new(loginTestUser)},
		}}, true, nil
	case string(apigen.MethodLoginGet):
		var p apigen.LinkCtlLoginGetParams
		_ = json.Unmarshal(params, &p)
		l.gets = append(l.gets, p)
		if l.getErr != nil {
			return nil, true, l.getErr
		}
		o, _ := webOrigin(p.URL)
		if l.origin != "" {
			o = l.origin
		}
		res := apigen.LinkCtlLoginGetResult{Origin: o}
		if p.Field == apigen.LoginFieldOtp {
			res.Otp = new(loginTestOTP)
		} else {
			res.Username, res.Password = new(loginTestUser), new(loginTestPass)
		}
		return res, true, nil
	}
	return nil, false, nil
}

func (l *loginCP) lastGet() apigen.LinkCtlLoginGetParams {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gets[len(l.gets)-1]
}

// 1Password 代填：orbd 在真 Chromium（无头）的登录页上填写控制面给的值，结果与错误里不带明文。
func TestLoginFillChromium(t *testing.T) {
	ws := realChromium(t)
	srvA, srvB := loginServer(t), loginServer(t)

	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, b := o.do(http.MethodDelete, "/desktop/profile", nil, nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, string(b))
	_, err := sockCall(t, e.rt, orbsock.MethodDesktopBrowserStart, nil, nil)
	require.NoError(t, err)
	// 浏览器由 fakedesk 扮演；把 orbd 用的 DevTools 端点换成真 Chromium 的。
	e.rt.desk.mu.Lock()
	e.rt.desk.devWS = ws
	e.rt.desk.mu.Unlock()

	lcp := &loginCP{}
	e.cp.extra = lcp.handle

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	c, err := dialCDP(ctx, ws)
	cancel()
	require.NoError(t, err)
	t.Cleanup(c.close)
	br := &loginBrowser{t: t, c: c}

	fill := func(p orbsock.LoginFillParams) (orbsock.LoginFillResult, error) {
		t.Helper()
		if p.ThreadID == "" {
			p.ThreadID = libThread
		}
		if p.ID == "" {
			p.ID = "v1:i1"
		}
		raw, err := sockCall(t, e.rt, orbsock.MethodLoginFill, p, nil)
		assert.NotContains(t, string(raw), loginTestPass)
		assert.NotContains(t, string(raw), loginTestOTP)
		if err != nil {
			assert.NotContains(t, err.Error(), loginTestPass)
			assert.NotContains(t, err.Error(), loginTestUser)
			return orbsock.LoginFillResult{}, err
		}
		var res orbsock.LoginFillResult
		require.NoError(t, json.Unmarshal(raw, &res))
		return res, nil
	}
	t.Run("login page", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/login")
		raw, err := sockCall(t, e.rt, orbsock.MethodLoginList, orbsock.LoginListParams{ThreadID: libThread}, nil)
		require.NoError(t, err)
		var list apigen.LinkCtlLoginListResult
		require.NoError(t, json.Unmarshal(raw, &list))
		assert.Equal(t, srvA.URL, list.Origin)
		require.Len(t, list.Logins, 1)
		assert.Equal(t, "v1:i1", list.Logins[0].ID)
		assert.Equal(t, srvA.URL+"/login", lcp.lists[len(lcp.lists)-1].URL, "以标签的地址问控制面")

		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		require.NoError(t, err)
		assert.Equal(t, orbsock.LoginFillResult{Origin: srvA.URL, Filled: []string{"username", "password"}}, res)
		assert.Equal(t, apigen.LinkCtlLoginGetParams{ThreadID: libThread, ID: "v1:i1", Field: apigen.LoginFieldLogin, URL: srvA.URL + "/login"}, lcp.lastGet())
		assert.Equal(t, loginTestUser, br.eval(sess, "document.getElementById('user').value"), "旧值被替换")
		assert.Equal(t, loginTestPass, br.eval(sess, "document.getElementById('pw').value"))
		assert.Equal(t, "", br.eval(sess, "document.querySelector('[name=q]').value"), "搜索框不动")
		assert.Equal(t, srvA.URL+"/login", br.eval(sess, "location.href"), "不提交表单")
	})

	t.Run("controlled inputs", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/react")
		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		require.NoError(t, err)
		assert.Equal(t, []string{"username", "password"}, res.Filled)
		assert.Equal(t, loginTestUser, br.eval(sess, "appState.email"))
		assert.Equal(t, loginTestPass, br.eval(sess, "appState.password"))
	})

	t.Run("username only step", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/step1")
		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		require.NoError(t, err)
		assert.Equal(t, []string{"username"}, res.Filled)
		assert.Contains(t, res.Note, "multi-step")
		assert.Equal(t, loginTestUser, br.eval(sess, "document.getElementById('user').value"))
	})

	t.Run("origin mismatch", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/login")
		lcp.mu.Lock()
		lcp.origin = "https://other.example"
		lcp.mu.Unlock()
		defer func() {
			lcp.mu.Lock()
			lcp.origin = ""
			lcp.mu.Unlock()
		}()
		_, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		assert.Equal(t, orbsock.CodeOriginMismatch, sockErrCode(err), "%v", err)
		assert.Equal(t, "", br.eval(sess, "document.getElementById('pw').value"), "不填")
		assert.Equal(t, "old", br.eval(sess, "document.getElementById('user').value"))
	})

	t.Run("control plane error passes through", func(t *testing.T) {
		br.open(t, srvA.URL+"/login")
		lcp.mu.Lock()
		lcp.getErr = &link.CtlError{Code: "not_configured", Message: "1Password is not connected"}
		lcp.mu.Unlock()
		defer func() {
			lcp.mu.Lock()
			lcp.getErr = nil
			lcp.mu.Unlock()
		}()
		_, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		assert.Equal(t, "not_configured", sockErrCode(err))
	})

	t.Run("no field", func(t *testing.T) {
		br.open(t, srvA.URL+"/blank")
		n := len(lcp.gets)
		_, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		assert.Equal(t, orbsock.CodeNoField, sockErrCode(err))
		assert.Contains(t, err.Error(), "iframes")
		assert.Len(t, lcp.gets, n, "没有字段时不向控制面取明文")
	})

	t.Run("several visible tabs", func(t *testing.T) {
		_, sessA := br.open(t, srvA.URL+"/login")
		_, sessB := br.open(t, srvB.URL+"/login")
		_, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin})
		require.Equal(t, orbsock.CodeAmbiguousPage, sockErrCode(err), "%v", err)
		assert.Contains(t, err.Error(), srvA.URL)
		assert.Contains(t, err.Error(), srvB.URL)
		assert.NotContains(t, err.Error(), "/login", "只列 origin")

		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin, URL: srvB.URL + "/login"})
		require.NoError(t, err)
		assert.Equal(t, srvB.URL, res.Origin)
		assert.Equal(t, loginTestPass, br.eval(sessB, "document.getElementById('pw').value"))
		assert.Equal(t, "", br.eval(sessA, "document.getElementById('pw').value"))

		_, err = fill(orbsock.LoginFillParams{Field: apigen.LoginFieldLogin, URL: "https://nowhere.example/login"})
		assert.Equal(t, orbsock.CodeNoPage, sockErrCode(err))
	})

	t.Run("otp cells", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/otp")
		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldOtp})
		require.NoError(t, err)
		assert.Equal(t, []string{"otp"}, res.Filled)
		assert.Equal(t, apigen.LoginFieldOtp, lcp.lastGet().Field)
		assert.Equal(t, loginTestOTP, br.eval(sess, "code()"))
	})

	t.Run("otp single", func(t *testing.T) {
		_, sess := br.open(t, srvA.URL+"/otp1")
		res, err := fill(orbsock.LoginFillParams{Field: apigen.LoginFieldOtp})
		require.NoError(t, err)
		assert.Equal(t, []string{"otp"}, res.Filled)
		assert.Equal(t, loginTestOTP, br.eval(sess, "document.getElementById('code').value"))
	})
}
