package realtime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// 借取消回收的入口挡住 A：暂存回答已送达，但 A 还没交给 agent。
// 后来的命令看不到暂存回答，也不能因此越过 A。
type heldOrderGate struct {
	*wsarchive.Service
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (g *heldOrderGate) AbortReclaim(ctx context.Context, orbID string) bool {
	if g.armed.CompareAndSwap(true, false) {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
		}
	}
	return g.Service.AbortReclaim(ctx, orbID)
}

func TestHeldOwnerStopOverWS(t *testing.T) {
	for _, source := range []string{"thread", "sidebar", "force", "delete"} {
		t.Run(source, func(t *testing.T) {
			var options []string
			if source == "force" {
				options = []string{"FAKEOMP_LEGACY_CORE=1"}
			}
			e := newEnv(t, options...)
			box, err := secrets.New(make([]byte, 32))
			require.NoError(t, err)
			require.NoError(t, e.svc.StartHeldAnswers(box, nil, nil, nil))
			script := filepath.Join(t.TempDir(), "input.jsonl")
			require.NoError(t, os.WriteFile(script, []byte(`{"ask":{"method":"input","title":"提问"}}`), 0600))
			th, err := e.svc.Create(t.Context(), threads.CreateParams{Prompt: "fakeomp:script " + script})
			require.NoError(t, err)
			e.waitState(th.ID, "awaiting_input")
			s := &stopEnv{env: e, th: th.ID, a: e.dial("owner")}
			if source == "thread" {
				s.a.send(map[string]any{"type": "sub", "threadId": th.ID})
			}
			turn := s.running("")
			var ask struct{ ID string }
			require.NoError(t, json.Unmarshal(e.svc.PendingRequests()[th.ID][0], &ask))
			var req apigen.HoldAnswerRequest
			raw, _ := json.Marshal(map[string]any{"key": "answer-123", "ui": map[string]any{"threadId": th.ID, "response": map[string]any{"type": "extension_ui_response", "id": ask.ID, "value": "不会送出"}}})
			require.NoError(t, json.Unmarshal(raw, &req))
			held, err := e.svc.HoldAnswer(t.Context(), req)
			require.NoError(t, err)
			if source == "delete" {
				require.NoError(t, e.svc.Delete(t.Context(), th.ID))
				items, err := e.svc.ListHeldAnswers(t.Context())
				require.NoError(t, err)
				require.Empty(t, items)
				return
			}
			frame := abortFrame(turn.ID)
			if source == "force" {
				s.a.send(map[string]any{"type": "stop.confirm", "threadId": th.ID, "id": "confirm", "turn": turn.ID})
				ticket := s.a.next(func(m msg) bool { return m.ID == "confirm" })
				var confirmed apigen.WsServerStopTicket
				require.NoError(t, json.Unmarshal(ticket.raw, &confirmed))
				require.NotEmpty(t, confirmed.Ticket)
				frame["orynForce"] = confirmed.Ticket
				items, err := e.svc.ListHeldAnswers(t.Context())
				require.NoError(t, err)
				require.Equal(t, apigen.HeldAnswerHeld, items[0].State)
			}
			require.Empty(t, s.outcome(s.a, s.cmd(s.a, "", frame)))
			got, err := e.svc.UndoHeldAnswer(t.Context(), held.ID)
			require.NoError(t, err)
			require.Equal(t, apigen.HeldAnswerFailed, got.State)
			require.Equal(t, new(apigen.HeldAnswerStopped), got.Reason)
		})
	}
}

func TestHeldCommandOrderOverWebSocket(t *testing.T) {
	for _, tc := range []string{"ABC", "abort", "two-connections"} {
		t.Run(tc, func(t *testing.T) {
			e := newEnv(t)
			box, err := secrets.New(make([]byte, 32))
			require.NoError(t, err)
			reclaim, err := wsarchive.New(wsarchive.Config{Dir: t.TempDir(), Box: box}, e.st, nil)
			require.NoError(t, err)
			gate := &heldOrderGate{Service: reclaim, entered: make(chan struct{}), release: make(chan struct{})}
			e.svc.SetReclaimer(gate)
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			require.NoError(t, e.svc.StartHeldAnswers(box, nil, nil, nil))

			// 第一问用于暂存，第二问让原回合保持运行，能从 Core 查到完整队列。
			script := filepath.Join(t.TempDir(), "ask.jsonl")
			require.NoError(t, os.WriteFile(script, []byte(`{"ask":{"method":"input","title":"第一问"}}
{"ask":{"method":"input","title":"第二问"}}
`), 0600))
			th, err := e.svc.Create(t.Context(), threads.CreateParams{Prompt: "fakeomp:script " + script})
			require.NoError(t, err)
			e.waitState(th.ID, "awaiting_input")
			s := &stopEnv{env: e, th: th.ID, a: e.dial("first")}
			turn := s.running("")
			later := s.a
			if tc == "two-connections" {
				later = e.dial("second")
			}
			other, err := e.svc.Create(t.Context(), threads.CreateParams{Prompt: "please ask"})
			require.NoError(t, err)
			e.waitState(other.ID, "awaiting_input")
			pending := e.svc.PendingRequests()[th.ID]
			require.Len(t, pending, 1)
			var ask struct{ ID string }
			require.NoError(t, json.Unmarshal(pending[0], &ask))
			held, err := e.svc.HoldAnswer(t.Context(), apigen.HoldAnswerRequest{Key: "held-order", UI: &struct {
				Response map[string]any  `json:"response"`
				ThreadID apigen.ThreadID `json:"threadId"`
			}{ThreadID: th.ID, Response: map[string]any{"type": "extension_ui_response", "id": ask.ID, "value": "继续"}}})
			require.NoError(t, err)
			require.Equal(t, apigen.HeldAnswerHeld, held.State)

			follow := func(text string) map[string]any { return map[string]any{"type": "follow_up", "message": text} }
			gate.armed.Store(true)
			a := s.cmd(s.a, "", follow("A"))
			select {
			case <-gate.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("A 没有走到交付入口")
			}
			var rest []string
			switch tc {
			case "ABC":
				rest = []string{s.cmd(later, "", follow("B")), s.cmd(later, "", follow("C"))}
			case "abort":
				rest = []string{s.cmd(later, "", abortFrame(turn.ID))}
			case "two-connections":
				rest = []string{s.cmd(later, "", follow("B"))}
			}

			// 读到查询应答，说明后续帧已被同一读循环接收。不能丢掉提前到达的应答。
			reply := func(c *client, id string) []string {
				t.Helper()
				m := c.next(func(m msg) bool { return m.Type == "res" || m.Type == "error" })
				require.Equal(t, id, m.ID, "应答越序: %s", m.raw)
				var r struct {
					Success bool
					Data    struct{ FollowUp []struct{ Text string } }
				}
				require.NoError(t, json.Unmarshal(m.Response, &r), "%s", m.raw)
				require.True(t, r.Success, "%s", m.raw)
				var texts []string
				for _, item := range r.Data.FollowUp {
					texts = append(texts, item.Text)
				}
				return texts
			}
			queue := func() []string { return reply(later, s.cmd(later, "", map[string]any{"type": "get_queue"})) }
			require.Empty(t, queue())
			s.a.send(map[string]any{"type": "ping"})
			s.a.next(func(m msg) bool { return m.Type == "pong" })
			s.a.send(map[string]any{"type": "cmd", "threadId": other.ID, "id": "other", "frame": follow("另一条")})
			reply(s.a, "other")

			release()
			reply(s.a, a)
			for _, id := range rest {
				reply(later, id)
			}
			switch tc {
			case "ABC":
				require.Equal(t, []string{"A", "B", "C"}, queue())
			case "two-connections":
				require.Equal(t, []string{"A", "B"}, queue())
			case "abort":
				// 普通停止只停原回合，不丢掉已排队的 A。
				e.waitState(th.ID, "idle")
			}
		})
	}
}
