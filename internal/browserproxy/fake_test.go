package browserproxy

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeUpstream 是测试用的上游代理：不管目标是什么，隧道一律接到 backend（回显服务）；记录收到的目标。
type fakeUpstream struct {
	t        *testing.T
	ln       net.Listener
	backend  string
	user     string // 非空时要求这组凭据
	pass     string
	refuseTo string // 目标主机等于它时拒绝（HTTP 403 / SOCKS 回复码 5）

	mu      sync.Mutex
	targets []string
}

func (f *fakeUpstream) addr() (string, int) {
	a := f.ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

func (f *fakeUpstream) record(target string) {
	f.mu.Lock()
	f.targets = append(f.targets, target)
	f.mu.Unlock()
}

func (f *fakeUpstream) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.targets...)
}

func (f *fakeUpstream) serve(handle func(net.Conn)) {
	f.t.Cleanup(func() { _ = f.ln.Close() })
	go func() {
		for {
			c, err := f.ln.Accept()
			if err != nil {
				return
			}
			go handle(c)
		}
	}()
}

// pipeTo 把 c 接到 backend 双向转发（先发 r 里已预读的字节）。
func (f *fakeUpstream) pipeTo(c net.Conn, r io.Reader) {
	up, err := net.Dial("tcp", f.backend)
	if err != nil {
		_ = c.Close()
		return
	}
	go func() { _, _ = io.Copy(up, r); _ = up.Close() }()
	_, _ = io.Copy(c, up)
	_ = c.Close()
}

// newHTTPUpstream 起一个 HTTP CONNECT 代理；tlsCfg 非 nil 时是 https 代理。
func newHTTPUpstream(t *testing.T, backend string, tlsCfg *tls.Config, user, pass string) *fakeUpstream {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	if tlsCfg != nil {
		ln = tls.NewListener(ln, tlsCfg)
	}
	f := &fakeUpstream{t: t, ln: ln, backend: backend, user: user, pass: pass, refuseTo: "refused.test"}
	f.serve(func(c net.Conn) {
		br := bufio.NewReader(c)
		req, err := http.ReadRequest(br)
		if err != nil || req.Method != http.MethodConnect {
			_ = c.Close()
			return
		}
		f.record(req.Host)
		want := ""
		if f.user != "" {
			want = "Basic " + base64.StdEncoding.EncodeToString([]byte(f.user+":"+f.pass))
		}
		switch host, _, _ := net.SplitHostPort(req.Host); {
		case req.Header.Get("Proxy-Authorization") != want:
			_, _ = io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"x\"\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		case host == f.refuseTo:
			_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		default:
			_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
			f.pipeTo(c, br)
		}
	})
	return f
}

// newSOCKSUpstream 起一个 SOCKS5 代理（RFC 1928/1929）；只接受域名形式的目标（socks5h）。
func newSOCKSUpstream(t *testing.T, backend, user, pass string) *fakeUpstream {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	f := &fakeUpstream{t: t, ln: ln, backend: backend, user: user, pass: pass, refuseTo: "refused.test"}
	f.serve(func(c net.Conn) {
		br := bufio.NewReader(c)
		fail := func() { _ = c.Close() }
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 5 {
			fail()
			return
		}
		methods := make([]byte, hdr[1])
		if _, err := io.ReadFull(br, methods); err != nil {
			fail()
			return
		}
		want := byte(0)
		if f.user != "" {
			want = 2
		}
		offered := false
		for _, m := range methods {
			offered = offered || m == want
		}
		if !offered {
			_, _ = c.Write([]byte{5, 0xff})
			fail()
			return
		}
		_, _ = c.Write([]byte{5, want})
		if want == 2 {
			b := make([]byte, 2)
			if _, err := io.ReadFull(br, b); err != nil {
				fail()
				return
			}
			u := make([]byte, b[1])
			_, _ = io.ReadFull(br, u)
			pl := make([]byte, 1)
			_, _ = io.ReadFull(br, pl)
			p := make([]byte, pl[0])
			_, _ = io.ReadFull(br, p)
			if string(u) != f.user || string(p) != f.pass {
				_, _ = c.Write([]byte{1, 1})
				fail()
				return
			}
			_, _ = c.Write([]byte{1, 0})
		}
		req := make([]byte, 4)
		if _, err := io.ReadFull(br, req); err != nil || req[1] != 1 || req[3] != 3 {
			fail()
			return
		}
		l := make([]byte, 1)
		_, _ = io.ReadFull(br, l)
		host := make([]byte, l[0])
		_, _ = io.ReadFull(br, host)
		pb := make([]byte, 2)
		_, _ = io.ReadFull(br, pb)
		f.record(net.JoinHostPort(string(host), strconv.Itoa(int(binary.BigEndian.Uint16(pb)))))
		if string(host) == f.refuseTo {
			_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
			fail()
			return
		}
		_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
		f.pipeTo(c, br)
	})
	return f
}

// newEcho 起回显服务（TLS，证书对 example.com 与 127.0.0.1 有效）：正文取 *body。
func newEcho(t *testing.T, body *string) *httptest.Server {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, *body)
	}))
	t.Cleanup(srv.Close)
	return srv
}
