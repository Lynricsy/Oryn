package orbdrt

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/coder/websocket"
)

// cdpSession 是 orbd 自己的最小 CDP 会话客户端：一条连到浏览器级端点（desktop.devtoolsWS，不经前门）的 WebSocket 上
// 顺序发多条命令；Target.attachToTarget（flatten: true）拿到 sessionId 后，带 sessionId 的命令直接发给该页面。
// 只供一个 goroutine 顺序使用：每次调用写一条命令，再读到同 id 的应答为止，期间的事件与别的应答一律丢弃。
type cdpSession struct {
	c    *websocket.Conn
	next int
}

// dialCDP 连到浏览器级 DevTools 端点 ws。
func dialCDP(ctx context.Context, ws string) (*cdpSession, error) {
	dctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	c, _, err := websocket.Dial(dctx, ws, nil)
	if err != nil {
		return nil, fmt.Errorf("cdp: dial: %w", err)
	}
	c.SetReadLimit(cdpReadLimit)
	return &cdpSession{c: c}, nil
}

// close 关闭连接；浏览器随之解除本连接上的全部会话。
func (c *cdpSession) close() { _ = c.c.CloseNow() }

// call 发一条命令（sessionID 为空 = 浏览器级）并等应答，result 非 nil 时解码 result 字段；单次上限 cdpTimeout。
// 发出的命令字节在写完后清零（参数里可能有要填写的明文）。
func (c *cdpSession) call(ctx context.Context, sessionID, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	if params == nil {
		params = struct{}{}
	}
	c.next++
	id := c.next
	req := struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
		SessionID string `json:"sessionId,omitempty"`
	}{id, method, params, sessionID}
	msg, err := json.Marshal(req)
	if err != nil {
		return err
	}
	err = c.c.Write(ctx, websocket.MessageText, msg)
	clear(msg)
	if err != nil {
		return fmt.Errorf("cdp: send %s: %w", method, err)
	}
	for {
		_, b, err := c.c.Read(ctx)
		if err != nil {
			return fmt.Errorf("%w (%s): %v", errCDPNoReply, method, err)
		}
		var m struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *cdpError       `json:"error"`
		}
		if json.Unmarshal(b, &m) != nil || m.ID != id {
			continue // 事件或别的消息
		}
		if m.Error != nil {
			return fmt.Errorf("%s: %w", method, m.Error)
		}
		if result != nil {
			if err := json.Unmarshal(m.Result, result); err != nil {
				return fmt.Errorf("cdp: decode %s result: %w", method, err)
			}
		}
		return nil
	}
}
