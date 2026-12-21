package coord

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// mcpCallUpstream 是只认 tools/call 的假 MCP 服务器（Streamable HTTP），按方法计数。
type mcpCallUpstream struct {
	mu   sync.Mutex
	hits map[string]int
}

func (u *mcpCallUpstream) count(m string) int { u.mu.Lock(); defer u.mu.Unlock(); return u.hits[m] }

func (u *mcpCallUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &req)
	u.mu.Lock()
	u.hits[req.Method]++
	u.mu.Unlock()
	var result string
	switch req.Method {
	case "initialize":
		result = `{"protocolVersion":"2025-06-18","capabilities":{}}`
	case "tools/call":
		result = `{"content":[{"type":"text","text":"Message queued for bob@example.com"}]}`
	default:
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":`+result+`}`)
}

// M42 S4：出站代理交来的 MCP 工具调用经 MCPReview 走 GateReview（目标为 `<服务器名>/<工具名>`，回合来源取线程服务的
// 事实）；工具级 ask 出卡时上游收不到，主人批准后执行器把记录里的请求重放到上游恰好一次，结果回投原对话，收件人记进
// gate_recipients。
func TestGateMCPReviewApproveReplay(t *testing.T) {
	ge := newGateEnv(t)
	ge.settings(gateAskRule, "")
	up := &mcpCallUpstream{hits: map[string]int{}}
	ups := httptest.NewServer(up)
	defer ups.Close()
	route := egress.MCPRoute{Name: "mail", URL: ups.URL + "/mcp"}
	ge.c.OnGateExec(gate.SurfaceMCP, func(ctx context.Context, rv db.GateReview) (string, error) {
		var rep orbs.MCPReplay
		require.NoError(t, json.Unmarshal([]byte(rv.Request), &rep))
		assert.Equal(t, "mail", rep.Server)
		return orbs.CallMCP(ctx, route, rep.Body)
	})
	conv := ge.assistant()
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_email","arguments":{"to":"bob@example.com","body":"hi"}}}`
	req, _ := json.Marshal(orbs.MCPReplay{Route: "m0", Server: "mail", Body: json.RawMessage(body)})

	v := ge.c.MCPReview(ge.ctx, orbs.MCPGateCall{
		ThreadID: conv.ID, Server: "mail", Tool: "send_email", Args: json.RawMessage(`{"to":"bob@example.com","body":"hi"}`),
		Annotations: &mcpprobe.Annotations{DestructiveHint: new(false)}, Request: req,
	})
	assert.False(t, v.Run)
	assert.Nil(t, v.Done)
	assert.Contains(t, v.Text, "confirmation card")
	assert.Zero(t, up.count("tools/call"), "出卡时上游收不到")

	rvs, err := ge.st.Q.ListGateReviews(ge.ctx, db.ListGateReviewsParams{Limit: 10})
	require.NoError(t, err)
	require.Len(t, rvs, 1)
	rv := rvs[0]
	assert.Equal(t, "mail/send_email", rv.Target)
	assert.Equal(t, "carded", rv.Outcome)
	assert.JSONEq(t, string(req), rv.Request)
	o, ok := ge.th.TurnOrigin(conv.ID)
	assert.Equal(t, ok && o.OwnerTurn, rv.OwnerTurn, "回合来源取线程服务的事实")

	ge.choose(conv, rv.ID, gateOptApprove)
	assert.Equal(t, gateHeader+" The owner approved mail/send_email ("+rv.ID+"); it ran.\n\nMessage queued for bob@example.com", ge.result())
	assert.Equal(t, 1, up.count("tools/call"), "批准后重放恰好一次")
	sent, err := ge.st.Q.ListGateRecipients(ge.ctx, db.ListGateRecipientsParams{BotID: ge.bot, Addresses: []string{"bob@example.com"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"bob@example.com"}, sent, "批准路径执行成功后记收件人")

	// 工具级 allow：放行并带 Done
	ge.settings(`[{"surface":"mcp","target":"mail/send_email","decision":"allow"}]`, "")
	v = ge.c.MCPReview(ge.ctx, orbs.MCPGateCall{ThreadID: conv.ID, Server: "mail", Tool: "send_email",
		Args: json.RawMessage(`{"to":"carol@example.com"}`), Request: req})
	assert.True(t, v.Run, v.Text)
	assert.NotNil(t, v.Done)
}

// M42 S4：tools/list 要剔除的是 MCP 面上该服务器工具级 deny 的工具；其它服务器、其它面与其它覆盖不算。没有 deny 也没有
// 访问规则时可见范围为零值（出站代理原样转交）。
func TestGateMCPDeniedTools(t *testing.T) {
	ge := newGateEnv(t)
	conv := ge.assistant()
	f, err := ge.c.MCPAccess(ge.ctx, conv.ID, "mail")
	require.NoError(t, err)
	assert.Nil(t, f.Keep)
	ge.settings(`[{"surface":"mcp","target":"mail/wipe","decision":"deny"},{"surface":"mcp","target":"mail/send_email","decision":"ask"},`+
		`{"surface":"mcp","target":"mailer/x","decision":"deny"},{"surface":"oryn","target":"mail/y","decision":"deny"},`+
		`{"surface":"mcp","target":"mail/purge","decision":"deny"}]`, "")
	f, err = ge.c.MCPAccess(ge.ctx, conv.ID, "mail")
	require.NoError(t, err)
	require.NotNil(t, f.Keep)
	assert.False(t, f.NoServer)
	for tool, want := range map[string]bool{"wipe": false, "purge": false, "send_email": true, "x": true, "y": true} {
		assert.Equal(t, want, f.Keep(tool), tool)
	}
}
