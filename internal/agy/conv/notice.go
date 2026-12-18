package conv

import (
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// ErrorKind 是网关错误的类别（计划第 4 节错误映射表的一行）。
type ErrorKind string

const (
	KindUnknown        ErrorKind = ""
	KindLogin          ErrorKind = "login"           // 没启用、没登录、登录过期
	KindVerification   ErrorKind = "verification"    // Google 要求验证账号
	KindSuspended      ErrorKind = "suspended"       // 账号被停用（TOS_VIOLATION）
	KindQuota          ErrorKind = "quota"           // 额度用完
	KindRateLimit      ErrorKind = "rate_limit"      // 裸 RESOURCE_EXHAUSTED
	KindPromptRejected ErrorKind = "prompt_rejected" // 提示词被拒（假 429）
	KindOverloaded     ErrorKind = "overloaded"      // 上游忙
	KindUpstream       ErrorKind = "upstream"        // 网络、进程崩溃、ACP 断开
	KindConcurrency    ErrorKind = "concurrency"     // 并发满，排队超时
	KindContext        ErrorKind = "context"         // 放不下
)

// Classified 是一个分类后的错误：HTTP 状态、OpenAI 错误正文的 type / code、Retry-After 与账号状态的变化。
type Classified struct {
	Kind       ErrorKind
	Status     int
	Type       string
	Code       string
	Message    string
	RetryAfter int                 // 秒；0 = 不带 Retry-After
	Account    agyapi.AccountState // 非空时账号状态要改成它
	Link       string              // 验证链接（verification）
	Detail     string              // agy 的原文
}

// Error 实现 error。
func (c Classified) Error() string { return c.Message }

// Body 是 OpenAI 形的错误正文。
func (c Classified) Body() ErrorBody {
	return ErrorBody{Error: ErrorDetail{Message: c.Message, Type: c.Type, Code: c.Code}}
}

// kindSpec 是每个类别的固定部分。消息措辞照顾 omp 的错误分类（Core 的 error/rate-limit.ts）：
// 额度类带「额度已用完」与 quota，瞬时容量不足只留 RESOURCE_EXHAUSTED（omp 把它当短等重试），并发满带 concurrent limit。
var kindSpec = map[ErrorKind]struct {
	status     int
	typ, code  string
	retryAfter int
	account    agyapi.AccountState
	message    string
}{
	KindLogin:          {http.StatusUnauthorized, "authentication_error", "antigravity_login_required", 0, agyapi.AccountReauth, "Antigravity 没有登录或登录已过期，请到「设置 → 供应商登录 → Antigravity」重新登录"},
	KindVerification:   {http.StatusForbidden, "permission_error", "antigravity_verification_required", 0, agyapi.AccountVerification, "Google 要求先验证这个 Antigravity 账号，请到「设置 → 供应商登录 → Antigravity」按提示完成验证"},
	KindSuspended:      {http.StatusForbidden, "permission_error", "antigravity_suspended", 0, agyapi.AccountSuspended, "这个账号的 Antigravity 访问已被 Google 停用（违反服务条款），重新登录前不再使用；详见「设置 → 供应商登录 → Antigravity」"},
	KindQuota:          {http.StatusTooManyRequests, "insufficient_quota", "insufficient_quota", 0, "", "Antigravity 额度已用完（quota reached），可在「设置 → 供应商登录 → Antigravity」查看额度与重置时间"},
	KindRateLimit:      {http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded", 0, "", "Antigravity 上游暂时无法处理这次请求（RESOURCE_EXHAUSTED），稍后重试"},
	KindPromptRejected: {http.StatusBadRequest, "invalid_request_error", "antigravity_prompt_rejected", 0, "", "Antigravity 拒绝了这段提示词（额度仍有余量），可在「设置 → 供应商登录 → Antigravity」追加改写规则"},
	KindOverloaded:     {http.StatusServiceUnavailable, "server_error", "overloaded", 60, "", "Antigravity 上游繁忙（overloaded），稍后重试"},
	KindUpstream:       {http.StatusBadGateway, "server_error", "upstream_unavailable", 0, "", "Antigravity 暂时不可用，诊断信息见「设置 → 供应商登录 → Antigravity」"},
	KindConcurrency:    {http.StatusTooManyRequests, "rate_limit_error", "concurrent_limit", 5, "", "Antigravity 同时进行的会话已满（concurrent limit reached），稍后重试"},
	KindContext:        {http.StatusBadRequest, "invalid_request_error", "context_length_exceeded", 0, "", "这次输入超出了 Antigravity 能接受的长度（context length exceeded）"},
}

// NewError 构造 kind 类的错误；detail 是 agy 的原文（附在消息末尾，可空）。KindUnknown 按 KindUpstream。
func NewError(kind ErrorKind, detail string) Classified {
	if kind == KindUnknown {
		kind = KindUpstream
	}
	s := kindSpec[kind]
	msg := s.message
	if d := strings.TrimSpace(detail); d != "" {
		msg += "：" + d
	}
	return Classified{Kind: kind, Status: s.status, Type: s.typ, Code: s.code, Message: msg,
		RetryAfter: s.retryAfter, Account: s.account, Detail: strings.TrimSpace(detail)}
}

// 判据（忽略大小写）。出处：Magpie usage.mjs / index.mjs 的 agy 原文、dsh 的 classifyAgentNotice 与 mapError、Core 的 host.ts。
var (
	reSuspended    = regexp.MustCompile(`(?i)TOS_VIOLATION|disabled\s+in\s+this\s+account\s+for\s+violation\s+of\s+Terms\s+of\s+Service`)
	reVerification = regexp.MustCompile(`(?i)VALIDATION_REQUIRED|Verification\s+Required|verify\s+your\s+account`)
	reLogin        = regexp.MustCompile(`(?i)UNAUTHENTICATED|Authentication\s+(?:expired|required)|not\s+(?:logged|signed)\s+in|invalid_grant`)
	reQuota        = regexp.MustCompile(`(?i)\bquota\s+reached\b|credits\s+balance\s+is\s+too\s+low`)
	reOverloaded   = regexp.MustCompile(`(?i)high\s+traffic`)
	reContext      = regexp.MustCompile(`(?i)(?:input|prompt|request)\b[^\n]{0,40}\btoo\s+(?:large|long)|context(?:\s+|_)(?:length|window)(?:\s+|_)exceeded|exceeds\s+the\s+(?:maximum|context)`)
	reExhausted    = regexp.MustCompile(`(?i)RESOURCE_EXHAUSTED|\bcode\s+429\b`)
	reUpstream     = regexp.MustCompile(`(?i)network\s+issue\s+connecting\s+to\s+the\s+server|Agent\s+execution\s+terminated\s+due\s+to\s+error`)
	reResetHead    = regexp.MustCompile(`(?i)\b(?:Resets\s+in|reset\s+after)\s+`)
	reResetUnit    = regexp.MustCompile(`^(\d+(?:\.\d+)?)(ms|d|h|m|s)`)
	resetUnits     = map[string]float64{"d": 86400, "h": 3600, "m": 60, "s": 1, "ms": 0.001}
	reNamedLink    = regexp.MustCompile(`(?i)"?validation_?(?:link|url)"?\s*[:=]\s*"?(https://[^\s"'\\<>]+)`)
	reContinueLink = regexp.MustCompile(`(?i)in\s+your\s+browser\s+to\s+continue:\s*(https://[^\s"'\\<>]+)`)
	reAccountsLink = regexp.MustCompile(`(https://accounts\.google\.com/[^\s"'\\<>]+)`)
)

// ClassifyError 把 agy 的错误文本（通知行、ACP 错误消息）归到错误映射表的一行；认不出时 Kind 为 KindUnknown。
// 顺序：停用 > 验证 > 登录 > 额度 > 上游忙 > 放不下 > 裸 RESOURCE_EXHAUSTED > 网络。
func ClassifyError(text string) Classified {
	var c Classified
	switch {
	case reSuspended.MatchString(text):
		c = NewError(KindSuspended, text)
	case reVerification.MatchString(text):
		c = NewError(KindVerification, text)
		c.Link = verificationLink(text)
	case reLogin.MatchString(text):
		c = NewError(KindLogin, text)
	case reQuota.MatchString(text):
		c = NewError(KindQuota, text)
		c.RetryAfter = resetSeconds(text)
	case reOverloaded.MatchString(text):
		c = NewError(KindOverloaded, text)
	case reContext.MatchString(text):
		c = NewError(KindContext, text)
	case reExhausted.MatchString(text):
		c = NewError(KindRateLimit, text)
	case reUpstream.MatchString(text):
		c = NewError(KindUpstream, text)
	default:
		return Classified{Kind: KindUnknown, Detail: strings.TrimSpace(text)}
	}
	return c
}

// ACPAuthRequired 是 agy 没有凭据时 ACP 错误的 code（官方文档：Authentication required，-32000）。
const ACPAuthRequired = -32000

// ClassifyACPError 分类一个 ACP 错误：-32000 是登录；其余看消息，认不出按上游不可用。
func ClassifyACPError(code int, message string) Classified {
	if code == ACPAuthRequired {
		return NewError(KindLogin, message)
	}
	if c := ClassifyError(message); c.Kind != KindUnknown {
		return c
	}
	return NewError(KindUpstream, message)
}

// resetSeconds 从「Resets in 124h22m23s」「Resets in 6d2h」「reset after 30s」里取秒数（向上取整）；没有返回 0。
func resetSeconds(text string) int {
	loc := reResetHead.FindStringIndex(text)
	if loc == nil {
		return 0
	}
	rest := text[loc[1]:]
	var total float64
	for {
		m := reResetUnit.FindStringSubmatch(rest)
		if m == nil {
			break
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		total += n * resetUnits[m[2]]
		rest = rest[len(m[0]):]
	}
	return int(math.Ceil(total))
}

// verificationLink 取 Google 给的验证链接：validation_link / validation_url，再是「in your browser to continue: <链接>」，
// 再是 accounts.google.com 的链接（照 Magpie 的 verifyLinkIn）。
func verificationLink(text string) string {
	said := strings.NewReplacer(`\u0026`, "&", "&amp;", "&").Replace(text)
	for _, re := range []*regexp.Regexp{reNamedLink, reContinueLink, reAccountsLink} {
		if m := re.FindStringSubmatch(said); m != nil {
			return strings.TrimRight(m[1], ").,;]}")
		}
	}
	return ""
}

// ---- 通知流 ----

// agy 把自己的重试与失败当作正文流出来（Core host.ts、dsh conversation.ts、Magpie index.mjs 的记录）：
//   - agy < 1.5.14 每次重试流一行 `⚠ API error (attempt N): …`；
//   - agy ≥ 1.5.14 静默重试，全失败时以一行 `⚠ <错误>` 结束回合，1.5.24 起下面可能跟 `Submit Appeal: <链接>`、`Error ID: <id>` 行。
var (
	reRetryLine  = regexp.MustCompile(`^[^\S\n]*(?:⚠\x{FE0F}?[^\S\n]*)?(?:Error:[^\S\n]*)?API error \(attempt \d+\)`)
	reWarnLine   = regexp.MustCompile(`^[^\S\n]*⚠\x{FE0F}?[^\S\n]*(\S[^\n]*?)\s*$`)
	reAppendix   = regexp.MustCompile(`^[^\S\n]*(?:Submit Appeal:|Error ID:|https://)[^\n]*$`)
	reNoticeMark = regexp.MustCompile(`^[^\S\n]*(?:⚠\x{FE0F}?[^\S\n]*)?(?:Error:[^\S\n]*)?`)
)

const retryHead = "API error (attempt "

// appendixHeads 是通知下面附加行的开头，用于判断一行没写完的附加行。
var appendixHeads = []string{"Submit Appeal:", "Error ID:", "https://"}

// NoticeFilter 过滤一个回合的正文流：重试通知整行丢弃；行尾可能是通知的部分先扣住；回合只以一行 `⚠ …` 结束时转成错误。
// 零值可用；一个回合一个。
type NoticeFilter struct {
	held        string
	atLineStart bool
	started     bool
	// Retries 是丢弃的重试通知行数（诊断用）。
	Retries int
	// LastRetry 是最后一条重试通知的原文。
	LastRetry string
}

// Push 送入一段正文，返回现在可以输出的部分。
func (f *NoticeFilter) Push(chunk string) string {
	if !f.started {
		f.started, f.atLineStart = true, true
	}
	text := f.held + chunk
	f.held = ""
	out, held := f.split(text, false)
	f.held = held
	f.emitted(out)
	return out
}

// Flush 在正文流被思考或工具调用打断时调用：扣住的部分不是重试通知就原样输出。
func (f *NoticeFilter) Flush() string {
	if f.held == "" {
		return ""
	}
	text := f.held
	f.held = ""
	out := f.dropRetries(text, true)
	f.emitted(out)
	return out
}

// End 在回合结束时调用：扣住的部分是一行（可带附加行的）`⚠ …` 且能归到错误映射表的某一行时返回这个错误
// （out 是它之前的正文）；否则全部输出。
func (f *NoticeFilter) End() (out string, err *Classified) {
	text := f.held
	f.held = ""
	text = f.dropRetries(text, true)
	if at := f.trailingWarning(text, true); at >= 0 {
		if c := ClassifyError(text[at:]); c.Kind != KindUnknown {
			c.Detail = strings.TrimSpace(text[at:])
			return text[:at], &c
		}
	}
	f.emitted(text)
	return text, nil
}

func (f *NoticeFilter) emitted(out string) {
	if out != "" {
		f.atLineStart = strings.HasSuffix(out, "\n")
	}
}

// split 丢掉完整的重试通知行，返回可输出的部分与要扣住的尾部。
func (f *NoticeFilter) split(text string, final bool) (out, held string) {
	text = f.dropRetries(text, final)
	cut := len(text)
	// 最后一行没写完且可能变成重试通知。
	ls := lastLineStart(text)
	if (ls > 0 || f.atLineStart) && mayBecomeRetry(text[ls:]) {
		cut = ls
	}
	if at := f.trailingWarning(text, false); at >= 0 && at < cut {
		cut = at
	}
	return text[:cut], text[cut:]
}

// dropRetries 删掉位于行首的完整重试通知行（final 时最后一行没有换行也算完整）。
func (f *NoticeFilter) dropRetries(text string, final bool) string {
	if !strings.Contains(text, retryHead) {
		return text
	}
	var b strings.Builder
	start := 0
	for start < len(text) {
		end := strings.IndexByte(text[start:], '\n')
		complete := end >= 0
		if complete {
			end += start + 1
		} else {
			end = len(text)
		}
		line := text[start:end]
		atStart := start > 0 || f.atLineStart
		if atStart && (complete || final) && reRetryLine.MatchString(line) {
			f.Retries++
			f.LastRetry = strings.TrimSpace(line)
		} else {
			b.WriteString(line)
		}
		start = end
	}
	return b.String()
}

// trailingWarning 返回结尾的通知块（一行 `⚠ …`，其后只有附加行与空白）的起点；没有返回 -1。
// final 为假时最后一行没写完、且可能还在写附加行的开头，也算附加行。
func (f *NoticeFilter) trailingWarning(text string, final bool) int {
	lines := strings.SplitAfter(text, "\n")
	off := len(text)
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		off -= len(line)
		if off == 0 && !f.atLineStart {
			return -1
		}
		body := strings.TrimRight(line, "\n")
		switch {
		case reWarnLine.MatchString(body) || (!final && i == len(lines)-1 && strings.TrimSpace(body) == "⚠"):
			return off
		case strings.TrimSpace(body) == "" || reAppendix.MatchString(body):
			continue
		case !final && i == len(lines)-1 && isAppendixPrefix(body):
			continue
		}
		return -1
	}
	return -1
}

func isAppendixPrefix(line string) bool {
	t := strings.TrimLeft(line, " \t")
	for _, h := range appendixHeads {
		if strings.HasPrefix(h, t) {
			return true
		}
	}
	return false
}

// mayBecomeRetry 报告一行没写完的文本是不是重试通知的前缀（或开头已对上、还没写完）。
func mayBecomeRetry(line string) bool {
	if strings.Contains(line, "\n") {
		return false
	}
	rest := line[len(reNoticeMark.FindString(line)):]
	if len(rest) < len(retryHead) {
		return strings.HasPrefix(retryHead, rest)
	}
	if !strings.HasPrefix(rest, retryHead) {
		return false
	}
	// 「API error (attempt 」之后是数字，或「N)」与随后的内容。
	after := rest[len(retryHead):]
	digits := strings.TrimLeft(after, "0123456789")
	return digits == "" || (len(digits) < len(after) && strings.HasPrefix(digits, ")"))
}

func lastLineStart(s string) int { return strings.LastIndexByte(s, '\n') + 1 }
