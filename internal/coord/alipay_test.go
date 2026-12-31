package coord

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/alipay"
	"github.com/Lynricsy/Oryn/internal/library"
)

// fakeAlipay 记下每次调用（方法名与参数），按方法名回固定结果。
type fakeAlipay struct {
	mu    sync.Mutex
	calls []string
	out   map[string]alipay.Output
}

func (f *fakeAlipay) do(name string, args ...string) (alipay.Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(append([]string{name}, args...), "|"))
	return f.out[name], nil
}

func (f *fakeAlipay) WalletStatus(context.Context) (alipay.Output, error) { return f.do("status") }
func (f *fakeAlipay) OpenWallet(_ context.Context, code string) (alipay.Output, error) {
	return f.do("open", code)
}
func (f *fakeAlipay) BindWallet(_ context.Context, code string) (alipay.Output, error) {
	return f.do("bind", code)
}
func (f *fakeAlipay) ManageWallet(context.Context) (alipay.Output, error) { return f.do("manage") }
func (f *fakeAlipay) Pay(_ context.Context, sid, link, summary string) (alipay.Output, error) {
	return f.do("pay", sid, link, summary)
}
func (f *fakeAlipay) PaymentStatus(_ context.Context, orderNo, link string) (alipay.Output, error) {
	return f.do("query", orderNo, link)
}

func (f *fakeAlipay) taken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func TestAlipayCardAmount(t *testing.T) {
	ce := newConfirmEnv(t)
	conv := ce.assistant()
	ce.c.SetAlipay(func() Alipay { return &fakeAlipay{} })
	for _, raw := range []string{`"128.00"`, `"12.345"`, `"1000000000"`, `12`, `" 18"`} {
		res := ce.call(conv, ToolAlipayPay, `{"paymentLink":"https://excashier.alipay.com/x","intentSummary":"示例","amount":`+raw+`}`, false)
		require.False(t, res.IsError, res.Text)
		var v struct{ ConfirmationID string }
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		row, err := ce.st.Q.GetAssistantConfirmation(ce.ctx, v.ConfirmationID)
		require.NoError(t, err)
		var p confirmParams
		require.NoError(t, json.Unmarshal([]byte(row.Params), &p))
		if raw == `"128.00"` {
			assert.Equal(t, &cardAmount{Value: "128.00", Currency: "CNY"}, p.Card.Amount)
		} else {
			assert.Nil(t, p.Card.Amount, raw)
		}
		assert.NotContains(t, string(p.Args), "amount")
	}
}

// 支付宝工具：没配置时不可用、组里也没有；钱包动作直接执行，二维码存进本对话的文件库并以沙箱路径的图片接在原文后；
// bind 要 code；查询要恰好一个号码或链接；参数不合规的不调 CLI；只有全局助手有这些工具。
func TestAlipayWalletAndStatus(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	res := e.call(conv, ToolAlipayWallet, `{"action":"status"}`, true)
	errText(t, res, CodeNotAvailable)
	assert.False(t, e.c.assistantToolSet(e.ctx, e.row(conv.ID), false).Alipay, "没配置时不出 alipay 组")

	lib, _, host := e.withLibrary()
	fa := &fakeAlipay{out: map[string]alipay.Output{
		"status": {Text: `{"code":500,"message":"未开通"}`},
		"open":   {Text: "请扫码或点击链接，开启支付宝支付功能\n[支付宝官方开启链接](<https://u.alipay.cn/x>)", Images: []alipay.Image{{Name: "wallet-bind.png", Mime: "image/png", Data: []byte("\x89PNG qr")}}},
		"bind":   {Text: "授权码错误", Failed: true},
		"query":  {Text: "支付成功"},
	}}
	e.c.SetAlipay(func() Alipay { return fa })
	assert.True(t, e.c.assistantToolSet(e.ctx, e.row(conv.ID), false).Alipay)

	res = e.call(conv, ToolAlipayWallet, `{"action":"status"}`, true)
	assert.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "未开通")
	assert.True(t, strings.HasPrefix(res.Text, "Alipay's status (JSON, for you only"), "JSON 结果只给 Bot 判断，不要求原样转达：%s", res.Text)

	res = e.call(conv, ToolAlipayWallet, `{"action":"open"}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "https://u.alipay.cn/x")
	assert.True(t, strings.HasPrefix(res.Text, "Alipay's text for the owner"), "对客文本逐字转达：%s", res.Text)
	files, err := lib.List(e.ctx, library.Filter{ThreadID: conv.ID})
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, "\n\n![Alipay QR code]("+library.SandboxPath(files[0])+")", res.Text[strings.LastIndex(res.Text, "\n\n"):])
	assert.Equal(t, []string{e.coordOrb}, host.syncs, "同步到对话所在的协调宿主")

	errText(t, e.call(conv, ToolAlipayWallet, `{"action":"bind"}`, true), CodeInvalid)
	res = e.call(conv, ToolAlipayWallet, `{"action":"bind","code":"123456"}`, true)
	assert.True(t, res.IsError, "CLI 的业务失败标成错误")
	assert.Contains(t, res.Text, "授权码错误")
	errText(t, e.call(conv, ToolAlipayWallet, `{"action":"bind","code":"12 34"}`, true), CodeInvalid)
	errText(t, e.call(conv, ToolAlipayWallet, `{"action":"close"}`, true), CodeInvalid)

	errText(t, e.call(conv, ToolAlipayPaymentStatus, `{}`, true), CodeInvalid)
	errText(t, e.call(conv, ToolAlipayPaymentStatus, `{"orderNo":"1","paymentLink":"https://x"}`, true), CodeInvalid)
	res = e.call(conv, ToolAlipayPaymentStatus, `{"orderNo":"2026121122001"}`, true)
	assert.Contains(t, res.Text, "支付成功")
	assert.Equal(t, []string{"status", "open|", "bind|123456", "query|2026121122001|"}, fa.taken())

	sp := e.space("s", "")
	res = e.call(e.spaceChat(sp), ToolAlipayWallet, `{"action":"status"}`, true)
	assert.True(t, strings.HasPrefix(res.Text, "unknown_tool"), res.Text)
	assert.Empty(t, fa.taken())
}

// 自动回合里 alipay_pay 先挂确认卡，主人批准后才提交（会话标识是发起的对话），结果连同二维码图片作为自动消息回到对话；
// 拒绝的不提交；支付宝的业务失败记 upstream_failed，原文仍随结果回来。主人亲发的回合不出卡，直接提交、结果当场返回。
func TestAlipayPayConfirm(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	e.withLibrary()
	results := make(chan string, 4)
	e.c.sentConfirm = func(_, text string) { results <- text }
	fa := &fakeAlipay{out: map[string]alipay.Output{
		"pay": {Text: "请使用支付宝扫码完成支付\n订单号：2026121122001", Images: []alipay.Image{{Name: "pay.png", Mime: "image/png", Data: []byte("\x89PNG")}}},
	}}
	var current Alipay = fa
	e.c.SetAlipay(func() Alipay { return current })

	errText(t, e.call(conv, ToolAlipayPay, `{"paymentLink":"https://excashier.alipay.com/x"}`, true), CodeInvalid)
	errText(t, e.call(conv, ToolAlipayPay, `{"paymentLink":"https://a\nb","intentSummary":"x"}`, true), CodeInvalid)
	errText(t, e.call(conv, ToolAlipayPay, `{"paymentLink":"https://excashier.alipay.com/x"}`, false), CodeInvalid)
	assert.Empty(t, fa.taken(), "参数不合规的不调 CLI")

	// 主人亲发的回合：不出卡，直接提交，扫码二维码与订单号当场作为工具结果返回
	res := e.call(conv, ToolAlipayPay, `{"paymentLink":"https://excashier.alipay.com/x?a=1&b=2","intentSummary":"服务内容：咖啡，\n支付金额：¥18，支付对象：瑞幸"}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, []string{"pay|" + conv.ID + "|https://excashier.alipay.com/x?a=1&b=2|服务内容：咖啡， 支付金额：¥18，支付对象：瑞幸"}, fa.taken())
	assert.True(t, strings.HasPrefix(res.Text, "Alipay's text for the owner"), res.Text)
	assert.Contains(t, res.Text, "订单号：2026121122001")
	assert.Contains(t, res.Text, "![Alipay QR code](~/library/threads/"+conv.ID+"/")
	assert.Empty(t, pending(t, e.th, conv.ID), "主人回合不挂确认卡")

	// 实际下发给 Bot 的 alipay_pay 定义不能再承诺「总是先确认」（主人回合已经直接提交）
	var payDesc string
	for _, d := range ToolDefs(e.c.assistantToolSet(e.ctx, e.row(conv.ID), false)) {
		if d["name"] == ToolAlipayPay {
			payDesc, _ = d["description"].(string)
		}
	}
	require.NotEmpty(t, payDesc, "支付宝开着时工具表里有 alipay_pay")
	assert.NotContains(t, payDesc, "always confirms")
	assert.Contains(t, payDesc, "submitted to Alipay at once")

	pay := func() string {
		t.Helper()
		res := e.call(conv, ToolAlipayPay, `{"paymentLink":"https://excashier.alipay.com/x?a=1&b=2","intentSummary":"服务内容：咖啡，\n支付金额：¥18，支付对象：瑞幸"}`, false)
		require.False(t, res.IsError, res.Text)
		var v map[string]any
		require.NoError(t, json.Unmarshal([]byte(res.Text), &v))
		require.Equal(t, "awaiting_owner", v["status"])
		return v["confirmationId"].(string)
	}
	id := pay()
	assert.Empty(t, fa.taken(), "批准之前不提交")
	e.c.UIAnswered(e.ctx, conv.ID, id, json.RawMessage(`{"confirmed":true}`))
	assert.Equal(t, []string{"pay|" + conv.ID + "|https://excashier.alipay.com/x?a=1&b=2|服务内容：咖啡， 支付金额：¥18，支付对象：瑞幸"}, fa.taken())
	msg := <-results
	assert.Contains(t, msg, "approved and done.")
	assert.Contains(t, msg, "订单号：2026121122001")
	assert.Contains(t, msg, "![Alipay QR code](~/library/threads/"+conv.ID+"/")

	e.c.UIAnswered(e.ctx, conv.ID, pay(), json.RawMessage(`{"confirmed":false}`))
	assert.Empty(t, fa.taken(), "拒绝的不提交")
	assert.Contains(t, <-results, "rejected")

	fa.out["pay"] = alipay.Output{Text: "订单已关闭", Failed: true}
	e.c.UIAnswered(e.ctx, conv.ID, pay(), json.RawMessage(`{"confirmed":true}`))
	msg = <-results
	assert.Contains(t, msg, "approved but failed: "+CodeUpstreamFailed)
	assert.Contains(t, msg, "订单已关闭")
	assert.Len(t, fa.taken(), 1)

	id = pay()
	current = nil
	assert.False(t, e.c.assistantToolSet(e.ctx, e.row(conv.ID), false).Alipay)
	e.c.UIAnswered(e.ctx, conv.ID, id, json.RawMessage(`{"confirmed":true}`))
	assert.Contains(t, <-results, "approved but failed: "+CodeNotAvailable)
	assert.Empty(t, fa.taken(), "待确认期间停用后不再提交")
}
