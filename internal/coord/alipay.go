package coord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/alipay"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 支付宝（只给 Bots）：控制面本机以专用 HOME 运行支付宝官方的 alipay-bot CLI（internal/alipay），所有 Bot 共用主人开通的
// 一个 AI 钱包。开通、绑定、查询直接执行；付款（alipay_pay）在主人亲发的回合里直接提交，支付宝可能直接完成，也可能要
// 主人扫码 / 确认（Oryn 不校验、不限制金额），结果作为工具结果返回；自动回合里先在对话里挂确认卡，主人批准后才提交，结果以自动消息回到
// 对话。CLI 写出的二维码存进这个对话的文件库，结果里以协调宿主沙箱路径的 Markdown 图片给出。按支付宝的输出契约，非 JSON
// 的对客文本由 Bot 逐字转给主人；JSON 结果只给 Bot 判断状态，不对主人展示。
// 只做收银台付款；HTTP 402（付费 API）不在这里。

const (
	ToolAlipayWallet        = "alipay_wallet"
	ToolAlipayPay           = "alipay_pay"
	ToolAlipayPaymentStatus = "alipay_payment_status"
)

// Alipay 是 alipay-bot 的调用（*alipay.Client 实现）。
type Alipay interface {
	WalletStatus(ctx context.Context) (alipay.Output, error)
	OpenWallet(ctx context.Context, code string) (alipay.Output, error)
	BindWallet(ctx context.Context, code string) (alipay.Output, error)
	ManageWallet(ctx context.Context) (alipay.Output, error)
	Pay(ctx context.Context, sessionID, link, summary string) (alipay.Output, error)
	PaymentStatus(ctx context.Context, orderNo, link string) (alipay.Output, error)
}

// SetAlipay 设置支付宝客户端的提供函数。须在服务对外可用之前调用。
func (s *Service) SetAlipay(a func() Alipay) { s.alipay = a }

func (s *Service) currentAlipay() Alipay {
	if s.alipay == nil {
		return nil
	}
	return s.alipay()
}

const (
	// alipayLinkMax 是收银台链接或订单串的长度上限。
	alipayLinkMax = 4096
	// alipaySummaryMax 是付款意图的字数上限（与支付宝 MCP 的 intentSummary 一致）。
	alipaySummaryMax = 2048
	// alipayCodeMax 是开通口令、授权码、订单号的长度上限。
	alipayCodeMax = 128
)

// alipayGuide 是 alipay 组的用法。
const alipayGuide = `Alipay:
- Payments go through the owner's Alipay AI wallet, shared by all of the owner's bots. alipay_wallet with action "status" tells whether it is open; "open" returns a link and QR code the owner scans or opens in Alipay to turn it on; once the owner says it is done, check "status" again. Only if Alipay gave the owner a 6-digit authorization code, pass it with action "bind". "manage" returns Alipay's entry for managing or closing it.
- To pay, call alipay_pay with the merchant's Alipay cashier link (cashier*.alipay.com, excashier.alipay.com, qr.alipay.com and the like) or order string exactly as the merchant gave it, and a one-line summary: "服务内容：…，支付金额：¥…，支付对象：…" (write 未明确 for what you do not know; keep the currency as shown). Pay only when the owner asked for this purchase. In a turn the owner started, it is submitted to Alipay right away and the result comes back to you: Alipay may complete the payment at once or ask the owner to scan or confirm; Oryn does not check or limit the amount. In other turns the owner confirms in Oryn first and the result arrives as an automatic message. Never pay again because a result is slow or unclear: query it with alipay_payment_status.
- Each result says whether it is text for the owner or a JSON status. Text for the owner: send it once, character for character, with every link and order number intact, and add the QR images it comes with (Markdown images with ~/library paths); your own words go outside it. JSON status: read code, message, status and reason, and tell the owner the state in a few words (on, waiting for Alipay authorization, not on, query failed); never show the JSON, codes or credential names.
- Query a payment with the order number or query number from its result (orderNo), or with the link under 支付方式 when there is no number.`

func alipayToolDefs() []apigen.OmpFrame {
	return []apigen.OmpFrame{
		tool(ToolAlipayWallet, "Check, open, bind or manage the owner's Alipay AI wallet that pays for your purchases.", obj{
			"action": enum(`"status", "open", "bind" or "manage".`, "status", "open", "bind", "manage"),
			"code":   str("For bind: the 6-digit authorization code Alipay gave the owner. For open: an enrollment code (开通口令) the owner gave you, if any."),
		}, "action"),
		tool(ToolAlipayPay, "Pay at a merchant's Alipay cashier with the owner's Alipay AI wallet. In a turn the owner started it is submitted to Alipay at once and the result comes back here; Alipay may complete it right away or ask the owner to scan or confirm. In other turns the owner confirms in Oryn first and the result arrives as an automatic message.", obj{
			"paymentLink":   str("The merchant's Alipay cashier link or order string, exactly as given."),
			"intentSummary": str("One line: 服务内容：…，支付金额：¥…，支付对象：…"),
			"amount":        str("Optional amount in CNY for the owner's preview only, e.g. 128.00. Omit if unknown."),
		}, "paymentLink", "intentSummary"),
		tool(ToolAlipayPaymentStatus, "Check the result of an Alipay payment.", obj{
			"orderNo":     str("Order number (订单号) or query number (查询单号) from the payment result."),
			"paymentLink": str("The link under 支付方式 in the payment result; only when there is no number."),
		}),
	}
}

var alipayAmount = regexp.MustCompile(`^\d{1,9}(\.\d{1,2})?$`)

// alipayPayArgs 是 alipay_pay 确认卡的执行参数。
type alipayPayArgs struct {
	Link    string `json:"link"`
	Summary string `json:"summary"`
}

// alipayTool 执行支付宝的三个工具（只给全局助手）。
func (s *Service) alipayTool(ctx context.Context, tc toolCtx) threads.HostToolResult {
	c := tc.HostToolCall
	if c.Kind != threads.KindAssistant {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	client := s.currentAlipay()
	if client == nil {
		return failResult(errf(CodeNotAvailable, "Alipay is not set up on this Oryn"))
	}
	var a struct {
		Action        string          `json:"action"`
		Code          string          `json:"code"`
		PaymentLink   string          `json:"paymentLink"`
		IntentSummary string          `json:"intentSummary"`
		Amount        json.RawMessage `json:"amount"`
		OrderNo       string          `json:"orderNo"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	code, link, orderNo := strings.TrimSpace(a.Code), strings.TrimSpace(a.PaymentLink), strings.TrimSpace(a.OrderNo)
	if !alipayToken(code) || !alipayToken(orderNo) {
		return failResult(errf(CodeInvalid, "code and orderNo are single words of at most %d characters", alipayCodeMax))
	}
	if len(link) > alipayLinkMax || strings.ContainsAny(link, "\r\n") {
		return failResult(errf(CodeInvalid, "paymentLink is one line of at most %d bytes", alipayLinkMax))
	}
	var out alipay.Output
	var err error
	switch c.Name {
	case ToolAlipayWallet:
		switch a.Action {
		case "status":
			out, err = client.WalletStatus(ctx)
		case "open":
			out, err = client.OpenWallet(ctx, code)
		case "bind":
			if code == "" {
				return failResult(errf(CodeInvalid, "code is required for bind"))
			}
			out, err = client.BindWallet(ctx, code)
		case "manage":
			out, err = client.ManageWallet(ctx)
		default:
			return failResult(errf(CodeInvalid, `action must be "status", "open", "bind" or "manage"`))
		}
	case ToolAlipayPay:
		summary, verr := alipayPayCheck(link, a.IntentSummary)
		if verr != nil {
			return failResult(verr)
		}
		if !c.OwnerTurn {
			v, err := s.requestAlipayPay(ctx, tc, link, summary, a.Amount)
			if err != nil {
				return failResult(err)
			}
			return threads.HostToolResult{Text: jsonText(v), Details: v}
		}
		// 主人亲发的回合：不再在 Oryn 里另出确认卡，直接提交；支付宝可能直接完成，也可能要主人扫码 / 确认
		out, err = client.Pay(ctx, c.ThreadID, link, summary)
		auditErr := err
		if auditErr == nil && out.Failed {
			auditErr = errf(CodeUpstreamFailed, "Alipay did not accept the payment")
		}
		s.audit(ctx, c.Kind, c.ThreadID, true, ToolAlipayPay, "alipay", "", summary, auditErr)
	case ToolAlipayPaymentStatus:
		if (orderNo == "") == (link == "") {
			return failResult(errf(CodeInvalid, "give exactly one of orderNo and paymentLink"))
		}
		out, err = client.PaymentStatus(ctx, orderNo, link)
	}
	if err != nil {
		return failResult(errf(CodeUpstreamFailed, "%s", err.Error()))
	}
	text := s.alipayText(ctx, c.ThreadID, out)
	return threads.HostToolResult{Text: text, IsError: out.Failed}
}

// alipayToken 报告 v 是不是空串或不含空白、不超过 alipayCodeMax 的一个词。
func alipayToken(v string) bool {
	return len(v) <= alipayCodeMax && !strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' })
}

// alipayPayCheck 校验付款参数，返回压成一行的付款意图。
func alipayPayCheck(link, summary string) (string, error) {
	summary = oneLineText(summary)
	switch {
	case link == "":
		return "", errf(CodeInvalid, "paymentLink is required")
	case summary == "":
		return "", errf(CodeInvalid, "intentSummary is required")
	case utf8.RuneCountInString(summary) > alipaySummaryMax:
		return "", errf(CodeInvalid, "intentSummary is limited to %d characters", alipaySummaryMax)
	}
	return summary, nil
}

// requestAlipayPay 给自动回合里的付款挂确认卡（参数已经 alipayPayCheck 校验）。
func (s *Service) requestAlipayPay(ctx context.Context, tc toolCtx, link, summary string, rawAmount json.RawMessage) (any, error) {
	card := &confirmCard{Kind: cardAlipayPay, Object: summary, Reason: reasonPayment, Facts: fact("paymentLink", link)}
	var amount string
	if json.Unmarshal(rawAmount, &amount) == nil && alipayAmount.MatchString(amount) {
		card.Amount = &cardAmount{Value: amount, Currency: "CNY"}
	}
	body := "用你的支付宝 AI 钱包付款。\n\n" + summary + "\n\n付款链接：" + link + "\n\n支付宝可能还会要你在支付宝里再确认一次。"
	if s.st.OwnerEnglish(ctx) {
		body = "Pay with your Alipay AI wallet.\n\n" + summary + "\n\nPayment link: " + link + "\n\nAlipay may still ask you to confirm in the Alipay app."
	}
	return s.requestConfirm(ctx, tc, confirmReq{
		Action: ToolAlipayPay, Target: "alipay", TargetLabel: "Alipay",
		Title:   "Pay with Alipay: " + truncRunes(summary, 120) + "?",
		Summary: body,
		Args:    alipayPayArgs{Link: link, Summary: summary},
		Card:    card,
	})
}

// confirmAlipayPay 是 alipay_pay 的确认执行函数：主人批准后提交付款，会话标识用发起的对话。支付宝的业务失败以
// upstream_failed 记，说明原样随结果消息回到对话。
func (s *Service) confirmAlipayPay(ctx context.Context, row db.AssistantConfirmation, raw json.RawMessage) (string, error) {
	client := s.currentAlipay()
	if client == nil {
		return "", errf(CodeNotAvailable, "支付宝已停用")
	}
	var a alipayPayArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		return "", err
	}
	out, err := client.Pay(ctx, row.ThreadID, a.Link, a.Summary)
	if err != nil {
		return "", errf(CodeUpstreamFailed, "%s", err.Error())
	}
	text := s.alipayText(ctx, row.ThreadID, out)
	if out.Failed {
		return text, errf(CodeUpstreamFailed, "Alipay did not accept the payment")
	}
	return text, nil
}

// alipayText 是交给 Bot 的支付宝结果：CLI 的原文，二维码存进对话 threadID 的文件库后以沙箱路径的 Markdown 图片接在末尾；
// 存不了时说明一句（原文里的链接仍可用）。按支付宝的输出契约区分两种：结果以 JSON 结尾时是给 Bot 判断的状态，不对主人
// 展示；其余是对客文本，由 Bot 逐字转达。
func (s *Service) alipayText(ctx context.Context, threadID string, out alipay.Output) string {
	var b strings.Builder
	if alipayJSON(out.Text) {
		b.WriteString("Alipay's status (JSON, for you only: tell the owner the state in a few words, do not show it):\n\n")
	} else {
		b.WriteString("Alipay's text for the owner (send it character for character):\n\n")
	}
	b.WriteString(cmp.Or(out.Text, "(no text)"))
	if len(out.Images) == 0 {
		return b.String()
	}
	paths, err := s.saveAlipayImages(ctx, threadID, out.Images)
	if err != nil {
		fmt.Fprintf(&b, "\n\n(The QR code could not be saved: %s. The link above still works.)", errMessage(err))
		return b.String()
	}
	for _, p := range paths {
		fmt.Fprintf(&b, "\n\n![Alipay QR code](%s)", p)
	}
	return b.String()
}

// alipayJSON 报告 CLI 输出是不是以 JSON 结果结尾（钱包状态之类；前面可能有更新提示等诊断行）。契约只看最后一段 JSON。
func alipayJSON(text string) bool {
	text = strings.TrimSpace(text)
	if !strings.HasSuffix(text, "}") {
		return false
	}
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] == '{' && (i == 0 || text[i-1] == '\n') && json.Valid([]byte(text[i:])) {
			return true
		}
	}
	return false
}

// saveAlipayImages 把图片存进对话 threadID 的文件库、同步到它的协调宿主，返回沙箱路径。
func (s *Service) saveAlipayImages(ctx context.Context, threadID string, imgs []alipay.Image) ([]string, error) {
	if err := s.libraryReady(); err != nil {
		return nil, err
	}
	convOrb, err := s.conversationOrb(ctx, threadID)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(imgs))
	for _, img := range imgs {
		f, err := s.lib.Put(ctx, library.PutParams{
			Name: img.Name, ThreadID: threadID, Scope: library.ScopeConversation, Source: library.SourceAssistant,
			R: bytes.NewReader(img.Data),
		})
		if err != nil {
			return nil, libErr(err)
		}
		paths = append(paths, library.SandboxPath(f))
	}
	s.syncLibrary(ctx, convOrb)
	return paths, nil
}
