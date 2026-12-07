package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// mcpServer 是 session/new 给的 HTTP MCP 服务器。
type mcpServer struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Headers []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
}

// mcpClient 是 Streamable HTTP 的最小客户端。
type mcpClient struct {
	server  mcpServer
	version string
	http    *http.Client

	mu       sync.Mutex
	inited   bool
	protocol string
	nextID   int64
}

func newMCPClient(sv mcpServer, version string) *mcpClient {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment // 回环地址不走代理（Go 的规则），与真 agy 遵守 NO_PROXY 等价
	return &mcpClient{server: sv, version: version, http: &http.Client{Transport: tr}}
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type mcpResult struct {
	Content []mcpContent `json:"content"`
	IsError bool         `json:"isError"`
}

func (r mcpResult) text() string {
	var b strings.Builder
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			b.WriteString(c.Text)
		case "image":
			fmt.Fprintf(&b, "[image %s %d]", c.MimeType, len(c.Data))
		}
	}
	return b.String()
}

// post 发一条消息；id < 0 时是通知。返回匹配 id 的响应。
func (c *mcpClient) post(ctx context.Context, id int64, method string, params any) (json.RawMessage, *mcpError, error) {
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	if id >= 0 {
		msg["id"] = id
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.server.URL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	c.mu.Lock()
	if c.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", c.protocol)
	}
	c.mu.Unlock()
	for _, h := range c.server.Headers {
		req.Header.Set(h.Name, h.Value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if id < 0 {
		if resp.StatusCode/100 != 2 {
			return nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return nil, nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	want := strconv.FormatInt(id, 10)
	var parse func() (*rpcReply, error)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		parse = sseReader(resp.Body, want)
	} else {
		parse = func() (*rpcReply, error) {
			var r rpcReply
			if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
				return nil, err
			}
			return &r, nil
		}
	}
	r, err := parse()
	if err != nil {
		return nil, nil, err
	}
	return r.Result, r.Error, nil
}

type rpcReply struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *mcpError       `json:"error"`
}

// sseReader 读 SSE 直到 id 匹配的响应；注释与通知跳过。
func sseReader(body io.Reader, want string) func() (*rpcReply, error) {
	return func() (*rpcReply, error) {
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 64<<10), 64<<20)
		var data strings.Builder
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if data.Len() == 0 {
					continue
				}
				var r rpcReply
				err := json.Unmarshal([]byte(data.String()), &r)
				data.Reset()
				if err == nil && r.Method == "" && string(r.ID) == want {
					return &r, nil
				}
			case strings.HasPrefix(line, ":"):
			case strings.HasPrefix(line, "data:"):
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			}
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, io.ErrUnexpectedEOF
	}
}

func (c *mcpClient) id() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	return c.nextID
}

// ensureInit 握手一次。
func (c *mcpClient) ensureInit(ctx context.Context) error {
	c.mu.Lock()
	done := c.inited
	c.mu.Unlock()
	if done {
		return nil
	}
	res, rpcErr, err := c.post(ctx, c.id(), "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "antigravity", "version": c.version},
	})
	if err != nil {
		return err
	}
	if rpcErr != nil {
		return fmt.Errorf("initialize：%s", rpcErr.Message)
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(res, &r)
	c.mu.Lock()
	c.protocol = r.ProtocolVersion
	c.mu.Unlock()
	if _, _, err := c.post(ctx, -1, "notifications/initialized", nil); err != nil {
		return err
	}
	c.mu.Lock()
	c.inited = true
	c.mu.Unlock()
	return nil
}

func (c *mcpClient) listTools(ctx context.Context) ([]string, error) {
	if err := c.ensureInit(ctx); err != nil {
		return nil, err
	}
	res, rpcErr, err := c.post(ctx, c.id(), "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	if rpcErr != nil {
		return nil, fmt.Errorf("tools/list：%s", rpcErr.Message)
	}
	var r struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, err
	}
	names := make([]string, len(r.Tools))
	for i, t := range r.Tools {
		names[i] = t.Name
	}
	return names, nil
}

func (c *mcpClient) callTool(ctx context.Context, name string, args json.RawMessage, conversationID string, progress int64) (mcpResult, *mcpError, error) {
	if err := c.ensureInit(ctx); err != nil {
		return mcpResult{}, nil, err
	}
	res, rpcErr, err := c.post(ctx, c.id(), "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
		"_meta":     map[string]any{"antigravity.google/conversation_id": conversationID, "progressToken": progress},
	})
	if err != nil || rpcErr != nil {
		return mcpResult{}, rpcErr, err
	}
	var r mcpResult
	if err := json.Unmarshal(res, &r); err != nil {
		return mcpResult{}, nil, err
	}
	return r, nil, nil
}
