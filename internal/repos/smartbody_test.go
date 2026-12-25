package repos

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 解压器把请求体整个读完之后，git 还要跑很久：读请求体的期限不能留在连接上，否则到点会取消请求、把传到一半的拉取掐断。
func TestSmartHTTPOutlivesStdinIdle(t *testing.T) {
	s := newSmartServer(t, nil)
	s.env.svc.gitBin = fakeGit(t, "cat >/dev/null\nfor i in 1 2 3 4 5 6 7 8; do echo $i; sleep 0.1; done\necho end\n")
	s.env.svc.xfer = xferTimes{stdin: 200 * time.Millisecond}
	hdr := map[string]string{"Content-Type": "application/x-git-upload-pack-request"}
	for name, body := range map[string][]byte{"没压缩": []byte("0000"), "空的": nil, "压缩过": gzipped(t, []byte("0000"))} {
		if name == "压缩过" {
			hdr["Content-Encoding"] = "gzip"
		} else {
			delete(hdr, "Content-Encoding")
		}
		resp, out := smartDo(t, http.MethodPost, s.owner()+"/git-upload-pack", hdr, body)
		assert.Equal(t, http.StatusOK, resp.StatusCode, name)
		assert.Equal(t, "1\n2\n3\n4\n5\n6\n7\n8\nend\n", out, name)
	}
}

// git 不等请求体收完就成功退出：打断还在读的那一侧会取消请求，但不能把 git 的成功算成失败。
func TestSmartHTTPGitExitsBeforeBody(t *testing.T) {
	s := newSmartServer(t, nil)
	s.env.svc.gitBin = fakeGit(t, "head -c 4 >/dev/null\n")
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "POST /owner/r.git/git-upload-pack HTTP/1.1\r\nHost: x\r\n"+
		"Content-Type: application/x-git-upload-pack-request\r\nContent-Length: %d\r\n\r\n0000", 1<<20)
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// heldReader 第二次读时先停住：连接上的请求体已经读完，读协程还没来得及看到结尾。
type heldReader struct {
	src     io.Reader
	n       int
	release chan struct{}
}

func (h *heldReader) Read(b []byte) (int, error) {
	if h.n++; h.n == 2 {
		<-h.release
	}
	return h.src.Read(b)
}

// git 刚好在读协程看到请求体结尾之前成功退出：收尾不能把请求取消掉。
func TestStdinPumpCloseKeepsRequest(t *testing.T) {
	got := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := &clientBody{src: r.Body, rc: http.NewResponseController(w), idle: time.Minute}
		zr, err := gzip.NewReader(body)
		if err != nil {
			got <- err
			return
		}
		held := &heldReader{src: zr, release: make(chan struct{})}
		p := startStdinPump(held, body, newProgress())
		_, _ = io.ReadFull(p, make([]byte, 4))
		time.AfterFunc(300*time.Millisecond, func() { close(held.release) })
		p.stop()
		time.Sleep(50 * time.Millisecond)
		got <- r.Context().Err()
	}))
	defer srv.Close()
	resp, err := http.Post(srv.URL, "", bytes.NewReader(gzipped(t, []byte("0000"))))
	require.NoError(t, err)
	resp.Body.Close()
	assert.NoError(t, <-got)
}

// 发到一半停住的请求体仍有期限：到点就放掉 git 与名额，不会一直占着。
func TestSmartHTTPStalledBodyReleased(t *testing.T) {
	for _, enc := range []string{"", "Content-Encoding: gzip\r\n"} {
		s := newSmartServer(t, nil)
		s.env.svc.gitBin = fakeGit(t, "cat >/dev/null\n")
		s.env.svc.xfer = xferTimes{stdin: 200 * time.Millisecond, idle: time.Hour, total: time.Hour}
		conn, err := net.Dial("tcp", s.Listener.Addr().String())
		require.NoError(t, err)
		defer conn.Close()
		sent := "0000"
		if enc != "" {
			sent = string(gzipped(t, []byte("0000"))[:5])
		}
		_, err = fmt.Fprintf(conn, "POST /owner/r.git/git-upload-pack HTTP/1.1\r\nHost: x\r\n%s"+
			"Content-Type: application/x-git-upload-pack-request\r\nContent-Length: %d\r\n\r\n%s", enc, 1<<20, sent)
		require.NoError(t, err)
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Fatal("停住的请求体一直占着请求")
		}
	}
}

// 同一条连接上的下一个请求不受上一个的期限影响。
func TestSmartHTTPKeepAliveAfterGzip(t *testing.T) {
	s := newSmartServer(t, nil)
	s.env.svc.gitBin = fakeGit(t, "cat >/dev/null\nsleep 0.4\necho ok\n")
	s.env.svc.xfer = xferTimes{stdin: 150 * time.Millisecond}
	conn, err := net.Dial("tcp", s.Listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(20*time.Second)))
	br := bufio.NewReader(conn)
	body := gzipped(t, []byte("0000"))
	for i := range 2 {
		_, err = fmt.Fprintf(conn, "POST /owner/r.git/git-upload-pack HTTP/1.1\r\nHost: x\r\nContent-Encoding: gzip\r\n"+
			"Content-Type: application/x-git-upload-pack-request\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		require.NoError(t, err)
		resp, err := http.ReadResponse(br, nil)
		require.NoError(t, err)
		out, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, resp.StatusCode, i)
		assert.Equal(t, "ok\n", string(out), i)
		time.Sleep(300 * time.Millisecond) // 空闲比期限长
	}
}
