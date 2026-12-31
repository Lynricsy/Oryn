package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// peer 是测试里扮演 agent 的一端：读本端写出的帧、写帧给本端。
type peer struct {
	t   *testing.T
	in  *bufio.Reader  // 本端写出的
	out *io.PipeWriter // 写给本端的
}

func (p *peer) read() frame {
	p.t.Helper()
	line, err := p.in.ReadBytes('\n')
	require.NoError(p.t, err)
	var f frame
	require.NoError(p.t, json.Unmarshal(line, &f))
	return f
}

func (p *peer) send(s string) {
	p.t.Helper()
	_, err := io.WriteString(p.out, s+"\n")
	require.NoError(p.t, err)
}

// recorder 是测试用 Handler。
type recorder struct {
	mu      sync.Mutex
	updates []SessionNotification
	perm    func(context.Context, RequestPermissionRequest) RequestPermissionResponse
}

func (r *recorder) Update(n SessionNotification) {
	r.mu.Lock()
	r.updates = append(r.updates, n)
	r.mu.Unlock()
}

func (r *recorder) RequestPermission(ctx context.Context, req RequestPermissionRequest) RequestPermissionResponse {
	if r.perm != nil {
		return r.perm(ctx, req)
	}
	return Reject(req)
}

func (r *recorder) snapshot() []SessionNotification {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]SessionNotification(nil), r.updates...)
}

func pipeConn(t *testing.T, h Handler, maxFrame int) (*Conn, *peer) {
	t.Helper()
	agentR, connW := io.Pipe() // 本端写 → peer 读
	connR, agentW := io.Pipe() // peer 写 → 本端读
	c := newConn(connR, connW, h, maxFrame)
	t.Cleanup(func() {
		_ = c.Close()
		_ = agentR.Close()
		_ = agentW.Close()
	})
	return c, &peer{t: t, in: bufio.NewReader(agentR), out: agentW}
}

func TestCapabilitiesFromHandshake(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, MaxFrame)
	require.Zero(t, c.Capabilities(), "握手前什么都不支持")
	handshake := func(reply string) error {
		errc := make(chan error, 1)
		go func() {
			_, err := c.Initialize(context.Background(), InitializeRequest{})
			errc <- err
		}()
		p.send(`{"jsonrpc":"2.0","id":` + string(p.read().ID) + `,` + reply + `}`)
		return <-errc
	}
	require.Error(t, handshake(`"error":{"code":-32603,"message":"boom"}`))
	require.Zero(t, c.Capabilities(), "握手失败不记能力")
	require.NoError(t, handshake(`"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":true,"audio":true,"embeddedContext":true}}}`))
	require.Equal(t, PromptCapabilities{Image: true, Audio: true, EmbeddedContext: true}, c.Capabilities().PromptCapabilities)
}

func TestOutOfOrderResponses(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, MaxFrame)
	type res struct {
		id  string
		err error
	}
	results := make(chan res, 2)
	for range 2 {
		go func() {
			r, err := c.NewSession(context.Background(), NewSessionRequest{Cwd: "/w"})
			results <- res{r.SessionID, err}
		}()
	}
	a, b := p.read(), p.read()
	require.Equal(t, "session/new", a.Method)
	require.JSONEq(t, `{"cwd":"/w","mcpServers":[]}`, string(a.Params))
	// 先答后到的那个，结果要各归各位。
	p.send(`{"jsonrpc":"2.0","id":` + string(b.ID) + `,"result":{"sessionId":"s-` + string(b.ID) + `"}}`)
	p.send(`{"jsonrpc":"2.0","id":` + string(a.ID) + `,"result":{"sessionId":"s-` + string(a.ID) + `"}}`)
	got := map[string]bool{}
	for range 2 {
		r := <-results
		require.NoError(t, r.err)
		got[r.id] = true
	}
	require.Equal(t, map[string]bool{"s-" + string(a.ID): true, "s-" + string(b.ID): true}, got)
}

func TestUpdatesDeliveredBeforeResponse(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	c, p := pipeConn(t, rec, MaxFrame)
	done := make(chan PromptResponse, 1)
	go func() {
		r, err := c.Prompt(context.Background(), PromptRequest{SessionID: "s", Prompt: []ContentBlock{TextBlock("")}})
		require.NoError(t, err)
		done <- r
	}()
	req := p.read()
	require.JSONEq(t, `{"sessionId":"s","prompt":[{"type":"text","text":""}]}`, string(req.Params))
	p.send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"想"}}}}`)
	p.send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"答"}}}}`)
	p.send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"mcp_oryn_read","kind":"other","status":"pending","rawInput":{"p":1},"content":[{"type":"content"}]}}}`)
	p.send(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"stopReason":"end_turn","usage":{"inputTokens":3,"outputTokens":4,"cachedReadTokens":5,"thoughtTokens":1,"totalTokens":13}}}`)
	r := <-done
	require.Equal(t, StopEndTurn, r.StopReason)
	require.Equal(t, &Usage{InputTokens: 3, OutputTokens: 4, CachedReadTokens: 5, ThoughtTokens: 1, TotalTokens: 13}, r.Usage)
	ups := rec.snapshot()
	require.Len(t, ups, 3)
	require.Equal(t, UpdateAgentThoughtChunk, ups[0].Update.Kind)
	require.Equal(t, "想", ups[0].Update.Content.Text)
	require.Equal(t, "答", ups[1].Update.Content.Text)
	tc := ups[2].Update
	require.Equal(t, UpdateToolCall, tc.Kind)
	require.Nil(t, tc.Content)
	require.Equal(t, "mcp_oryn_read", tc.Title)
	require.JSONEq(t, `{"p":1}`, string(tc.RawInput))
	require.JSONEq(t, `[{"type":"content"}]`, string(tc.ToolContent))
}

func TestPeerRequests(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	rec := &recorder{perm: func(ctx context.Context, req RequestPermissionRequest) RequestPermissionResponse {
		<-release
		return AllowOnce(req)
	}}
	_, p := pipeConn(t, rec, MaxFrame)
	p.send(`{"jsonrpc":"2.0","id":"p1","method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t1","title":"mcp_oryn_read"},"options":[{"optionId":"go","name":"Allow","kind":"allow_once"},{"optionId":"always","name":"Always","kind":"allow_always"},{"optionId":"no","name":"Deny","kind":"reject_once"}]}}`)
	// 权限处理被挡住时，后面的未知请求与通知照常处理，不阻塞读循环。
	p.send(`{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{"path":"/etc/passwd"}}`)
	f := p.read()
	require.JSONEq(t, `7`, string(f.ID))
	require.NotNil(t, f.Error)
	require.Equal(t, CodeMethodNotFound, f.Error.Code)
	p.send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":10,"size":100}}}`)
	require.Eventually(t, func() bool { return len(rec.snapshot()) == 1 }, 5*time.Second, 5*time.Millisecond)
	require.Equal(t, int64(10), rec.snapshot()[0].Update.Used)
	close(release)
	f = p.read()
	require.JSONEq(t, `"p1"`, string(f.ID))
	require.JSONEq(t, `{"outcome":{"outcome":"selected","optionId":"go"}}`, string(f.Result))
}

func TestPermissionCtxCancelledOnClose(t *testing.T) {
	t.Parallel()
	seen := make(chan struct{})
	rec := &recorder{perm: func(ctx context.Context, req RequestPermissionRequest) RequestPermissionResponse {
		<-ctx.Done()
		close(seen)
		return Cancelled()
	}}
	c, p := pipeConn(t, rec, MaxFrame)
	p.send(`{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t"},"options":[]}}`)
	time.Sleep(10 * time.Millisecond)
	require.NoError(t, c.Close())
	select {
	case <-seen:
	case <-time.After(5 * time.Second):
		t.Fatal("连接关闭后权限处理的 ctx 没有取消")
	}
}

func TestDisconnectFailsAllPending(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, MaxFrame)
	errs := make(chan error, 3)
	go func() {
		_, err := c.Prompt(context.Background(), PromptRequest{SessionID: "a"})
		errs <- err
	}()
	go func() {
		_, err := c.Prompt(context.Background(), PromptRequest{SessionID: "b"})
		errs <- err
	}()
	go func() { errs <- c.CloseSession(context.Background(), "c") }()
	for range 3 {
		p.read()
	}
	require.NoError(t, p.out.Close()) // 对端退出：流结束
	for range 3 {
		select {
		case err := <-errs:
			require.ErrorIs(t, err, ErrDisconnected)
		case <-time.After(5 * time.Second):
			t.Fatal("断开后仍有调用在等")
		}
	}
	<-c.Done()
	require.ErrorIs(t, c.Err(), ErrDisconnected)
	_, err := c.NewSession(context.Background(), NewSessionRequest{Cwd: "/"})
	require.ErrorIs(t, err, ErrDisconnected)
	require.ErrorIs(t, c.Cancel("a"), ErrDisconnected)
}

func TestCloseFailsPending(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, MaxFrame)
	errs := make(chan error, 1)
	go func() {
		_, err := c.Initialize(context.Background(), InitializeRequest{})
		errs <- err
	}()
	f := p.read()
	require.JSONEq(t, `{"protocolVersion":1,"clientCapabilities":{"fs":{"readTextFile":false,"writeTextFile":false},"terminal":false}}`, string(f.Params))
	require.NoError(t, c.Close())
	require.ErrorIs(t, <-errs, ErrClosed)
}

func TestFrameLimit(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, 128)
	// 写超限的帧：该次调用失败，连接不受影响。
	_, err := c.Prompt(context.Background(), PromptRequest{SessionID: "s", Prompt: []ContentBlock{TextBlock(strings.Repeat("x", 200))}})
	require.ErrorIs(t, err, ErrFrameTooLarge)
	require.NoError(t, c.Err())

	errs := make(chan error, 1)
	go func() {
		_, err := c.Prompt(context.Background(), PromptRequest{SessionID: "s"})
		errs <- err
	}()
	p.read()
	// 恰好在上限内的帧照常处理（不可解析的帧丢弃），超限的帧让连接失败、等待者收到错误。
	p.send(strings.Repeat(" ", 128))
	p.send(`{"jsonrpc":"2.0","method":"x","params":"` + strings.Repeat("y", 200) + `"}`)
	require.ErrorIs(t, <-errs, ErrFrameTooLarge)
	<-c.Done()
	require.ErrorIs(t, c.Err(), ErrFrameTooLarge)
}

func TestCtxCancelOnlyAbandonsWait(t *testing.T) {
	t.Parallel()
	c, p := pipeConn(t, &recorder{}, MaxFrame)
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := c.Prompt(ctx, PromptRequest{SessionID: "s"})
		errs <- err
	}()
	f := p.read()
	cancel()
	require.ErrorIs(t, <-errs, context.Canceled)
	// 迟到的响应被丢弃，连接照常可用。
	p.send(`{"jsonrpc":"2.0","id":` + string(f.ID) + `,"result":{"stopReason":"cancelled"}}`)
	go func() { errs <- c.CloseSession(context.Background(), "s") }()
	g := p.read()
	require.Equal(t, "session/close", g.Method)
	p.send(`{"jsonrpc":"2.0","id":` + string(g.ID) + `,"error":{"code":-32000,"message":"Authentication required","data":{"reason":"x"}}}`)
	err := <-errs
	var rpc *RPCError
	require.ErrorAs(t, err, &rpc)
	require.Equal(t, CodeAuthRequired, rpc.Code)
	require.Contains(t, err.Error(), "Authentication required")
}

func TestConfigOptionShapes(t *testing.T) {
	t.Parallel()
	var resp NewSessionResponse
	require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"s","configOptions":[
		{"id":"model","name":"Model","category":"model","type":"select","currentValue":"b","options":[
			{"group":"g1","name":"G1","options":[{"value":"a","name":"A"}]},
			{"group":"g2","name":"G2","options":[{"value":"b","name":"B","description":"d"}]}]},
		{"id":"lvl","name":"Thinking","category":"thought_level","type":"select","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]},
		{"id":"flag","name":"Flag","type":"boolean","currentValue":true}]}`), &resp))
	m := FindOption(resp.ConfigOptions, ConfigModel)
	require.NotNil(t, m)
	require.Equal(t, []string{"a", "b"}, m.Values())
	require.Equal(t, ConfigOptionValue{Value: "b", Name: "B", Description: "d", Group: "g2"}, m.Options[1])
	lv := FindOption(resp.ConfigOptions, ConfigThoughtLevel) // 按 category 找到
	require.NotNil(t, lv)
	require.Equal(t, "lvl", lv.ID)
	require.Equal(t, "high", lv.CurrentValue)
	require.Equal(t, "true", FindOption(resp.ConfigOptions, "flag").CurrentValue)
	require.Nil(t, FindOption(resp.ConfigOptions, "none"))
}

func TestContentBlockMarshal(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal([]ContentBlock{
		TextBlock(""),
		ImageBlock("image/png", "QUJD"),
		{Type: "resource", Resource: &EmbeddedResource{URI: "file:///a", Text: ""}},
		{Type: "resource_link", URI: "file:///b", Name: "b"},
	})
	require.NoError(t, err)
	require.JSONEq(t, `[{"type":"text","text":""},{"type":"image","data":"QUJD","mimeType":"image/png"},
		{"type":"resource","resource":{"uri":"file:///a","text":""}},{"type":"resource_link","uri":"file:///b","name":"b"}]`, string(raw))
}

func TestPermissionHelpers(t *testing.T) {
	t.Parallel()
	req := RequestPermissionRequest{Options: []PermissionOption{{OptionID: "always", Kind: PermissionAllowAlways}, {OptionID: "never", Kind: PermissionRejectAlways}}}
	// 只有 allow_always 时绝不替主人选「永远允许」。
	require.Equal(t, Cancelled(), AllowOnce(req))
	require.Equal(t, Selected("never"), Reject(req))
	require.Equal(t, Cancelled(), Reject(RequestPermissionRequest{}))
}

func TestReadFrameAcrossBuffer(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("z", 200<<10) // 超过 bufio 缓冲，需要多次 ReadSlice 拼接
	br := bufio.NewReaderSize(strings.NewReader(long+"\nrest"), 64<<10)
	got, err := readFrame(br, MaxFrame)
	require.NoError(t, err)
	require.Equal(t, long, string(got))
	got, err = readFrame(br, MaxFrame)
	require.True(t, errors.Is(err, io.EOF))
	require.Equal(t, "rest", string(got))
}
