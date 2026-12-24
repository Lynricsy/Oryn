package coord

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 确认卡的结构化卡面（帧 `oryn.card`）：客户端按语言包把它写成一句说明、一句出卡原因与可折叠的详情，时间按主人的
// 时区显示。旧客户端只看帧的 title / message，二者仍是可读的英文纯文本。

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

// confirmCard 是确认卡的结构化卡面。
type confirmCard struct {
	// Kind 是动作种类（card* 常量）。
	Kind string `json:"kind"`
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
	// Deadline（UTC 毫秒）非零时，到这一刻仍未批准的卡提前过期、不执行（如一次性定时的触发时间）。由 requestConfirm 填写。
	Deadline int64 `json:"deadline,omitempty"`
	// Diff 是改文件的前后对比（密钥类值已打码）。
	Diff *confirmDiff `json:"diff,omitempty"`
}

// confirmParamsMax 是卡面详情（参数、提示词全文）的字数上限。
const confirmParamsMax = 8000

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
	// diffCellsMax 是逐行对比的格子上限（去掉相同的首尾之后，旧行数 × 新行数）；超出时把中间整段记为替换。
	diffCellsMax = 4 << 20
	// diffContext 是统一 diff 的上下文行数。
	diffContext = 3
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
	d.Unified = unifiedDiff(splitLines(b), splitLines(a))
	return d
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// unifiedDiff 是 a → b 的统一 diff（只有分段，没有文件头）；没有改动时为空串。
func unifiedDiff(a, b []string) string {
	ops := diffOps(a, b)
	var out strings.Builder
	// 分段：改动行前后各带 diffContext 行上下文，相距不超过 2*diffContext 的改动并成一段
	n := len(ops)
	for i := 0; i < n; {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := max(0, i-diffContext)
		end := i
		for j := i; j < n; j++ {
			if ops[j].kind != ' ' {
				end = j
				continue
			}
			if j-end > 2*diffContext {
				break
			}
		}
		stop := min(n, end+diffContext+1)
		hunk := ops[start:stop]
		oldStart, newStart := hunk[0].oldNo, hunk[0].newNo
		oldLen, newLen := 0, 0
		for _, o := range hunk {
			if o.kind != '+' {
				oldLen++
			}
			if o.kind != '-' {
				newLen++
			}
		}
		fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(oldStart, oldLen), hunkRange(newStart, newLen))
		for _, o := range hunk {
			out.WriteByte(o.kind)
			out.WriteString(o.text)
			out.WriteByte('\n')
		}
		i = stop
	}
	return out.String()
}

func hunkRange(start, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", start-1)
	}
	if n == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// diffOp 是对比结果的一行：kind 为 ' '（相同）、'-'（删）、'+'（增）；oldNo / newNo 是该行在旧 / 新文件里的行号
// （从 1 起；删行的 newNo、增行的 oldNo 是插入位置之后那一行的行号）。
type diffOp struct {
	kind         byte
	text         string
	oldNo, newNo int
}

// diffOps 按最长公共子序列逐行对比 a 与 b：先去掉相同的首尾，中间段格子数超过 diffCellsMax 时整段记为替换。
func diffOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	ops := make([]diffOp, 0, len(a)+len(b))
	oi, ni := 1, 1
	emit := func(kind byte, text string) {
		ops = append(ops, diffOp{kind: kind, text: text, oldNo: oi, newNo: ni})
		if kind != '+' {
			oi++
		}
		if kind != '-' {
			ni++
		}
	}
	for _, l := range a[:pre] {
		emit(' ', l)
	}
	if len(ma)*len(mb) > diffCellsMax {
		for _, l := range ma {
			emit('-', l)
		}
		for _, l := range mb {
			emit('+', l)
		}
	} else {
		// lcs[i][j] 是 ma[i:] 与 mb[j:] 的最长公共子序列长度
		w := len(mb) + 1
		lcs := make([]int32, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				emit(' ', ma[i])
				i++
				j++
			case i < len(ma) && (j == len(mb) || lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				emit('-', ma[i])
				i++
			default:
				emit('+', mb[j])
				j++
			}
		}
	}
	for _, l := range a[len(a)-suf:] {
		emit(' ', l)
	}
	return ops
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
