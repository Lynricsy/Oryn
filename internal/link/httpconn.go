package link

import (
	"errors"
	"io"
	"net"
	"sync/atomic"
	"time"
)

// ErrPeerAbandoned 表示 HTTP 服务端连接的对端已关闭流（放弃了这次请求），之后的写一律失败。
var ErrPeerAbandoned = errors.New("link: peer closed the stream")

// pastDeadline 是让阻塞中的写立即超时的截止时间。
var pastDeadline = time.Unix(1, 0)

// httpServerConn 见 NewHTTPServerConn。
type httpServerConn struct {
	net.Conn
	d    time.Duration
	gone atomic.Bool
}

// NewHTTPServerConn 把承载一次 HTTP/1.1 交换的流（orbd 本机 API 的 fs 流）包成交给 http.Server 的连接：
//
//   - 每次写之前把写截止时间推到 now+writeTimeout（滚动写超时，对端停读时写方向最多挂这么久）；
//   - 读到 EOF（对端 FIN）即视为对端放弃：写截止时间拨到过去，阻塞中的写立即失败，之后的写不再碰流、直接返回
//     ErrPeerAbandoned。
//
// 根因：yamux v0.1.2 没有 RST 接口，控制面的 http.Transport 中途放弃（提前关响应体、ctx 取消）时流的 Close 只发 FIN；
// 服务端若照常写，要等流控窗口写满、写超时到期才失败，处理器（及其单飞锁）一直挂着。控制面的 Transport 在等应答时从不
// 半关闭，所以处理器运行期间读到 EOF（http.Server 的后台读会读到）只可能是放弃；应答写完之后的 EOF 不再有写。
func NewHTTPServerConn(c net.Conn, writeTimeout time.Duration) net.Conn {
	return &httpServerConn{Conn: c, d: writeTimeout}
}

func (c *httpServerConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, io.EOF) {
		// 先置标记再拨截止时间：与 Write 的「先推截止时间再查标记」配对，两边怎么交错，最后生效的都是过去的截止时间
		c.gone.Store(true)
		_ = c.Conn.SetWriteDeadline(pastDeadline)
	}
	return n, err
}

func (c *httpServerConn) Write(p []byte) (int, error) {
	if c.gone.Load() {
		return 0, ErrPeerAbandoned
	}
	_ = c.Conn.SetWriteDeadline(time.Now().Add(c.d))
	if c.gone.Load() {
		_ = c.Conn.SetWriteDeadline(pastDeadline)
		return 0, ErrPeerAbandoned
	}
	n, err := c.Conn.Write(p)
	if err != nil && c.gone.Load() {
		err = ErrPeerAbandoned
	}
	return n, err
}
