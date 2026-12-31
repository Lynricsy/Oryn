// Package acp 是 Agent Client Protocol（v1）的客户端：在一对字节流（agy acp 的 stdout / stdin）上跑换行分隔的
// JSON-RPC 2.0。只依赖标准库。
//
// 并发约定：读循环是一个 goroutine，按到达顺序处理帧。session/update 通知在读循环里同步交给 Handler.Update，
// 因此某个请求的响应送达调用方之前，排在它前面的通知都已处理完（例如 Prompt 返回时本回合的更新都已交付）。
// 对端发来的请求（session/request_permission 等）各在独立 goroutine 里处理，不阻塞读循环。写帧串行化。
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

// MaxFrame 是单帧（不含换行）的字节上限。
const MaxFrame = 32 << 20

var (
	// ErrClosed 表示连接已被本端 Close。
	ErrClosed = errors.New("acp: 连接已关闭")
	// ErrDisconnected 表示对端断开（流结束或读出错）。
	ErrDisconnected = errors.New("acp: 对端已断开")
	// ErrFrameTooLarge 表示帧超过 MaxFrame：读到这样的帧时连接以此失败；要写这样的帧时该次调用失败、连接不受影响。
	ErrFrameTooLarge = errors.New("acp: 帧超过 32 MiB 上限")
)

// RPCError 是对端返回的 JSON-RPC 错误。
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if len(e.Data) > 0 && !bytes.Equal(e.Data, []byte("null")) {
		return fmt.Sprintf("acp: 错误 %d：%s（%s）", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("acp: 错误 %d：%s", e.Code, e.Message)
}

// Handler 处理对端发来的通知与请求。
type Handler interface {
	// Update 处理 session/update 通知；在读循环里按到达顺序串行调用，不得阻塞太久，
	// 也不得在其中等待本连接上任何请求的响应（会死锁）；Cancel 这类只写的调用可以。
	Update(n SessionNotification)
	// RequestPermission 处理对端的 session/request_permission 请求；ctx 在连接结束时取消。
	RequestPermission(ctx context.Context, req RequestPermissionRequest) RequestPermissionResponse
}

// frame 是一帧 JSON-RPC 消息（请求、通知、响应共用）。
type frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// Conn 是一条 ACP 连接。
type Conn struct {
	r io.Reader
	w io.Writer
	h Handler

	maxFrame int
	caps     atomic.Pointer[AgentCapabilities] // 握手成功后写一次
	nextID   atomic.Int64
	wmu      sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan *frame
	err     error

	done   chan struct{}
	ctx    context.Context // 对端请求处理用；连接结束时取消
	cancel context.CancelFunc
}

// NewConn 在 r/w 上跑换行分隔的 JSON-RPC 2.0（单帧上限 32 MiB），立即开始读。h 处理对端发来的通知与请求。
func NewConn(r io.Reader, w io.Writer, h Handler) *Conn {
	return newConn(r, w, h, MaxFrame)
}

func newConn(r io.Reader, w io.Writer, h Handler, maxFrame int) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Conn{r: r, w: w, h: h, maxFrame: maxFrame, pending: map[int64]chan *frame{}, done: make(chan struct{}), ctx: ctx, cancel: cancel}
	go c.readLoop()
	return c
}

// Done 在连接结束（对端断开、读出错或 Close）时关闭。
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err 返回连接结束的原因；连接还活着时为 nil。
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close 结束连接：等待中的调用以 ErrClosed 返回，r / w 若实现 io.Closer 一并关闭。
func (c *Conn) Close() error {
	c.fail(ErrClosed)
	var errs []error
	if cl, ok := c.w.(io.Closer); ok {
		errs = append(errs, cl.Close())
	}
	if cl, ok := c.r.(io.Closer); ok {
		errs = append(errs, cl.Close())
	}
	return errors.Join(errs...)
}

// fail 记下结束原因（只记第一次），唤醒全部等待者。
func (c *Conn) fail(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	c.pending = map[int64]chan *frame{}
	c.mu.Unlock()
	c.cancel()
	close(c.done)
}

func (c *Conn) readLoop() {
	br := bufio.NewReaderSize(c.r, 64<<10)
	for {
		line, err := readFrame(br, c.maxFrame)
		if len(bytes.TrimSpace(line)) > 0 {
			c.dispatch(line)
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrFrameTooLarge):
				c.fail(err)
			case errors.Is(err, io.EOF):
				c.fail(ErrDisconnected)
			default:
				c.fail(fmt.Errorf("%w：%v", ErrDisconnected, err))
			}
			return
		}
	}
}

// readFrame 读到下一个换行（不含）；超过 max 字节返回 ErrFrameTooLarge。流在帧中间结束时返回已读部分与 io.EOF。
func readFrame(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		n := len(chunk)
		if err == nil {
			n-- // 换行
		}
		if len(buf)+n > max {
			return nil, ErrFrameTooLarge
		}
		buf = append(buf, chunk[:n]...)
		switch {
		case err == nil:
			return buf, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return buf, err
		}
	}
}

func (c *Conn) dispatch(line []byte) {
	var f frame
	if err := json.Unmarshal(line, &f); err != nil {
		return // 无法解析的帧丢弃，连接与进行中的调用不受影响
	}
	id := bytes.TrimSpace(f.ID)
	hasID := len(id) > 0 && !bytes.Equal(id, []byte("null"))
	switch {
	case f.Method == "" && hasID:
		n, err := strconv.ParseInt(string(id), 10, 64)
		if err != nil {
			return // 不是本端发出的 id
		}
		c.mu.Lock()
		ch := c.pending[n]
		delete(c.pending, n)
		c.mu.Unlock()
		if ch != nil {
			ch <- &f
		}
	case f.Method != "" && !hasID:
		if f.Method == "session/update" && c.h != nil {
			var n SessionNotification
			if json.Unmarshal(f.Params, &n) == nil {
				c.h.Update(n)
			}
		}
	case f.Method != "":
		go c.serveRequest(append(json.RawMessage(nil), id...), f.Method, f.Params)
	}
}

func (c *Conn) serveRequest(id json.RawMessage, method string, params json.RawMessage) {
	var result any
	var rpcErr *RPCError
	switch {
	case method == "session/request_permission" && c.h != nil:
		var req RequestPermissionRequest
		if err := json.Unmarshal(params, &req); err != nil {
			rpcErr = &RPCError{Code: CodeInvalidParams, Message: "参数无法解析：" + err.Error()}
			break
		}
		result = c.h.RequestPermission(c.ctx, req)
	default:
		rpcErr = &RPCError{Code: CodeMethodNotFound, Message: "Method not found: " + method}
	}
	resp := &frame{JSONRPC: "2.0", ID: id, Error: rpcErr}
	if rpcErr == nil {
		raw, err := json.Marshal(result)
		if err != nil {
			resp.Error = &RPCError{Code: CodeInternalError, Message: err.Error()}
		} else {
			resp.Result = raw
		}
	}
	_ = c.write(resp)
}

// write 串行写一帧。
func (c *Conn) write(f *frame) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(f); err != nil { // Encode 末尾带换行
		return fmt.Errorf("acp: 编码失败：%w", err)
	}
	if buf.Len()-1 > c.maxFrame {
		return ErrFrameTooLarge
	}
	if err := c.Err(); err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.w.Write(buf.Bytes()); err != nil {
		werr := fmt.Errorf("%w：写入失败：%v", ErrDisconnected, err)
		c.fail(werr)
		return werr
	}
	return nil
}

// call 发一个请求并等响应；result 为 nil 时丢弃结果。
func (c *Conn) call(ctx context.Context, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("acp %s: 编码参数失败：%w", method, err)
	}
	id := c.nextID.Add(1)
	ch := make(chan *frame, 1)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return fmt.Errorf("acp %s: %w", method, err)
	}
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.write(&frame{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw}); err != nil {
		forget()
		return fmt.Errorf("acp %s: %w", method, err)
	}
	var resp *frame
	select {
	case resp = <-ch:
	case <-ctx.Done():
		forget()
		return ctx.Err()
	case <-c.done:
		select {
		case resp = <-ch: // 响应与断开同时到达时以响应为准
		default:
			return fmt.Errorf("acp %s: %w", method, c.Err())
		}
	}
	if resp.Error != nil {
		return resp.Error
	}
	if result == nil || len(resp.Result) == 0 || bytes.Equal(bytes.TrimSpace(resp.Result), []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		return fmt.Errorf("acp %s: 结果无法解析：%w", method, err)
	}
	return nil
}

// notify 发一个通知。
func (c *Conn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("acp %s: 编码参数失败：%w", method, err)
	}
	if err := c.write(&frame{JSONRPC: "2.0", Method: method, Params: raw}); err != nil {
		return fmt.Errorf("acp %s: %w", method, err)
	}
	return nil
}

func nonNil(s []McpServer) []McpServer {
	if s == nil {
		return []McpServer{}
	}
	return s
}

// Capabilities 返回握手时 agent 声明的能力；还没握手成功时是零值（什么都不支持）。调用方不得修改其中的指针与 map。
func (c *Conn) Capabilities() AgentCapabilities {
	if p := c.caps.Load(); p != nil {
		return *p
	}
	return AgentCapabilities{}
}

// Initialize 握手，成功后记下 agent 的能力（见 Capabilities）。ProtocolVersion 为 0 时填 1。
func (c *Conn) Initialize(ctx context.Context, req InitializeRequest) (InitializeResponse, error) {
	if req.ProtocolVersion == 0 {
		req.ProtocolVersion = ProtocolVersion
	}
	var resp InitializeResponse
	err := c.call(ctx, "initialize", req, &resp)
	if err == nil {
		caps := resp.AgentCapabilities
		c.caps.Store(&caps)
	}
	return resp, err
}

// NewSession 建会话。
func (c *Conn) NewSession(ctx context.Context, req NewSessionRequest) (NewSessionResponse, error) {
	req.McpServers = nonNil(req.McpServers)
	var resp NewSessionResponse
	err := c.call(ctx, "session/new", req, &resp)
	return resp, err
}

// ResumeSession 续接已回收的会话（不重放历史）。
func (c *Conn) ResumeSession(ctx context.Context, req ResumeSessionRequest) (ResumeSessionResponse, error) {
	req.McpServers = nonNil(req.McpServers)
	var resp ResumeSessionResponse
	err := c.call(ctx, "session/resume", req, &resp)
	return resp, err
}

// LoadSession 载入会话（agent 用 session/update 流式发回历史）。
func (c *Conn) LoadSession(ctx context.Context, req LoadSessionRequest) (LoadSessionResponse, error) {
	req.McpServers = nonNil(req.McpServers)
	var resp LoadSessionResponse
	err := c.call(ctx, "session/load", req, &resp)
	return resp, err
}

// Prompt 发一轮输入并等回合结束。ctx 取消只放弃等待，不自动发 session/cancel，由调用方发。
func (c *Conn) Prompt(ctx context.Context, req PromptRequest) (PromptResponse, error) {
	if req.Prompt == nil {
		req.Prompt = []ContentBlock{}
	}
	var resp PromptResponse
	err := c.call(ctx, "session/prompt", req, &resp)
	return resp, err
}

// Cancel 发 session/cancel 通知。
func (c *Conn) Cancel(sessionID string) error {
	return c.notify("session/cancel", map[string]string{"sessionId": sessionID})
}

// CloseSession 关闭会话、释放 agent 侧资源。
func (c *Conn) CloseSession(ctx context.Context, sessionID string) error {
	return c.call(ctx, "session/close", map[string]string{"sessionId": sessionID}, nil)
}

// SetConfigOption 设置会话配置项，返回全部配置项的最新值。
func (c *Conn) SetConfigOption(ctx context.Context, req SetConfigOptionRequest) (SetConfigOptionResponse, error) {
	var resp SetConfigOptionResponse
	err := c.call(ctx, "session/set_config_option", req, &resp)
	return resp, err
}
