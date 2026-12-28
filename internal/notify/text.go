package notify

import (
	"strings"

	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// 渠道消息的固定文案（M5 计划 3.2）：键 → 语言 → 文本。Web Push 与应用内通知的固定文案由前端按界面语言渲染。
var texts = map[string]map[string]string{
	"untitled":          {"zh-CN": "未命名线程", "en": "Untitled thread"},
	"done":              {"zh-CN": "回合已完成", "en": "Turn finished"},
	"input":             {"zh-CN": "等待你的回答", "en": "Waiting for your answer"},
	"plan":              {"zh-CN": "计划等待批准", "en": "Plan awaiting approval"},
	"error":             {"zh-CN": "线程出错", "en": "Thread failed"},
	"budget":            {"zh-CN": "预算告警", "en": "Budget alert"},
	"replyHint":         {"zh-CN": "回复这条消息即可把文字发给该线程。", "en": "Reply to this message to send text to the thread."},
	"noThread":          {"zh-CN": "这条通知不属于任何线程，不能回复。", "en": "This notification isn't tied to a thread, so it can't be replied to."},
	"answerHint":        {"zh-CN": "点按钮，或回复选项编号 / 文字作答。", "en": "Tap a button, or reply with an option number or text."},
	"needWeb":           {"zh-CN": "这个请求需要在 Oryn 网页里作答。", "en": "Answer this request in the Oryn web app."},
	"needDesktop":       {"zh-CN": "请在电脑上打开线程，完成桌面操作。", "en": "Open the thread on your computer to complete the desktop action."},
	"gateAsk":           {"zh-CN": "想在 Oryn 外操作：", "en": "Wants to act outside Oryn: "},
	"highRisk":          {"zh-CN": "⚠️ 高风险", "en": "⚠️ High risk"},
	"needPick":          {"zh-CN": "同时有几件写得一样，打开对话看清是哪一件再批。", "en": "Several requests look the same. Open the thread to see which one this is."},
	"partial":           {"zh-CN": "内容不完整，打开对话看全文。", "en": "This isn't the full content. Open the thread to read it all."},
	"incomplete":        {"zh-CN": "内容不完整。", "en": "This isn't the full content."},
	"linked":            {"zh-CN": "已绑定 Oryn 通知。", "en": "Linked to Oryn notifications."},
	"notLinked":         {"zh-CN": "绑定码无效或已过期，请在 Oryn 设置页重新生成。", "en": "Invalid or expired link code. Generate a new one in Oryn settings."},
	"sent":              {"zh-CN": "已发送。", "en": "Sent."},
	"notSent":           {"zh-CN": "没有确认送到，也没有自动重发。对话里暂时看不到，不等于没有送到：重发之前先看看对话和执行结果，免得做两遍。内容在这个线程的输入框上方。", "en": "Not confirmed as delivered, and not sent again. The text is above the thread's message box; it may have arrived without showing yet, so check the conversation and the results before sending it again."},
	"answered":          {"zh-CN": "已作答。", "en": "Answered."},
	"answeredElsewhere": {"zh-CN": "已在别处作答。", "en": "Already answered elsewhere."},
	"expired":           {"zh-CN": "已过期，没有执行。", "en": "Expired. Nothing was run."},
	"failed":            {"zh-CN": "失败", "en": "Failed"},
	"testTitle":         {"zh-CN": "Oryn 测试通知", "en": "Oryn test notification"},
	"yes":               {"zh-CN": "是", "en": "Yes"},
	"no":                {"zh-CN": "否", "en": "No"},
}

// text 返回 key 在 locale 下的文案；未知语言回落到 zh-CN。
func text(locale, key string) string {
	m := texts[key]
	if v, ok := m[locale]; ok {
		return v
	}
	return m[defaultLocale]
}

const defaultLocale = "zh-CN"

// gateText 把守门人卡的英文标题开头换成 locale 的说法；别的文字原样返回。
func gateText(locale, s string) string {
	if what, ok := strings.CutPrefix(s, uiprompt.GateTitle); ok {
		return text(locale, "gateAsk") + what
	}
	return s
}
