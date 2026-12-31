package coord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/textdiff"
)

// 确认卡的结构化卡面（帧 `oryn.card`）：客户端按语言包把它写成一句说明、一句出卡原因与可折叠的详情，时间按主人的
// 时区显示。帧的 title / message 是同样意思的纯文本，按主人的界面语言写：通知、系统推送与第三方渠道只看这两项。

// 卡面的动作种类（语言包 assistant.card.kind.<kind>）。
const (
	cardScheduleCreate = "schedule_create"
	cardScheduleUpdate = "schedule_update"
	cardScheduleDelete = "schedule_delete"
	cardItemUpdate     = "item_update"
	cardAlipayPay      = "alipay_pay"
	cardAPICall        = "api_call"
	cardConfigPut      = "config_put"
	cardConfigDelete   = "config_delete"
	cardUpdateProfile  = "update_profile"
	cardWriteSkill     = "write_skill"
	cardDeleteSkill    = "delete_skill"
	cardCreateBot      = "create_bot"
	cardArchiveBot     = "archive_bot"
	cardCreateRoom     = "create_room"
	cardSetRoomMembers = "set_room_members"
)

// 出卡的原因码（语言包 assistant.card.reason.<reason>）。
const (
	reasonUnattended    = "unattended"            // 不是主人发起的回合（定时、回报、触发规则）
	reasonDeletion      = "deletion"              // 删除，无法撤销
	reasonForceClose    = "force_close"           // 事项还有未收尾的关联工作，强制关闭
	reasonCancelOwner   = "cancel_owner_item"     // 取消主人建的事项
	reasonReopenOwner   = "reopen_owner_canceled" // 重开主人取消的事项
	reasonPayment       = "payment"               // 付款
	reasonAPISensitive  = "api_sensitive"         // 策略表里定为 confirm 的接口操作
	reasonAPICondition  = "api_condition"         // 写操作的请求体命中了要确认的条件（ConfirmWhen）
	reasonAgentConfig   = "agent_config"          // 改全局 Agent 配置
	reasonRoom          = "room"                  // 建房间、调成员每次都要批准
	reasonDemonstration = "demonstration"         // 从演示录像学来的技能
)

type cardTarget struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
}

type cardEffect struct {
	Count   int      `json:"count"`
	Unit    string   `json:"unit"`
	Samples []string `json:"samples,omitempty"`
}

func (e *cardEffect) add(name string) {
	e.Count++
	if len(e.Samples) < 4 {
		if sample := truncRunes(oneLineText(name), 80); sample != "" {
			e.Samples = append(e.Samples, sample)
		}
	}
}

// cardAmount 仅供展示，来自 Bot，不是支付机构核实的金额。
type cardAmount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

// confirmCard 是确认卡的结构化卡面。
type confirmCard struct {
	// Kind 是动作种类（card* 常量）。
	Kind    string      `json:"kind"`
	Op      string      `json:"op,omitempty"`
	Target  *cardTarget `json:"target,omitempty"`
	Effect  *cardEffect `json:"effect,omitempty"`
	Recover string      `json:"recover,omitempty"`
	Amount  *cardAmount `json:"amount,omitempty"`
	// FullTextUnavailable 与仅通知摘要被截短不同：即使打开对话也没有全文。
	FullTextUnavailable bool `json:"fullTextUnavailable,omitempty"`
	// Object 是对象的显示名：定时名、`#8 标题`、付款意图、接口操作、配置文件路径……
	Object string `json:"object,omitempty"`
	// At 是动作涉及的时刻（UTC 毫秒），如一次性定时的触发时间；0 = 无。
	At int64 `json:"at,omitempty"`
	// Repeat 是重复定时的规则（cron 表达式或间隔）；TZ 是定时的时区（空 = 主人的时区）。
	Repeat string `json:"repeat,omitempty"`
	TZ     string `json:"tz,omitempty"`
	// Reason 是出卡的原因码（reason* 常量）。
	Reason string `json:"reason,omitempty"`
	// Facts 是卡面上的键值（语言包 assistant.card.fact.<key>；值在语言包 assistant.card.value.<key>.<value> 有译文时显示译文）。
	Facts []confirmFact `json:"facts,omitempty"`
	// Params 是参数或提示词全文（可折叠的「详情」；空 = 客户端用帧的 message）。
	Params string `json:"params,omitempty"`
	// ParamsTruncated 为真时 Params 或 Facts 里有放不下的、不是全文，卡片要写明内容不完整。
	ParamsTruncated bool `json:"paramsTruncated,omitempty"`
	// SummaryTruncated 为真时帧的 message 不是全文：通知只看得到它，要写明没显示全；卡面自己有全部键值，不受影响。
	SummaryTruncated bool `json:"summaryTruncated,omitempty"`
	// Deadline（UTC 毫秒）非零时，到这一刻仍未批准的卡提前过期、不执行（如一次性定时的触发时间）。由 requestConfirm 填写。
	Deadline int64 `json:"deadline,omitempty"`
	// Diff 是改文件的前后对比（密钥类值已打码）。
	Diff *confirmDiff `json:"diff,omitempty"`
}

// cardTitlesZH 是中文的帧标题，与语言包 assistant.card.title 同一句（TestConfirmCardZhStrings 核对）；%s 是对象名。
var cardTitlesZH = map[string]string{
	cardScheduleCreate: "允许 Bot 新建定时「%s」？",
	cardScheduleUpdate: "允许 Bot 修改定时「%s」？",
	cardScheduleDelete: "允许 Bot 删除定时「%s」？",
	cardItemUpdate:     "允许 Bot 改事项「%s」？",
	cardAlipayPay:      "允许 Bot 用支付宝付款？",
	cardAPICall:        "允许 Bot 执行「%s」？",
	cardConfigPut:      "允许 Bot 修改 Agent 配置文件 %s？",
	cardConfigDelete:   "允许 Bot 删除 Agent 配置文件 %s？",
	cardUpdateProfile:  "允许 Bot 修改自己的身份？",
	cardWriteSkill:     "允许 Bot 保存自己的技能「%s」？",
	cardDeleteSkill:    "允许 Bot 删除自己的技能「%s」？",
	cardCreateBot:      "允许 Bot 新建专职 Bot「%s」？",
	cardArchiveBot:     "允许 Bot 归档专职 Bot「%s」？",
	cardCreateRoom:     "允许 Bot 建群聊房间「%s」？",
	cardSetRoomMembers: "允许 Bot 调整房间「%s」的成员？",
}

// titleZH 是卡面的中文标题；种类没有中文标题时为空。
func (c *confirmCard) titleZH() string {
	return strings.ReplaceAll(cardTitlesZH[c.Kind], "%s", c.Object)
}

// confirmParamsMax 是卡面详情（参数、提示词全文）的字数上限；技能正文最长 64 KiB，放得下全文。
const confirmParamsMax = 64 << 10

// oldParamsMax、oldFactMax 是旧版的上限；确认正文里的长键值现在仍只放 oldFactMax 字。
const (
	oldParamsMax = 8000
	oldFactMax   = 1500
)

// cut 报告卡面不是全文。旧版截断时不标明：升级前留下的卡刚好到旧上限的，当作看不全。
func (c *confirmCard) cut() bool {
	return c.ParamsTruncated || utf8.RuneCountInString(c.Params) == oldParamsMax ||
		slices.ContainsFunc(c.Facts, func(f confirmFact) bool { return utf8.RuneCountInString(f.Value) == oldFactMax })
}

// withParams 填上参数全文；太长放不下时截断并标明。
func (c *confirmCard) withParams(s string) *confirmCard {
	c.Params = truncRunes(s, confirmParamsMax)
	c.ParamsTruncated = c.Params != s
	return c
}

// longFact 加一项可能很长的键值，卡面给全文；空的不加。确认正文里它只有前 oldFactMax 字，超过时标明正文没写全。
func (c *confirmCard) longFact(key, value string) *confirmCard {
	v := truncRunes(value, confirmParamsMax)
	c.Facts = append(c.Facts, fact(key, v)...)
	c.ParamsTruncated = c.ParamsTruncated || v != value
	c.SummaryTruncated = c.SummaryTruncated || utf8.RuneCountInString(value) > oldFactMax
	return c
}

// confirmFact 是卡面上的一项键值。Code 非空时客户端优先显示语言包 assistant.card.value.<key>.<code>（Value 是英文原文
// 或占位，没有译文时显示它）。
type confirmFact struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	Code  string `json:"code,omitempty"`
	// Nums 是译文里要填的数
	Nums map[string]int `json:"nums,omitempty"`
}

// confirmDiff 是一个文本文件的改动：Unified 是统一 diff（带 `@@` 分段头，3 行上下文）。Created / Deleted 分别表示
// 文件原本不存在、要删除；Omitted 表示文件太大或不是文本，只给字节数。
type confirmDiff struct {
	Path    string `json:"path"`
	Unified string `json:"unified,omitempty"`
	Created bool   `json:"created,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
	Omitted bool   `json:"omitted,omitempty"`
	Before  int    `json:"beforeBytes"`
	After   int    `json:"afterBytes"`
}

// fact 是一项键值；值为空时返回 nil（调用方 append 展开）。
func fact(key, value string) []confirmFact {
	if value == "" {
		return nil
	}
	return []confirmFact{{Key: key, Value: value}}
}

// ---- 改文件的前后对比 ----

const (
	// diffFileMax 是参与对比的单个文件上限；更大的只给字节数。
	diffFileMax = 256 << 10
	// redactedMark / redactedChanged 是打码后的值：改动前后都有、值变了的密钥写 redactedChanged。
	redactedMark    = "***"
	redactedChanged = "*** (changed)"
)

// configDiff 对比配置文件 path 改动前后的内容（before == nil 表示原本不存在，after == nil 表示删除），密钥类值先打码。
func configDiff(path string, before, after []byte) *confirmDiff {
	d := &confirmDiff{Path: path, Created: before == nil, Deleted: after == nil, Before: len(before), After: len(after)}
	if len(before) > diffFileMax || len(after) > diffFileMax || !utf8.Valid(before) || !utf8.Valid(after) {
		d.Omitted = true
		return d
	}
	b, a := redactConfig(path, before, after)
	d.Unified = textdiff.Unified(b, a)
	return d
}

// ---- 打码 ----

// secretKeyRe 认出值是密钥的键名（不分大小写）：token、secret、password、apiKey、Authorization、Cookie、私钥……
// 以 key 结尾的键（apiKey、accessKey、private_key）一并算上。
var secretKeyRe = regexp.MustCompile(`(?i)(token|secret|passw(or)?d|passphrase|authorization|cookie|credential|bearer|key$)`)

// envRefRe 是对环境变量或密钥库的引用（`${NAME}`、`$NAME`、`{{secret.x}}`）：不是密钥本身，原样显示。
var envRefRe = regexp.MustCompile(`^(\$\{?[A-Za-z_][A-Za-z0-9_.]*\}?|\{\{[^{}]+\}\})$`)

// bearerRe 是文本里的 `Bearer <令牌>` / `Basic <凭据>`。
var bearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)

// secretLineRe 是 `key: value`、`key = value`、`"key": value` 形式的一行（YAML、TOML、.env、Markdown 等文本）。
var secretLineRe = regexp.MustCompile(`^(\s*(?:-\s+)?(?:export\s+)?["']?)([A-Za-z0-9_.-]+)(["']?\s*[:=]\s*)(.*?)(\s*,?\s*)$`)

// redactConfig 给改动前后的文件内容打码，返回显示用的文本。JSON 文件逐键打码并缩进排版（改动前后同一路径上的值
// 变了时写 redactedChanged）；其余文本按 `键: 值` 行打码，并抹掉行内的 Bearer / Basic 凭据。
func redactConfig(path string, before, after []byte) (string, string) {
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		bv, bok := decodeJSONDoc(before)
		av, aok := decodeJSONDoc(after)
		if (before == nil || bok) && (after == nil || aok) {
			old := map[string]string{}
			b := ""
			if before != nil {
				b = prettyJSON(redactJSON(bv, "", old, nil))
			}
			a := ""
			if after != nil {
				a = prettyJSON(redactJSON(av, "", nil, old))
			}
			return b, a
		}
	}
	old := map[string]string{}
	b := redactLines(string(before), old, nil)
	return b, redactLines(string(after), nil, old)
}

func decodeJSONDoc(b []byte) (any, bool) {
	if b == nil {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	return v, true
}

func prettyJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return buf.String()
}

// redactJSON 把 v 里键名像密钥的值换成打码标记。record 非 nil 时记下各路径上的原值；compare 非 nil 时与之比较，
// 同一路径上原值不同则写 redactedChanged。
func redactJSON(v any, path string, record, compare map[string]string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			p := path + "/" + k
			if secretKeyRe.MatchString(k) {
				out[k] = redactSecret(val, p, record, compare)
				continue
			}
			out[k] = redactJSON(val, p, record, compare)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = redactJSON(val, fmt.Sprintf("%s/%d", path, i), record, compare)
		}
		return out
	}
	return v
}

// redactSecret 打码一个密钥键下的值：空串、布尔、数字与变量引用原样保留，对象与数组整个打码。
func redactSecret(v any, path string, record, compare map[string]string) any {
	switch t := v.(type) {
	case string:
		if t == "" || envRefRe.MatchString(t) {
			return t
		}
	case map[string]any:
		if len(t) == 0 {
			return t
		}
	case []any:
		if len(t) == 0 {
			return t
		}
	default:
		return v
	}
	raw := jsonText(v)
	return redactedFor(raw, path, record, compare)
}

func redactedFor(raw, path string, record, compare map[string]string) string {
	if record != nil {
		record[path] = raw
	}
	if compare != nil {
		if prev, ok := compare[path]; ok && prev != raw {
			return redactedChanged
		}
	}
	return redactedMark
}

// redactLines 按行打码文本：`键: 值` 行里键名像密钥、值不是空也不是变量引用的，值换成打码标记（同名键第 n 次出现
// 作为同一路径比较）；任何一行里的 Bearer / Basic 凭据换成 `Bearer ***`。
func redactLines(text string, record, compare map[string]string) string {
	if text == "" {
		return ""
	}
	seen := map[string]int{}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if m := secretLineRe.FindStringSubmatch(l); m != nil && secretKeyRe.MatchString(m[2]) {
			val := strings.Trim(m[4], `"'`)
			if val != "" && !envRefRe.MatchString(val) && val != "|" && val != ">" {
				seen[m[2]]++
				p := fmt.Sprintf("%s#%d", m[2], seen[m[2]])
				lines[i] = m[1] + m[2] + m[3] + redactedFor(m[4], p, record, compare) + m[5]
				continue
			}
		}
		lines[i] = bearerRe.ReplaceAllString(l, "$1 "+redactedMark)
	}
	return strings.Join(lines, "\n")
}
