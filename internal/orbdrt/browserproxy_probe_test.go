package orbdrt

// M36 S1：Chromium 在「固定代理 + 本地转发器」受管策略下的行为探针（plan-m36 S1）。
// 只在 ORYN_M36_CHROMIUM=1、且 /etc/chromium/policies/managed/oryn.json 与 images/orb/chromium-policy.json
// 逐字节相同时运行；会占用 127.0.0.1:7824。策略对本机所有 Chromium 生效（含桌面 Chromium），
// 所以应在一次性环境（沙箱）里跑，跑完恢复原策略。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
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
)

const (
	probePolicyPath = "/etc/chromium/policies/managed/oryn.json"
	probeProxyAddr  = "127.0.0.1:7824"
	probeProxyPort  = 7824
)

// probeOrigin 是连接来源归属的三态（plan-m36 第 3 节 attributeConn）。
type probeOrigin string

const (
	originDesktop probeOrigin = "desktop"
	originOther   probeOrigin = "other"
	originUnknown probeOrigin = "unknown"
)

// probeBrowser 模拟 orbd 对桌面浏览器的认知：当前进程组号、最近一次退出的时刻、进程组成员缓存（2s）。
type probeBrowser struct {
	mu        sync.Mutex
	pgid      int
	exitedAt  time.Time
	members   []int
	membersAt time.Time

	sockMu sync.Mutex          // 串行化重扫：并发查找排队等同一次扫描，扫完大多直接命中
	socks  map[string]struct{} // 桌面进程组持有的 socket inode
}

// holds 报告桌面浏览器进程组是否持有 socket:[inode]：先查索引，未命中时重扫进程组成员的 fd 重建索引再查一次。
func (b *probeBrowser) holds(procRoot, inode string) bool {
	b.sockMu.Lock()
	defer b.sockMu.Unlock()
	if _, ok := b.socks[inode]; ok {
		return true
	}
	// 先用缓存的成员列表重建；仍未命中再刷新成员列表（新起的子进程）重建一次。
	for _, refresh := range []bool{false, true} {
		socks := map[string]struct{}{}
		for _, pid := range b.groupMembers(procRoot, refresh) {
			fdDir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
			fds, err := os.ReadDir(fdDir)
			if err != nil {
				continue
			}
			for _, fd := range fds {
				l, _ := os.Readlink(filepath.Join(fdDir, fd.Name()))
				if s, ok := strings.CutPrefix(l, "socket:["); ok {
					socks[strings.TrimSuffix(s, "]")] = struct{}{}
				}
			}
		}
		b.socks = socks
		if _, ok := socks[inode]; ok {
			return true
		}
	}
	return false
}

func (b *probeBrowser) set(pgid int) {
	b.mu.Lock()
	b.pgid, b.members = pgid, nil
	b.mu.Unlock()
	b.sockMu.Lock()
	b.socks = nil
	b.sockMu.Unlock()
}

func (b *probeBrowser) exited() {
	b.mu.Lock()
	b.exitedAt = time.Now()
	b.mu.Unlock()
}

func (b *probeBrowser) snapshot() (int, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pgid, b.exitedAt
}

// groupMembers 返回桌面浏览器进程组的成员；缓存 2s，refresh 时重扫。
func (b *probeBrowser) groupMembers(procRoot string, refresh bool) []int {
	b.mu.Lock()
	pgid, cached, fresh := b.pgid, b.members, time.Since(b.membersAt) < 2*time.Second
	b.mu.Unlock()
	if pgid == 0 {
		return nil
	}
	if !refresh && fresh && cached != nil {
		return cached
	}
	ms := probeScanGroup(procRoot, pgid)
	b.mu.Lock()
	if b.pgid == pgid {
		b.members, b.membersAt = ms, time.Now()
	}
	b.mu.Unlock()
	return ms
}

// probeScanGroup 返回进程组里持有网络连接的进程：Chromium 的连接都由网络服务进程
// （--utility-sub-type=network.mojom.NetworkService）发起，找到它就只返回它；找不到时返回全部成员。
func probeScanGroup(procRoot string, pgid int) []int {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	var all, network []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if pg, err := probePgrp(procRoot, pid); err != nil || pg != pgid {
			continue
		}
		all = append(all, pid)
		if cl, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "cmdline")); err == nil &&
			bytes.Contains(cl, []byte("--utility-sub-type=network.mojom.NetworkService")) {
			network = append(network, pid)
		}
	}
	if len(network) > 0 {
		return network
	}
	return all
}

// probeConnInode 在 procRoot/net/tcp{,6} 里找本端端口为 port、对端端口为代理端口的 socket inode。
func probeConnInode(procRoot string, port int) (string, error) {
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		b, err := os.ReadFile(filepath.Join(procRoot, f))
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			fs := strings.Fields(line)
			if len(fs) < 10 {
				continue
			}
			if hexPort(fs[1]) == port && hexPort(fs[2]) == probeProxyPort {
				return fs[9], nil
			}
		}
	}
	return "", nil
}

func hexPort(addr string) int {
	i := strings.LastIndexByte(addr, ':')
	if i < 0 {
		return -1
	}
	v, err := strconv.ParseInt(addr[i+1:], 16, 32)
	if err != nil {
		return -1
	}
	return int(v)
}

// probeHolder 找持有 socket:[inode] 的进程，返回它的进程组号；找不到返回 0。
func probeHolder(procRoot, inode string) (pgrp int, err error) {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return 0, err
	}
	want := "socket:[" + inode + "]"
	for _, e := range ents {
		pid, perr := strconv.Atoi(e.Name())
		if perr != nil {
			continue
		}
		fdDir := filepath.Join(procRoot, e.Name(), "fd")
		fds, ferr := os.ReadDir(fdDir)
		if ferr != nil {
			continue
		}
		for _, fd := range fds {
			if l, _ := os.Readlink(filepath.Join(fdDir, fd.Name())); l == want {
				return probePgrp(procRoot, pid)
			}
		}
	}
	return 0, nil
}

func probePgrp(procRoot string, pid int) (int, error) {
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, fmt.Errorf("bad stat")
	}
	fs := strings.Fields(s[i+1:]) // state ppid pgrp …
	if len(fs) < 3 {
		return 0, fmt.Errorf("bad stat")
	}
	return strconv.Atoi(fs[2])
}

// probeDiagInode 用 NETLINK_SOCK_DIAG 按四元组精确查询 127.0.0.1:port → 代理端口这条 TCP 连接的客户端 socket inode，
// 不读 /proc/net/tcp 全表。查不到返回空串。
func probeDiagInode(remote *net.TCPAddr) (string, error) {
	const (
		netlinkSockDiag  = 4
		sockDiagByFamily = 20
		nlmsgError       = 2
	)
	src := remote.IP.To4()
	if src == nil {
		return "", fmt.Errorf("只处理 IPv4")
	}
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, netlinkSockDiag)
	if err != nil {
		return "", err
	}
	defer syscall.Close(fd)
	// nlmsghdr(16) + inet_diag_req_v2(56)
	req := make([]byte, 16+56)
	binary.LittleEndian.PutUint32(req[0:], uint32(len(req)))
	binary.LittleEndian.PutUint16(req[4:], sockDiagByFamily)
	binary.LittleEndian.PutUint16(req[6:], syscall.NLM_F_REQUEST)
	b := req[16:]
	b[0], b[1] = syscall.AF_INET, syscall.IPPROTO_TCP
	binary.LittleEndian.PutUint32(b[4:], 0xffffffff) // 所有状态
	id := b[8:]                                      // inet_diag_sockid
	binary.BigEndian.PutUint16(id[0:], uint16(remote.Port))
	binary.BigEndian.PutUint16(id[2:], probeProxyPort)
	copy(id[4:8], src)
	copy(id[20:24], net.IPv4(127, 0, 0, 1).To4())
	binary.LittleEndian.PutUint32(id[40:], 0xffffffff) // INET_DIAG_NOCOOKIE
	binary.LittleEndian.PutUint32(id[44:], 0xffffffff)
	if err := syscall.Sendto(fd, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return "", err
	}
	buf := make([]byte, 8192)
	n, _, err := syscall.Recvfrom(fd, buf, 0)
	if err != nil {
		return "", err
	}
	if n < 16 {
		return "", fmt.Errorf("sock_diag 应答过短")
	}
	switch binary.LittleEndian.Uint16(buf[4:]) {
	case nlmsgError:
		if n >= 20 && int32(binary.LittleEndian.Uint32(buf[16:])) == -int32(syscall.ENOENT) {
			return "", nil
		}
		return "", fmt.Errorf("sock_diag 错误应答")
	case sockDiagByFamily:
		// inet_diag_msg：family state timer retrans(4) + id(48) + expires rqueue wqueue uid(16) + inode
		if n < 16+72 {
			return "", fmt.Errorf("sock_diag 应答过短")
		}
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(buf[16+68:])), 10), nil
	}
	return "", fmt.Errorf("sock_diag 意外应答")
}

// probeClassify 是 attributeConn 的探针版：先在进程组成员（缓存，未命中刷新一次）里找持有者，找不到再全量扫描
// 以确认是别的进程。raw 是不考虑重启窗口的判定，final 套上「退出后 5s 内的 other 一律 unknown」。
func probeClassify(procRoot string, b *probeBrowser, remote *net.TCPAddr) (raw, final probeOrigin) {
	_, exitedAt := b.snapshot()
	raw = func() probeOrigin {
		inode, err := probeDiagInode(remote)
		if err != nil {
			// sock_diag 不可用时退回 /proc/net/tcp（慢：每次读全表）。
			inode, err = probeConnInode(procRoot, remote.Port)
		}
		if err != nil || inode == "" {
			return originUnknown
		}
		if b.holds(procRoot, inode) {
			return originDesktop
		}
		pg, err := probeHolder(procRoot, inode)
		pgid, _ := b.snapshot()
		switch {
		case err != nil || pg == 0:
			return originUnknown
		case pgid != 0 && pg == pgid:
			return originDesktop
		default:
			return originOther
		}
	}()
	final = raw
	if raw == originOther && !exitedAt.IsZero() && time.Since(exitedAt) < 5*time.Second {
		final = originUnknown
	}
	return raw, final
}

// probeProxy 是记录型代理：CONNECT 与 absolute-form 都按 route 转到本地源站。
type probeProxy struct {
	ln       net.Listener
	route    func(hostport string) string
	procRoot string
	browser  *probeBrowser
	tr       *http.Transport

	mu        sync.Mutex
	connects  []string
	absolutes []string
	raw       map[probeOrigin]int
	final     map[probeOrigin]int
	lookups   []time.Duration // 归到桌面的连接的查找耗时（热路径）
	slow      []string        // 其余连接的归属与耗时（要全量扫描，单独记录）
	active    int
	peak      int
}

func (p *probeProxy) reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.connects, p.absolutes = nil, nil
	p.raw, p.final = map[probeOrigin]int{}, map[probeOrigin]int{}
	p.lookups, p.slow = nil, nil
	p.peak = p.active
}

func (p *probeProxy) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handle(c)
	}
}

func (p *probeProxy) handle(c net.Conn) {
	defer c.Close()
	start := time.Now()
	raw, final := probeClassify(p.procRoot, p.browser, c.RemoteAddr().(*net.TCPAddr))
	took := time.Since(start)
	p.mu.Lock()
	p.raw[raw]++
	p.final[final]++
	if raw == originDesktop {
		p.lookups = append(p.lookups, took)
	} else {
		p.slow = append(p.slow, fmt.Sprintf("%s:%s", raw, took.Round(time.Microsecond)))
	}
	p.active++
	if p.active > p.peak {
		p.peak = p.active
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
	}()
	br := bufio.NewReader(c)
	for {
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		if req.Method == http.MethodConnect {
			p.mu.Lock()
			p.connects = append(p.connects, req.Host)
			p.mu.Unlock()
			up, err := net.DialTimeout("tcp", p.route(req.Host), 5*time.Second)
			if err != nil {
				_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
				return
			}
			defer up.Close()
			_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			go func() {
				_, _ = io.Copy(up, br)
				_ = up.(*net.TCPConn).CloseWrite()
			}()
			_, _ = io.Copy(c, up)
			return
		}
		p.mu.Lock()
		p.absolutes = append(p.absolutes, req.URL.String())
		p.mu.Unlock()
		host := req.Host
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(host, "80")
		}
		out := req.Clone(context.Background())
		out.RequestURI = ""
		out.URL.Scheme, out.URL.Host, out.Host = "http", p.route(host), req.Host
		out.Header.Del("Proxy-Connection")
		resp, err := p.tr.RoundTrip(out)
		if err != nil {
			_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			return
		}
		err = resp.Write(c)
		resp.Body.Close()
		if err != nil {
			return
		}
	}
}

func (p *probeProxy) counts() (raw, final map[probeOrigin]int, peak int, connects, absolutes []string, p99 time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	raw, final = map[probeOrigin]int{}, map[probeOrigin]int{}
	for k, v := range p.raw {
		raw[k] = v
	}
	for k, v := range p.final {
		final[k] = v
	}
	l := append([]time.Duration(nil), p.lookups...)
	sort.Slice(l, func(i, j int) bool { return l[i] < l[j] })
	if len(l) > 0 {
		p99 = l[(len(l)*99)/100]
	}
	return raw, final, p.peak, append([]string(nil), p.connects...), append([]string(nil), p.absolutes...), p99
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

	ln, err := net.Listen("tcp", probeProxyAddr)
	require.NoError(t, err, "127.0.0.1:7824 被占用")
	browser := &probeBrowser{}
	proxy := &probeProxy{
		ln:       ln,
		procRoot: "/proc",
		browser:  browser,
		tr:       &http.Transport{MaxIdleConnsPerHost: 100},
		route: func(hostport string) string {
			if strings.HasSuffix(hostport, ":443") {
				return tlsAddr
			}
			return plainAddr
		},
	}
	proxy.reset()
	t.Cleanup(func() { ln.Close() })
	go proxy.serve()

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
	proxy.reset()
	dom := probeDumpDOM(t, bin, "http://m36.test/echo")
	_, _, _, _, abs, _ := proxy.counts()
	assert.Contains(t, dom, "ok", "8. 设计预览参数的 Chromium 经代理取到 m36.test")
	assert.Contains(t, abs, "http://m36.test/echo", "8. 请求以 absolute-form 到达代理")

	// 主页面：1–3、5、7、9。第 1 项的 DNS 检查靠 NetLog：浏览器必须正常退出才会写出完整文件。
	proxy.reset()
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
	raw, final, peak, connects, abs, p99 := proxy.counts()
	t.Logf("主页面报告：%s", main)
	t.Logf("CONNECT：%v", connects)
	t.Logf("代理上同时在线连接峰值：%d", peak)
	t.Logf("归属（未套窗口）%v，（套窗口）%v，桌面连接单次查找 p99 %s", raw, final, p99)
	proxy.mu.Lock()
	t.Logf("非桌面连接（全量扫描）：%v", proxy.slow)
	proxy.mu.Unlock()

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
	assert.Zero(t, final[originOther], "9. 桌面浏览器的连接没有一条被判成 other")
	assert.Greater(t, final[originDesktop], 0, "9. 至少有连接被归到桌面浏览器")
	assert.Less(t, p99, 2*time.Millisecond, "9. 单次归属查找 p99 < 2ms")

	// 第 6 项：127.0.0.1 与 localhost 不经代理。
	proxy.reset()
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
	_, _, _, connects, abs, _ = proxy.counts()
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
	proxy.reset()
	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, "http://"+probeProxyAddr))}, Timeout: 10 * time.Second}
	resp, err := cl.Get("http://m36.test/echo")
	require.NoError(t, err)
	resp.Body.Close()
	_, final, _, _, _, _ = proxy.counts()
	assert.Equal(t, 1, final[originOther], "9c. 测试进程自己的连接被确认为 other")

	// 第 9 项 (a)：浏览器重启。旧浏览器退出后立刻拉起新的，重启窗口内不能有连接被判成 other。
	proxy.reset()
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
	raw, final, _, _, _, _ = proxy.counts()
	t.Logf("重启：归属（未套窗口）%v，（套窗口）%v", raw, final)
	assert.Zero(t, final[originOther], "9a. 重启窗口内没有连接被判成 other")
	assert.Greater(t, final[originDesktop], 0, "9a. 重启前后都有桌面连接")

	// 第 9 项 (b)：/proc 不可读 → unknown。
	locked := t.TempDir()
	require.NoError(t, os.Chmod(locked, 0))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	r1, f1 := probeClassify(locked, browser, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000})
	if os.Geteuid() == 0 {
		t.Log("9b. 以 root 运行，权限 000 拦不住读取，改用不存在的目录")
		r1, f1 = probeClassify(filepath.Join(locked, "missing"), browser, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 40000})
	}
	assert.Equal(t, originUnknown, r1, "9b. /proc 不可读时归属为 unknown")
	assert.Equal(t, originUnknown, f1)

	// 第 10 项：Playwright 自带的 Chromium。
	if ms, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".cache", "ms-playwright", "chromium-*")); len(ms) > 0 {
		t.Logf("10. 发现 Playwright Chromium：%v（需另行检查是否读取 /etc/chromium/policies）", ms)
	} else {
		t.Log("10. 本机没有 Playwright 自带的 Chromium")
	}
}
