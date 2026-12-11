package coord

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

// fakeWallet 按服务器名返回固定的 spend request 或错误。
type fakeWallet struct {
	sr  orbs.SpendRequest
	err error
}

func (f fakeWallet) SpendRequestCard(context.Context, string, string) (orbs.SpendRequest, error) {
	return f.sr, f.err
}

func approvedCard() orbs.SpendRequest {
	amount := int64(2500)
	return orbs.SpendRequest{ID: "lsrq_1", Status: "approved", MerchantName: "Shop", Amount: &amount, Currency: "usd",
		Card: &orbs.WalletCard{Number: "4111111111111111", CVC: "123", Brand: "visa", Last4: "1111", ExpMonth: 3, ExpYear: 2030,
			ValidUntil: "2026-11-14T03:00:00Z", BillingAddress: &orbs.BillingAddress{Name: "A", PostalCode: "94107"}}}
}

// wallet_card：没有钱包、参数缺失、服务器不在或不是 Link、还没批准各有说明；卡号注册不进 Core（agent 不在）时结果里
// 不带卡号；只有全局助手有这个工具。
func TestToolWalletCard(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()

	res := e.call(conv, ToolWalletCard, `{"server":"link","spendRequestId":"lsrq_1"}`, true)
	assert.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeNotAvailable), res.Text)

	e.c.SetWallet(fakeWallet{sr: approvedCard()})
	res = e.call(conv, ToolWalletCard, `{"server":"link"}`, true)
	assert.True(t, strings.HasPrefix(res.Text, CodeInvalid), res.Text)

	for err, code := range map[error]string{orbs.ErrMCPServerGone: CodeNotFound, orbs.ErrWalletNoLink: CodeInvalid} {
		e.c.SetWallet(fakeWallet{err: err})
		res = e.call(conv, ToolWalletCard, `{"server":"link","spendRequestId":"lsrq_1"}`, true)
		assert.True(t, res.IsError)
		assert.True(t, strings.HasPrefix(res.Text, code), res.Text)
	}

	e.c.SetWallet(fakeWallet{sr: orbs.SpendRequest{ID: "lsrq_1", Status: "pending_approval"}})
	res = e.call(conv, ToolWalletCard, `{"server":"link","spendRequestId":"lsrq_1"}`, true)
	assert.False(t, res.IsError)
	assert.Contains(t, res.Text, "pending_approval")

	e.c.SetWallet(fakeWallet{sr: approvedCard()})
	res = e.call(conv, ToolWalletCard, `{"server":"link","spendRequestId":"lsrq_1"}`, true)
	assert.True(t, res.IsError, "agent 不在：注册不了就不交出卡号")
	assert.NotContains(t, res.Text, "4111111111111111")
	assert.NotContains(t, res.Text, "123,")
	assert.Nil(t, res.Details)
	assert.False(t, e.c.walletLeak(conv.ID, ToolSendMessage, []byte(`"4111111111111111"`)), "没交出的卡不登记")

	sp := e.space("s", "")
	res = e.call(e.spaceChat(sp), ToolWalletCard, `{"server":"link","spendRequestId":"lsrq_1"}`, true)
	assert.True(t, strings.HasPrefix(res.Text, "unknown_tool"), res.Text)
}

// 取过卡的对话里，computer_* 以外的宿主工具与 MCP 调用参数带卡号一律不执行；别的对话、到期之后不受影响。
func TestWalletLeakGuard(t *testing.T) {
	e := newEnv(t, true)
	conv, other := e.assistant(), e.assistant()
	e.c.walletCards.add(conv.ID, walletEntry{number: "4111111111111111", cvc: "123", until: e.clk.Now().Add(time.Hour)})

	args, _ := json.Marshal(map[string]string{"threadId": "T-x", "message": "card 4111111111111111"})
	res := e.call(conv, ToolSendMessage, string(args), true)
	assert.True(t, res.IsError)
	assert.True(t, strings.HasPrefix(res.Text, CodeForbidden), res.Text)
	assert.Empty(t, e.actions(), "被拒的调用不留意图与操作记录")

	assert.False(t, e.c.walletLeak(conv.ID, "computer_browser", args), "电脑的浏览器工具放行")
	assert.True(t, e.c.walletLeak(conv.ID, "mcp/computer_browser", args), "MCP 工具名不享受豁免")
	assert.False(t, e.c.walletLeak(other.ID, ToolSendMessage, args), "别的对话")
	assert.False(t, e.c.walletLeak(conv.ID, ToolSendMessage, []byte(`{"message":"hi"}`)))

	v := e.c.MCPReview(e.ctx, orbs.MCPGateCall{ThreadID: conv.ID, Server: "gmail", Tool: "send_email", Args: args})
	assert.False(t, v.Run)
	assert.Contains(t, v.Text, "computer_")

	e.clk.Add(2 * time.Hour)
	assert.False(t, e.c.walletLeak(conv.ID, ToolSendMessage, args), "到期后清掉")
}

// 填卡的 computer_* 调用照常执行，但意图摘要里的卡号与 CVC 先遮掉再落库：CVC 只遮单独的那段数字；别的对话、到期之后原样。
func TestWalletIntentSummaryMasked(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	e.c.walletCards.add(conv.ID, walletEntry{number: "4111111111111111", cvc: "123", until: e.clk.Now().Add(time.Hour)})
	args := `{"code":"fill('#card','4111111111111111'); fill('#cvc','123'); total(41234); 123"}`
	e.call(conv, computerToolPrefix+"eval", args, true)
	rows := e.intentRows(conv.ID)
	require.Len(t, rows, 1)
	assert.Equal(t, `{"code":"fill('#card','[card detail]'); fill('#cvc','[card detail]'); total(41234); [card detail]"}`, rows[0].Summary)

	assert.Equal(t, "a 123 b", e.c.walletCards.mask("T-other", "a 123 b", e.clk.Now()), "别的对话")
	e.clk.Add(2 * time.Hour)
	assert.Equal(t, "4111111111111111 123", e.c.walletCards.mask(conv.ID, "4111111111111111 123", e.clk.Now()), "到期后原样")
}

// 结果文本写原值（Core 交给模型之前遮成别名）并说明用法。
func TestWalletCardText(t *testing.T) {
	text := walletCardText(approvedCard())
	for _, want := range []string{"lsrq_1", "Shop", "2500 USD", "4111111111111111", "CVC: 123", "03/2030", "94107", "browser"} {
		assert.Contains(t, text, want)
	}
	require.NotContains(t, text, "\n\n")
}
