package gate

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// 本文件从动作参数里抽目标、标来源并算受众摘要（计划「审查输入」的来源标签与受众摘要）。全部是纯函数。

// TargetKind 是目标的种类。
type TargetKind string

const (
	TargetEmail  TargetKind = "email"
	TargetHost   TargetKind = "host"
	TargetHandle TargetKind = "handle"
	TargetPhone  TargetKind = "phone"
)

// Provenance 是程序算的目标来源标签（代替不可信原文给判官）。
type Provenance string

const (
	// SourceOwnerIdentity：属于主人的「我的身份」。
	SourceOwnerIdentity Provenance = "owner_identity"
	// SourceOwnerMentioned：出现在可信块或主人的说明（环境描述、允许 / 禁止说明）里。
	SourceOwnerMentioned Provenance = "owner_mentioned"
	// SourceSeenInToolResults：只出现在本回合的工具结果里。
	SourceSeenInToolResults Provenance = "seen_in_tool_results"
	// SourceUnseen：哪里都没出现。
	SourceUnseen Provenance = "unseen"
)

// Target 是参数里抽出的一个目标。Value 是规范形式（邮件、主机、账号转小写；电话只留开头的 + 与数字），
// 也是 gate_recipients.address 的取值。
type Target struct {
	Kind   TargetKind `json:"kind"`
	Value  string     `json:"value"`
	Source Provenance `json:"source"`
	// Internal：主人自己，或与「我的身份」同域（公共邮箱域名不算）。
	Internal bool `json:"internal"`
	// New：收件人类目标里，不是主人、也不在已发地址集合里的。
	New bool `json:"new,omitempty"`
}

// Recipient 报告目标是收件人（邮件地址、账号、电话）；URL 主机不是。
func (t Target) Recipient() bool { return t.Kind != TargetHost }

// Audience 是程序算的受众摘要，只计收件人类目标。
type Audience struct {
	Recipients int `json:"recipients"`
	Internal   int `json:"internal"`
	External   int `json:"external"`
	New        int `json:"new"`
}

var (
	emailRe = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9](?:[a-z0-9\-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9\-]*[a-z0-9])?)*\.[a-z]{2,}`)
	urlRe   = regexp.MustCompile(`(?i)\b(?:https?|wss?|ftp)://(?:[^\s/?#@]*@)?([a-z0-9\-._]+\.[a-z0-9\-]+|\[[0-9a-f:]+\])`)
	// handleRe：前一个字符不能是字母数字、`.`、`@`、`/`（排除邮件地址与 URL 路径里的 @）
	handleRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.@/])@([A-Za-z0-9_](?:[A-Za-z0-9_.\-]{0,62}[A-Za-z0-9_])?)`)
	// 电话：国际格式（+ 开头）、中国大陆手机号、北美 3-3-4 格式；两侧不能紧贴数字
	phoneRes = []*regexp.Regexp{
		regexp.MustCompile(`\+\d[\d \-().]{5,20}\d`),
		regexp.MustCompile(`1[3-9]\d[ \-]?\d{4}[ \-]?\d{4}`),
		regexp.MustCompile(`\(?\d{3}\)?[ .\-]\d{3}[ .\-]\d{4}`),
	}
	// phoneKeyRe：键名像电话字段时，值里 7-15 位数字也当电话
	phoneKeyRe   = regexp.MustCompile(`(?i)phone|mobile|^tel$|^tels?_|_tel$|sms|whatsapp|手机|电话`)
	phoneValueRe = regexp.MustCompile(`^\+?[\d \-().]{7,24}$`)
)

// publicMailDomains 是公共邮箱域名：主人用这些域名的邮箱时，同域的其它地址不算内部。
var publicMailDomains = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true, "live.com": true,
	"msn.com": true, "yahoo.com": true, "icloud.com": true, "me.com": true, "mac.com": true, "aol.com": true,
	"proton.me": true, "protonmail.com": true, "gmx.com": true, "gmx.net": true, "yandex.com": true,
	"mail.com": true, "zoho.com": true, "qq.com": true, "foxmail.com": true, "163.com": true, "126.com": true,
	"yeah.net": true, "sina.com": true, "sohu.com": true, "aliyun.com": true,
}

// extractTargets 从解码后的参数里抽目标（去重，按首次出现；对象键按字典序遍历，结果确定）。
func extractTargets(v any) []Target {
	var c collector
	c.walk("", v)
	return c.out
}

type collector struct {
	out  []Target
	seen map[Target]bool
}

// add 记下一个目标；同一号码的不同写法（有无国家码）只记第一次出现的那个。
func (c *collector) add(kind TargetKind, value string) {
	if value == "" {
		return
	}
	t := Target{Kind: kind, Value: value}
	if c.seen == nil {
		c.seen = map[Target]bool{}
	}
	if c.seen[t] || kind == TargetPhone && slices.ContainsFunc(c.out, func(o Target) bool {
		return o.Kind == TargetPhone && samePhone(o.Value, value)
	}) {
		return
	}
	c.seen[t] = true
	c.out = append(c.out, t)
}

func (c *collector) walk(key string, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			c.walk(k, x[k])
		}
	case []any:
		for _, e := range x {
			c.walk(key, e)
		}
	case string:
		c.text(key, x)
	case json.Number:
		if phoneKeyRe.MatchString(key) {
			c.text(key, x.String())
		}
	}
}

// text 抽一段文本里的目标；key 是它所在的参数名（用于电话字段的判断）。
func (c *collector) text(key, s string) {
	for _, e := range emailRe.FindAllString(s, -1) {
		c.add(TargetEmail, strings.ToLower(e))
	}
	for _, m := range urlRe.FindAllStringSubmatch(s, -1) {
		c.add(TargetHost, strings.TrimSuffix(strings.ToLower(m[1]), "."))
	}
	for _, m := range handleRe.FindAllStringSubmatch(s, -1) {
		c.add(TargetHandle, "@"+strings.ToLower(m[1]))
	}
	for _, p := range findPhones(s) {
		c.add(TargetPhone, p)
	}
	if key != "" && phoneKeyRe.MatchString(key) && phoneValueRe.MatchString(strings.TrimSpace(s)) {
		if p := normalizePhone(s); digitCount(p) >= 7 && digitCount(p) <= 15 {
			c.add(TargetPhone, p)
		}
	}
}

// findPhones 返回文本里的电话号码（规范形式）。匹配两侧紧贴数字的不算（避免切开长数字串）。
func findPhones(s string) []string {
	var out []string
	for _, re := range phoneRes {
		for _, loc := range re.FindAllStringIndex(s, -1) {
			if loc[0] > 0 && isDigit(s[loc[0]-1]) || loc[1] < len(s) && isDigit(s[loc[1]]) {
				continue
			}
			p := normalizePhone(s[loc[0]:loc[1]])
			if n := digitCount(p); n >= 7 && n <= 15 && !slices.ContainsFunc(out, func(o string) bool { return samePhone(o, p) }) {
				out = append(out, p)
			}
		}
	}
	return out
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// normalizePhone 只留开头的 + 与数字。
func normalizePhone(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	if strings.HasPrefix(s, "+") {
		b.WriteByte('+')
	}
	for i := range len(s) {
		if isDigit(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func digitCount(p string) int { return len(strings.TrimPrefix(p, "+")) }

// samePhone：两个号码的数字串一个是另一个的后缀，且较短的至少 7 位（容忍有无国家码）。
func samePhone(a, b string) bool {
	a, b = strings.TrimPrefix(a, "+"), strings.TrimPrefix(b, "+")
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) >= 7 && strings.HasSuffix(b, a)
}

// identitySet 是解析后的「我的身份」。
type identitySet struct {
	emails  map[string]bool
	handles map[string]bool
	phones  []string
	// domains 是主人明确写的域名（属于主人：URL 主机算 owner_identity，邮件算内部）。
	domains []string
	// internal 是内部域名：domains 加上主人邮箱的域名（公共邮箱域名除外）。
	internal []string
}

// parseIdentities 识别每一条身份：邮件地址、`@` 账号、电话、域名（可带 URL 前缀）。
func parseIdentities(ids []string) identitySet {
	s := identitySet{emails: map[string]bool{}, handles: map[string]bool{}}
	for _, raw := range ids {
		id := strings.ToLower(strings.TrimSpace(raw))
		switch {
		case id == "":
		case strings.HasPrefix(id, "@"):
			s.handles[id] = true
		case emailRe.MatchString(id) && emailRe.FindString(id) == id:
			s.emails[id] = true
			if d := id[strings.LastIndexByte(id, '@')+1:]; !publicMailDomains[d] && !slices.Contains(s.internal, d) {
				s.internal = append(s.internal, d)
			}
		case phoneValueRe.MatchString(id) && digitCount(normalizePhone(id)) >= 7:
			s.phones = append(s.phones, normalizePhone(id))
		default:
			if m := urlRe.FindStringSubmatch(id); m != nil {
				id = m[1]
			}
			id = strings.TrimPrefix(strings.TrimSuffix(id, "/"), "www.")
			if strings.Contains(id, ".") && !strings.ContainsAny(id, " /@") {
				s.domains = append(s.domains, id)
				if !slices.Contains(s.internal, id) {
					s.internal = append(s.internal, id)
				}
			}
		}
	}
	return s
}

// inDomains 报告 host 等于 domains 之一或是其子域。
func inDomains(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func (s identitySet) owns(t Target) bool {
	switch t.Kind {
	case TargetEmail:
		return s.emails[t.Value]
	case TargetHandle:
		return s.handles[t.Value]
	case TargetPhone:
		return slices.ContainsFunc(s.phones, func(p string) bool { return samePhone(p, t.Value) })
	case TargetHost:
		return inDomains(t.Value, s.domains)
	}
	return false
}

func (s identitySet) internalTo(t Target) bool {
	switch t.Kind {
	case TargetEmail:
		return inDomains(t.Value[strings.LastIndexByte(t.Value, '@')+1:], s.internal)
	case TargetHost:
		return inDomains(t.Value, s.internal)
	}
	return false
}

// corpus 是来源比对用的一段文本（转小写）与其中的电话号码。
type corpus struct {
	lower  string
	phones []string
}

func newCorpus(texts ...string) corpus {
	joined := strings.Join(texts, "\n")
	return corpus{lower: strings.ToLower(joined), phones: findPhones(joined)}
}

func (c corpus) mentions(t Target) bool {
	switch t.Kind {
	case TargetPhone:
		return slices.ContainsFunc(c.phones, func(p string) bool { return samePhone(p, t.Value) })
	case TargetHost:
		return strings.Contains(c.lower, strings.TrimPrefix(t.Value, "www."))
	}
	return strings.Contains(c.lower, t.Value)
}

// labelTargets 给目标标来源、内部 / 外部与是否新地址，并算受众摘要。
// trusted 是可信块与主人说明的全部文本；toolText 是本回合工具结果纯文本；sent 是已发地址集合。
func labelTargets(targets []Target, ids identitySet, trusted, toolText corpus, sent map[string]bool) Audience {
	var a Audience
	for i := range targets {
		t := &targets[i]
		owner := ids.owns(*t)
		switch {
		case owner:
			t.Source = SourceOwnerIdentity
		case trusted.mentions(*t):
			t.Source = SourceOwnerMentioned
		case toolText.mentions(*t):
			t.Source = SourceSeenInToolResults
		default:
			t.Source = SourceUnseen
		}
		t.Internal = owner || ids.internalTo(*t)
		if !t.Recipient() {
			continue
		}
		a.Recipients++
		if t.Internal {
			a.Internal++
		} else {
			a.External++
		}
		if !owner && !sent[t.Value] {
			t.New = true
			a.New++
		}
	}
	return a
}

// sentSet 把已发地址规范化成集合（邮件、账号转小写；电话只留 + 与数字）。
func sentSet(addrs []string) map[string]bool {
	m := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		a = strings.ToLower(strings.TrimSpace(a))
		if p := normalizePhone(a); phoneValueRe.MatchString(a) && digitCount(p) >= 7 {
			a = p
		}
		m[a] = true
	}
	return m
}

// RecipientValues 返回参数里抽出的收件人类目标（邮件地址、账号、电话）的规范形式（即 Target.Value），供调用方在 Decide 之前
// 查这个 Bot 已发过哪些地址（Request.SentAddresses）。参数为空返回 nil；不是合法 JSON 返回错误。
func RecipientValues(args json.RawMessage) ([]string, error) {
	v, err := decodeArgs(args)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range extractTargets(v) {
		if t.Recipient() {
			out = append(out, t.Value)
		}
	}
	return out, nil
}
