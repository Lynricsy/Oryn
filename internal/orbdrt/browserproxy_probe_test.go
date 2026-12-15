//go:build linux

package orbdrt

// M36 Chromium 在「固定代理 + 本地转发器」受管策略下的行为探针（plan-m36 S1，S3 起驱动真实的转发器 browserProxy）。
// 只在 ORYN_M36_CHROMIUM=1、且 /etc/chromium/policies/managed/oryn.json 与 images/orb/chromium-policy.json
// 逐字节相同时运行；会占用 127.0.0.1:7824。策略对本机所有 Chromium 生效（含桌面 Chromium），
// 所以应在一次性环境（沙箱）里跑，或在桌面 Chromium 停止时跑，跑完恢复原策略。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	probePolicyPath = "/etc/chromium/policies/managed/oryn.json"
	probeProxyAddr  = "127.0.0.1:7824"
	probeProxyPort  = 7824
)

// probeBrowser 模拟 orbd 对桌面浏览器的认知（desktop.proxyBrowser）：当前进程组号与最近一次退出的时刻。
type probeBrowser struct {
	mu       sync.Mutex
	pgid     int
	exitedAt time.Time
}

func (b *probeBrowser) set(pgid int) {
	b.mu.Lock()
	b.pgid = pgid
	b.mu.Unlock()
}

func (b *probeBrowser) exited() {
	b.mu.Lock()
	b.exitedAt = time.Now()
	b.mu.Unlock()
}

func (b *probeBrowser) info() ([]int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return groupsOf(b.pgid), !b.exitedAt.IsZero() && time.Since(b.exitedAt) < browserUnsettledAfterExit
}

// probeRecorder 记录真实转发器上发生的事：CONNECT 目标与 absolute-form 地址、每条连接的归属与查找耗时、
// 同时在线的 Chromium→转发器连接数。
type probeRecorder struct {
	mu        sync.Mutex
	connects  []string
	absolutes []string
	origins   map[connOrigin]int
	lookups   []time.Duration // 归到桌面的连接的查找耗时（热路径）
	slow      []string        // 其余连接的归属与耗时（要全量扫描，单独记录）
	active    int
	peak      int
}

func (p *probeRecorder) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connects, p.absolutes = nil, nil
	p.origins = map[connOrigin]int{}
	p.lookups, p.slow = nil, nil
	p.peak = p.active
}

func (p *probeRecorder) request(r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Method == http.MethodConnect {
		p.connects = append(p.connects, r.Host)
	} else if r.URL.Host != "" {
		p.absolutes = append(p.absolutes, r.URL.String())
	}
}

func (p *probeRecorder) origin(o connOrigin, took time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.origins[o]++
	if o == originDesktop {
		p.lookups = append(p.lookups, took)
	} else {
		p.slow = append(p.slow, fmt.Sprintf("%s:%s", o, took.Round(time.Microsecond)))
	}
}

func (p *probeRecorder) conn(delta int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.active += delta
	p.peak = max(p.peak, p.active)
}

func (p *probeRecorder) counts() (origins map[connOrigin]int, peak int, connects, absolutes []string, p99 time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	origins = map[connOrigin]int{}
	for k, v := range p.origins {
		origins[k] = v
	}
	l := append([]time.Duration(nil), p.lookups...)
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	if len(l) > 0 {
		p99 = l[(len(l)*99)/100]
	}
	return origins, p.peak, append([]string(nil), p.connects...), append([]string(nil), p.absolutes...), p99
}

// probeForwarder 在 127.0.0.1:7824 上起真实的转发器（直连模式），直连拨号经 route 把目标指到本地源站，
// 归属换成「调用生产的 attributeConn 并计时」的包装。同时在线的连接数用 ConnState 计（不包装连接，隧道与生产一样
// 走 splice），只计普通 http 连接，被劫持的隧道不计。
func probeForwarder(t *testing.T, browser *probeBrowser, route func(hostport string) string) (*browserProxy, *probeRecorder) {
	t.Helper()
	ln, err := net.Listen("tcp", probeProxyAddr)
	require.NoError(t, err, "127.0.0.1:7824 被占用")
	rec := &probeRecorder{}
	rec.reset()
	fwd := newBrowserProxy(ln, defaultProcRoot, browser.info, slog.Default(), nil)
	fwd.srv.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateNew:
			rec.conn(1)
		case http.StateHijacked, http.StateClosed:
			rec.conn(-1)
		}
	}
	fwd.dialDirect = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, route(addr))
	}
	fwd.attribute = func(remote *net.TCPAddr) connOrigin {
		start := time.Now()
		o := fwd.attr.attributeConn(remote)
		rec.origin(o, time.Since(start))
		return o
	}
	inner := fwd.srv.Handler
	fwd.srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.request(r)
		inner.ServeHTTP(w, r)
	})
	_, err = fwd.configure(apigen.LinkCtlDesktopProxyParams{Mode: apigen.LinkCtlDesktopProxyModeDirect, Source: apigen.OrbDesktopProxySourceDefault})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		fwd.serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return fwd, rec
}

// probeOriginServer 是 m36.test 背后的本地源站（HTTP 与 TLS 共用一个 handler）。
type probeOriginServer struct {
	mu       sync.Mutex
	reports  map[string][]byte
	notify   chan string
	direct   []string
	inflight int
}

func (o *probeOriginServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, strings.ReplaceAll(probePageHTML, "__STUN__", r.URL.Query().Get("stun")))
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, probeLoopHTML)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("/direct", func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.direct = append(o.direct, r.Host)
		o.mu.Unlock()
		_, _ = io.WriteString(w, "direct")
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		_ = c.Close(websocket.StatusNormalClosure, "")
	})
	mux.HandleFunc("/poll", func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.inflight++
		o.mu.Unlock()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			o.mu.Lock()
			n := o.inflight
			o.mu.Unlock()
			if n >= 40 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		o.mu.Lock()
		o.inflight--
		o.mu.Unlock()
		_, _ = io.WriteString(w, "polled")
	})
	mux.HandleFunc("/report", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		kind := r.URL.Query().Get("kind")
		o.mu.Lock()
		o.reports[kind] = b
		o.mu.Unlock()
		select {
		case o.notify <- kind:
		default:
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		mux.ServeHTTP(w, r)
	})
}

func (o *probeOriginServer) wait(t *testing.T, kind string, d time.Duration) []byte {
	t.Helper()
	deadline := time.After(d)
	for {
		o.mu.Lock()
		b, ok := o.reports[kind]
		o.mu.Unlock()
		if ok {
			return b
		}
		select {
		case <-o.notify:
		case <-deadline:
			t.Fatalf("没有等到 %s 报告", kind)
		}
	}
}

const probePageHTML = `<!doctype html><script>
const sleep = ms => new Promise(r => setTimeout(r, ms));
function sock(u) {
  return new Promise(res => {
    try {
      const w = new WebSocket(u);
      w.onopen = () => { w.close(); res('open'); };
      w.onerror = () => res('error');
      setTimeout(() => res('timeout'), 5000);
    } catch (e) { res('throw ' + e); }
  });
}
(async () => {
  const r = {};
  try { r.https = await (await fetch('https://m36.test/echo')).text(); } catch (e) { r.https = 'err ' + e; }
  r.ws = await sock('ws://m36.test/ws');
  r.wss = await sock('wss://m36.test/ws');
  r.candidates = [];
  r.ice = 'skipped';
  const stun = '__STUN__';
  if (stun) {
    try {
      const pc = new RTCPeerConnection({iceServers: [{urls: 'stun:' + stun}]});
      pc.onicecandidate = e => { if (e.candidate) r.candidates.push(e.candidate.candidate); };
      pc.createDataChannel('probe');
      await pc.setLocalDescription(await pc.createOffer());
      r.ice = 'started';
      await sleep(3000);
      pc.close();
    } catch (e) { r.ice = 'err ' + e; }
  }
  const polls = await Promise.all([...Array(60)].map((_, i) =>
    fetch('http://h' + i + '.m36.test/poll').then(x => x.text()).catch(e => 'err ' + e)));
  r.polls = polls.filter(x => x === 'polled').length;
  await fetch('/report?kind=main', {method: 'POST', body: JSON.stringify(r)});
})();
</script>`

const probeLoopHTML = `<!doctype html><script>
(async () => {
  for (let i = 0; ; i++) {
    try { await fetch('http://r' + (i % 50) + '.m36.test/echo', {cache: 'no-store'}); } catch (e) {}
  }
})();
</script>`

// probeChromiumArgs 取设计预览的 headless 参数（design.go designRunChromium），外加测试证书放行。
func probeChromiumArgs(dir string, extra ...string) []string {
	args := []string{
		"--headless=new", "--disable-gpu", "--hide-scrollbars", "--mute-audio",
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync",
		"--disable-background-networking", "--disable-component-update", "--disable-dev-shm-usage",
		"--ignore-certificate-errors", "--user-data-dir=" + dir,
	}
	if os.Getenv("ORYN_M36_NO_SANDBOX") == "1" {
		args = append(args, "--no-sandbox")
	}
	return append(args, extra...)
}

func probeEnv(dir string) []string {
	return append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+dir, "XDG_CACHE_HOME="+dir)
}

// probeStart 起一个常驻的 headless Chromium（独立进程组），extra 追加在 URL 之前。返回进程组号与停止函数：
// stop(false) 直接 SIGKILL 整个进程组；stop(true) 经 DevTools 发 Browser.close 让浏览器正常退出（NetLog 才会写完整；
// SIGTERM 下 headless Chromium 会退出但不收尾 NetLog），10s 内没退再 SIGKILL。
func probeStart(t *testing.T, bin, url string, extra ...string) (int, func(graceful bool)) {
	t.Helper()
	dir := t.TempDir()
	args := append(append([]string{"--remote-debugging-port=0"}, extra...), url)
	cmd := exec.Command(bin, probeChromiumArgs(dir, args...)...)
	cmd.Env = probeEnv(dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	var once sync.Once
	stop := func(graceful bool) {
		once.Do(func() {
			if graceful {
				if err := probeBrowserClose(dir); err != nil {
					t.Logf("Browser.close 失败：%v", err)
				}
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Log("Chromium 收到 Browser.close 后 10s 未退出，改用 SIGKILL")
				}
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		})
	}
	t.Cleanup(func() { stop(false) })
	return cmd.Process.Pid, stop
}

// probeBrowserClose 读 user-data-dir 下的 DevToolsActivePort，经浏览器级 DevTools 连接发 Browser.close。
func probeBrowserClose(dir string) error {
	b, err := os.ReadFile(filepath.Join(dir, "DevToolsActivePort"))
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		return fmt.Errorf("DevToolsActivePort 内容不完整：%q", b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+lines[0]+lines[1], nil)
	if err != nil {
		return err
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"id":1,"method":"Browser.close"}`)); err != nil {
		return err
	}
	// 浏览器关闭时会断开连接；读到应答或连接断开都算发出成功。
	_, _, _ = c.Read(ctx)
	return nil
}

// probeNetLogResolves 解析 --log-net-log 写出的 NetLog（必须是浏览器正常退出后的完整 JSON），返回两类主机的出现次数：
//   - jobs：HOST_RESOLVER_MANAGER_JOB 的 params.host。只有真正要查网络（SYSTEM / DNS / 安全 DNS / mDNS 任务）时
//     HostResolverManager 才会建 Job，这是「本地做了 DNS 解析」的判据。
//   - requests：HOST_RESOLVER_MANAGER_REQUEST 的 params.host。经代理的目标也会出现在这里：实测 Chromium 158 对每个
//     经代理的请求都会发一次只查缓存与 hosts 文件的本地请求（任务序列 [4,9]，不建 Job，strace 下没有任何 :53 系统调用，
//     可解析的 www.google.com 也立即返回 ERR_NAME_NOT_RESOLVED），它不产生 DNS 流量，只记录不判失败。
func probeNetLogResolves(t *testing.T, path string) (jobs, requests map[string]int) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var nl struct {
		Constants struct {
			LogEventTypes map[string]int `json:"logEventTypes"`
		} `json:"constants"`
		Events []struct {
			Type   int             `json:"type"`
			Params json.RawMessage `json:"params"`
		} `json:"events"`
	}
	require.NoError(t, json.Unmarshal(data, &nl), "NetLog 不是完整 JSON（浏览器没有正常退出？）")
	jobType, ok1 := nl.Constants.LogEventTypes["HOST_RESOLVER_MANAGER_JOB"]
	reqType, ok2 := nl.Constants.LogEventTypes["HOST_RESOLVER_MANAGER_REQUEST"]
	require.True(t, ok1 && ok2, "NetLog 常量表里缺 HOST_RESOLVER_MANAGER_JOB / _REQUEST")
	jobs, requests = map[string]int{}, map[string]int{}
	for _, e := range nl.Events {
		if (e.Type != jobType && e.Type != reqType) || len(e.Params) == 0 {
			continue
		}
		var p struct {
			Host string `json:"host"`
		}
		if json.Unmarshal(e.Params, &p) != nil || p.Host == "" {
			continue
		}
		if e.Type == jobType {
			jobs[p.Host]++
		} else {
			requests[p.Host]++
		}
	}
	return jobs, requests
}

// probeResolved 报告 hosts 里是否有 name 或其子域（params.host 形如 "name"、"scheme://name"、"scheme://name:port"）。
func probeResolved(hosts map[string]int, name string) bool {
	for h := range hosts {
		if _, rest, ok := strings.Cut(h, "://"); ok {
			h = rest
		}
		if host, _, err := net.SplitHostPort(h); err == nil {
			h = host
		}
		if h == name || strings.HasSuffix(h, "."+name) {
			return true
		}
	}
	return false
}

// probeDumpDOM 用设计预览同款参数跑一次 --dump-dom，extra 追加在 URL 之前。
func probeDumpDOM(t *testing.T, bin, url string, extra ...string) string {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append(append([]string{"--virtual-time-budget=5000", "--dump-dom"}, extra...), url)
	cmd := exec.CommandContext(ctx, bin, probeChromiumArgs(dir, args...)...)
	cmd.Env = probeEnv(dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		if len(lines) > 20 {
			lines = lines[len(lines)-20:]
		}
		t.Fatalf("dump-dom %s：%v\nstdout：%s\nstderr 末尾：\n%s", url, err, out, strings.Join(lines, "\n"))
	}
	return string(out)
}

func probeUDP(t *testing.T, ip string) (*net.UDPConn, func() int) {
	t.Helper()
	pc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip)})
	require.NoError(t, err)
	t.Cleanup(func() { pc.Close() })
	var mu sync.Mutex
	n := 0
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := pc.ReadFromUDP(buf); err != nil {
				return
			}
			mu.Lock()
			n++
			mu.Unlock()
		}
	}()
	return pc, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	require.NoError(t, err)
	return u
}

func probeExternalIP() string {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return n.IP.String()
			}
		}
	}
	return ""
}

func TestBrowserProxyChromiumProbe(t *testing.T) {
	if os.Getenv("ORYN_M36_CHROMIUM") != "1" {
		t.Skip("设置 ORYN_M36_CHROMIUM=1 并装好 images/orb/chromium-policy.json 后运行")
	}
	// 对照模式（ORYN_M36_CONTROL=1）：装的策略只把 QuicAllowed 改成 true、WebRtcIPHandling 改成 default，
	// 其余键与正式策略相同；用来证明同一环境下解除这两项限制就会出现 UDP，正式模式的「0 个 UDP 包」才有意义。
	control := os.Getenv("ORYN_M36_CONTROL") == "1"
	wantPath := os.Getenv("ORYN_M36_POLICY")
	if wantPath == "" {
		wantPath = filepath.Join("..", "..", "images", "orb", "chromium-policy.json")
	}
	want, err := os.ReadFile(wantPath)
	require.NoError(t, err)
	got, err := os.ReadFile(probePolicyPath)
	if err != nil {
		t.Skipf("读不到 %s：%v", probePolicyPath, err)
	}
	if control {
		var w, g map[string]any
		require.NoError(t, json.Unmarshal(want, &w))
		require.NoError(t, json.Unmarshal(got, &g))
		w["QuicAllowed"], w["WebRtcIPHandling"] = true, "default"
		if !reflect.DeepEqual(w, g) {
			t.Skipf("对照模式要求 %s 只在 QuicAllowed / WebRtcIPHandling 两项上与 %s 不同", probePolicyPath, wantPath)
		}
	} else if !bytes.Equal(got, want) {
		t.Skipf("%s 与 %s 不一致", probePolicyPath, wantPath)
	}
	// 包内测试把假的 chromium 放在 PATH 最前面（deskbin），这里必须用真实二进制。
	bin := os.Getenv("ORYN_M36_CHROMIUM_BIN")
	if bin == "" {
		bin = "/usr/bin/chromium"
	}
	_, err = os.Stat(bin)
	require.NoError(t, err)

	origin := &probeOriginServer{reports: map[string][]byte{}, notify: make(chan string, 16)}
	h := origin.handler()
	plain := httptest.NewServer(h)
	t.Cleanup(plain.Close)
	tlsSrv := httptest.NewTLSServer(h)
	t.Cleanup(tlsSrv.Close)
	plainAddr := strings.TrimPrefix(plain.URL, "http://")
	tlsAddr := strings.TrimPrefix(tlsSrv.URL, "https://")

	browser := &probeBrowser{}
	_, rec := probeForwarder(t, browser, func(hostport string) string {
		if strings.HasSuffix(hostport, ":443") {
			return tlsAddr
		}
		return plainAddr
	})

	// 第 4、5 项（QUIC、WebRTC）：正式模式断言 0 个 UDP 包，对照模式断言有 UDP 包。
	extIP := probeExternalIP()
	require.NotEmpty(t, extIP, "WebRTC 检查需要一块非回环网卡")
	stunConn, udpCount := probeUDP(t, extIP)
	stun := stunConn.LocalAddr().String()
	quicConn, quicCount := probeUDP(t, "127.0.0.1")
	quicOrigin := "127.0.0.1:" + strconv.Itoa(quicConn.LocalAddr().(*net.UDPAddr).Port)
	// 回环源站不经代理；--origin-to-force-quic-on 让 Chromium 不等 Alt-Svc 直接发 QUIC，QuicAllowed=false 应当压过它。
	// 源站必须写 IP：localhost 会先解析到 ::1，发不到 127.0.0.1 上的监听，放开 QUIC 也收不到包。
	probeDumpDOM(t, bin, "https://"+quicOrigin+"/", "--origin-to-force-quic-on="+quicOrigin)
	t.Logf("QUIC 端口收到 UDP 包：%d", quicCount())
	if control {
		pgid, stop := probeStart(t, bin, "http://m36.test/page?stun="+stun)
		browser.set(pgid)
		report := origin.wait(t, "main", 90*time.Second)
		stop(false)
		t.Logf("对照：主页面报告 %s；STUN 端口收到 UDP 包 %d", report, udpCount())
		assert.Contains(t, string(report), `"ice":"started"`, "对照：ICE 正常启动")
		assert.NotContains(t, string(report), `"candidates":[]`, "对照：收集到 ICE 候选")
		assert.Positive(t, udpCount(), "对照：解除 WebRtcIPHandling 限制后 STUN 端口收到 UDP 包")
		assert.Positive(t, quicCount(), "对照：解除 QuicAllowed 限制后强制 QUIC 的端口收到 UDP 包")
		return
	}
	assert.Zero(t, quicCount(), "4. QuicAllowed=false：强制 QUIC 的端口收到 0 个 UDP 包")

	// 第 8 项：设计预览同款 headless 参数也走策略里的代理（m36.test 只有经代理才能解析）。
	rec.reset()
	dom := probeDumpDOM(t, bin, "http://m36.test/echo")
	_, _, _, abs, _ := rec.counts()
	assert.Contains(t, dom, "ok", "8. 设计预览参数的 Chromium 经代理取到 m36.test")
	assert.Contains(t, abs, "http://m36.test/echo", "8. 请求以 absolute-form 到达代理")

	// 主页面：1–3、5、7、9。第 1 项的 DNS 检查靠 NetLog：浏览器必须正常退出才会写出完整文件。
	rec.reset()
	// ORYN_M36_NETLOG_DIR 指定时把 NetLog 留在该目录，便于事后排查。
	netLogDir := os.Getenv("ORYN_M36_NETLOG_DIR")
	if netLogDir == "" {
		netLogDir = t.TempDir()
	}
	netLog := filepath.Join(netLogDir, "main-netlog.json")
	pgid, stopMain := probeStart(t, bin, "http://m36.test/page?stun="+stun, "--log-net-log="+netLog)
	browser.set(pgid)
	main := origin.wait(t, "main", 90*time.Second)
	stopMain(true)
	jobs, localReqs := probeNetLogResolves(t, netLog)
	t.Logf("NetLog：解析 Job（会查网络）%v；只查缓存与 hosts 的本地请求 %d 种主机", jobs, len(localReqs))
	origins, peak, connects, abs, p99 := rec.counts()
	t.Logf("主页面报告：%s", main)
	t.Logf("CONNECT：%v", connects)
	t.Logf("代理上同时在线连接峰值：%d", peak)
	t.Logf("归属 %v，桌面连接单次查找 p99 %s", origins, p99)
	rec.mu.Lock()
	t.Logf("非桌面连接（全量扫描）：%v", rec.slow)
	t.Logf("桌面连接查找耗时（按发生顺序）：%v", rec.lookups)
	rec.mu.Unlock()

	assert.Contains(t, string(main), `"https":"ok"`, "1. https 经 CONNECT 拿到响应")
	assert.Contains(t, connects, "m36.test:443", "1. 代理收到的是主机名而不是 IP")
	assert.False(t, probeResolved(jobs, "m36.test"), "1. NetLog 里没有针对 m36.test 及其子域的解析 Job（Chromium 没在本地查 DNS）")
	assert.Contains(t, abs, "http://m36.test/page?stun="+stun, "2. http 走 absolute-form")
	assert.Contains(t, string(main), `"ws":"open"`, "3. ws 打开")
	assert.Contains(t, string(main), `"wss":"open"`, "3. wss 打开")
	assert.Contains(t, connects, "m36.test:80", "3. ws 走 CONNECT")
	assert.Contains(t, string(main), `"ice":"started"`, "5. ICE 正常启动（不是抛错后空跑）")
	assert.NotContains(t, string(main), "srflx", "5. 没有 srflx 候选")
	assert.NotContains(t, string(main), extIP, "5. 没有带本机地址的 host 候选")
	assert.Zero(t, udpCount(), "5. STUN 监听收到 0 个 UDP 包")
	assert.Contains(t, string(main), `"polls":60`, "7. 60 个长轮询全部完成")
	assert.Greater(t, peak, 32, "7. MaxConnectionsPerProxy 生效，同时在线连接超过 32")
	assert.Zero(t, origins[originOther], "9. 桌面浏览器的连接没有一条被判成 other")
	assert.Greater(t, origins[originDesktop], 0, "9. 至少有连接被归到桌面浏览器")
	assert.Less(t, p99, 2*time.Millisecond, "9. 单次归属查找 p99 < 2ms")

	// 第 6 项：127.0.0.1 与 localhost 不经代理。
	rec.reset()
	_, port, _ := net.SplitHostPort(plainAddr)
	assert.Contains(t, probeDumpDOM(t, bin, "http://127.0.0.1:"+port+"/direct"), "direct")
	// 第 1 项 NetLog 检查的阳性对照：不带点的主机名命中旁路规则 <local> 而直连，Chromium 必须在本地解析它，
	// 同样采集方式的 NetLog 里应当出现针对它的解析 Job，证明「没有 m36.test 的 Job」不是采集或解析漏掉了。
	directLog := filepath.Join(t.TempDir(), "direct-netlog.json")
	probeDumpDOM(t, bin, "http://m36probe:"+port+"/", "--log-net-log="+directLog)
	directJobs, _ := probeNetLogResolves(t, directLog)
	t.Logf("对照 NetLog（直连 m36probe）：解析 Job %v", directJobs)
	assert.True(t, probeResolved(directJobs, "m36probe"), "1. 对照：直连的 m36probe 在 NetLog 里有解析 Job")
	assert.Contains(t, probeDumpDOM(t, bin, "http://localhost:"+port+"/direct"), "direct")
	_, _, connects, abs, _ = rec.counts()
	// Chromium 自己的后台请求（google 时间同步等）照常经代理，只检查回环目标。
	for _, s := range append(connects, abs...) {
		assert.NotContains(t, s, "127.0.0.1", "6. 回环地址不经代理")
		assert.NotContains(t, s, "localhost", "6. localhost 不经代理")
	}
	origin.mu.Lock()
	assert.Contains(t, origin.direct, "127.0.0.1:"+port, "6. 源站直接收到 127.0.0.1 请求")
	assert.Contains(t, origin.direct, "localhost:"+port, "6. 源站直接收到 localhost 请求")
	origin.mu.Unlock()

	// 第 9 项 (c)：桌面以外的进程经代理 → other。
	rec.reset()
	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, "http://"+probeProxyAddr))}, Timeout: 10 * time.Second}
	resp, err := cl.Get("http://m36.test/echo")
	require.NoError(t, err)
	resp.Body.Close()
	origins, _, _, _, _ = rec.counts()
	assert.Equal(t, 1, origins[originOther], "9c. 测试进程自己的连接被确认为 other")

	// 第 9 项 (a)：浏览器重启。旧浏览器退出后立刻拉起新的，重启窗口内不能有连接被判成 other。
	rec.reset()
	pgA, stopA := probeStart(t, bin, "http://m36.test/loop")
	browser.set(pgA)
	time.Sleep(3 * time.Second)
	stopA(false)
	browser.exited()
	pgB, stopB := probeStart(t, bin, "http://m36.test/loop")
	browser.set(pgB)
	time.Sleep(3 * time.Second)
	stopB(false)
	browser.exited()
	origins, _, _, _, _ = rec.counts()
	t.Logf("重启：归属 %v", origins)
	assert.Zero(t, origins[originOther], "9a. 重启窗口内没有连接被判成 other")
	assert.Greater(t, origins[originDesktop], 0, "9a. 重启前后都有桌面连接")

	// 第 9 项 (b)：/proc 不可读 → unknown。
	locked := t.TempDir()
	require.NoError(t, os.Chmod(locked, 0))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000}
	root := locked
	if os.Geteuid() == 0 {
		t.Log("9b. 以 root 运行，权限 000 拦不住读取，改用不存在的目录")
		root = filepath.Join(locked, "missing")
	}
	assert.Equal(t, originUnknown, newConnAttributor(root, net.IPv4(127, 0, 0, 1), probeProxyPort, browser.info).attributeConn(remote),
		"9b. /proc 不可读时归属为 unknown")

	// 第 10 项：Playwright 自带的 Chromium。
	if ms, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".cache", "ms-playwright", "chromium-*")); len(ms) > 0 {
		t.Logf("10. 发现 Playwright Chromium：%v（需另行检查是否读取 /etc/chromium/policies）", ms)
	} else {
		t.Log("10. 本机没有 Playwright 自带的 Chromium")
	}
}
