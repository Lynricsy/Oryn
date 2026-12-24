package share

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// MaxFindings 是一次扫描返回的命中上限（超出置 truncated）。
const MaxFindings = 200

// minVaultSecret 是参与 vault_secret 规则的密钥值最短长度（过短的值误报太多）。
const minVaultSecret = 8

// scanRule 是一条正则规则。规则作用于公开清洗（publicEntry）之后的 payload 原始字节（JSON 文本），不解析 JSON。
// group > 0 时命中文本取该捕获组（其余部分是边界）。
type scanRule struct {
	name  apigen.ShareFindingRule
	re    *regexp.Regexp
	group int
}

// bounded 要求以固定前缀开头的规则在前缀前是行首、非字母数字字符或 JSON 转义的换行 / 制表（`\n` `\r` `\t`），
// 避免在普通单词（如 `risk-assessment-…` 里的 `sk-`）与 base64 长串中间误中。
func bounded(name apigen.ShareFindingRule, expr string) scanRule {
	return scanRule{name: name, re: regexp.MustCompile(`(?:^|[^A-Za-z0-9]|\\[nrt])(` + expr + `)`), group: 1}
}

// scanRules 是规则表（docs/protocol.md M5 节）。bearer_header 的分隔符额外允许 `\`：转录里 JSON 字符串内的引号是转义过的（`\"`）。
var scanRules = []scanRule{
	{name: apigen.ShareFindingRulePrivateKey, re: regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	bounded(apigen.ShareFindingRuleAPIKeySk, `sk-[A-Za-z0-9_-]{20,}`),
	bounded(apigen.ShareFindingRuleGithubToken, `gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{22,}`),
	bounded(apigen.ShareFindingRuleAwsAccessKey, `AKIA[0-9A-Z]{16}`),
	bounded(apigen.ShareFindingRuleGoogleAPIKey, `AIza[0-9A-Za-z_-]{35}`),
	bounded(apigen.ShareFindingRuleSlackToken, `xox[baprs]-[A-Za-z0-9-]{10,}`),
	bounded(apigen.ShareFindingRuleJwt, `eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	bounded(apigen.ShareFindingRuleOrynToken, `(?:opv|oot|odt|ost|ows|owt)_[A-Za-z0-9_-]{43}`),
	{name: apigen.ShareFindingRuleBearerHeader, re: regexp.MustCompile(`(?i)authorization["'\\:\s]+bearer\s+[A-Za-z0-9._~+/-]{20,}`)},
	{name: apigen.ShareFindingRuleURLCredentials, re: regexp.MustCompile(`[a-z][a-z0-9+.-]{1,15}://[^/\s:@"]+:[^/\s:@"]{6,}@`)},
}

// vaultNeedle 是一个密钥值的两种字节形态：原文与 JSON 字符串转义后的形态（与原文相同时为 nil）。
type vaultNeedle struct {
	name         string
	raw, escaped []byte
	preview      string
}

// vaultNeedles 是公开、导出、发布之前的比对用的密钥值。有任何一条读不出来就返回 secrets_unreadable：漏比对一个值，
// 主人就不会知道它在里面。
func (s *Service) vaultNeedles(ctx context.Context) ([]vaultNeedle, error) {
	if s.sec == nil {
		return nil, nil
	}
	if _, err := s.current(ctx); err != nil {
		return nil, s.unreadable(err)
	}
	all, err := s.sec.All(ctx)
	if err != nil {
		return nil, s.unreadable(err)
	}
	return needlesOf(all), nil
}

// unreadable 把读密钥的失败换成给主人看的错误，消息就是原因（只含密钥名）。
func (s *Service) unreadable(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	reason := err.Error()
	if _, r, ok := s.paused(); ok {
		reason = r
	}
	return errf(http.StatusServiceUnavailable, CodeSecretsUnreadable, "%s", reason)
}

func needlesOf(all map[string]string) []vaultNeedle {
	names := make([]string, 0, len(all))
	for n := range all {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []vaultNeedle
	for _, n := range names {
		v := all[n]
		if utf8.RuneCountInString(v) < minVaultSecret {
			continue
		}
		nd := vaultNeedle{name: n, raw: []byte(v), preview: previewOf(v)}
		if esc := jsonEscape(v); !bytes.Equal(esc, nd.raw) {
			nd.escaped = esc
		}
		out = append(out, nd)
	}
	return out
}

// jsonEscape 返回 v 作为 JSON 字符串内容的字节（不含两端引号；不转义 HTML 字符，同 JS 的 JSON.stringify）。
func jsonEscape(v string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	b := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return b[1 : len(b)-1]
}

// previewOf 返回脱敏预览：前 4 字符 + … + 后 2 字符；短于 12 字符时只留前 2 字符 + …。
func previewOf(s string) string {
	r := []rune(s)
	if len(r) < 12 {
		return string(r[:min(2, len(r))]) + "…"
	}
	return string(r[:4]) + "…" + string(r[len(r)-2:])
}

// 标题与附件名命中项的 entryId（seq 为 0：不对应任何条目）。
const (
	titleFindingID          = "__title__"
	attachmentFindingPrefix = "attachment:"
)

// scan 扫描公开面上的全部文本：标题、范围内每条公开条目的 payload、将要列出的附件名（F4）。
// 每个 (规则, 条目) 合并成一项；标题与附件名的命中以 entryId `__title__` / `attachment:<id>`、seq 0 报告。
// 范围内的条目总是读完（即使命中已截断）：创建快照时 accept 要据此固化每一行的摘要。
// review 是一次检查的结果。
type review struct {
	// scan 是要给主人看的命中：给了 seen 时只含新出现的值所在的条目。
	scan apigen.ShareScan
	// macs 是列给主人看过（含 seen 里已经看过）的值的摘要，确认后只有它们按原文公开。
	macs map[string]struct{}
	// total 是全部命中处数，含因为看过而没有再列的。
	total int
}

// scan 扫描 sc 的全部公开文本。seen 为 nil 时列出全部命中；否则跳过其中的值都已经看过的条目。
func (s *Service) scan(ctx context.Context, sc *scope, atts []db.Attachment, seen map[string]struct{}) (review, error) {
	res := review{scan: apigen.ShareScan{Findings: []apigen.ShareFinding{}}, macs: map[string]struct{}{}}
	needles, err := s.vaultNeedles(ctx)
	if err != nil {
		return review{}, err
	}
	set, err := s.current(ctx)
	if err != nil {
		return review{}, s.unreadable(err)
	}
	listed := s.newListed(set, needles)
	add := func(fs []apigen.ShareFinding, text string, isJSON bool) {
		if len(fs) == 0 {
			return
		}
		for _, f := range fs {
			res.total += f.Count
		}
		if res.scan.Truncated {
			return // 没有列出来的值不算看过
		}
		macs := listed.macs(text, isJSON)
		if seen == nil || !subset(macs, seen) {
			if addFindings(&res.scan, fs); res.scan.Truncated {
				return
			}
		}
		maps.Copy(res.macs, macs)
	}
	add(scanText(titleFindingID, sc.title, needles, nil), sc.title, false)
	after := int64(0)
	for {
		// 按字节分页：扫描只需逐条看，没必要一次把 rangeBatch 条完整 payload 读进内存
		es, more, release, err := sc.page(ctx, s.st.Q, after, sc.until, rangeBatch, publicPageBytes)
		if err != nil {
			return review{}, err
		}
		for _, e := range es {
			res.scan.Scanned++
			add(scanEntry(e, needles, nil), string(e.Payload), true)
		}
		release()
		if !more || len(es) == 0 {
			break
		}
		after = es[len(es)-1].Seq
	}
	for _, a := range atts {
		add(scanText(attachmentFindingPrefix+a.ID, a.Name, needles, nil), a.Name, false)
	}
	return res, nil
}

func subset(a, b map[string]struct{}) bool {
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func addFindings(res *apigen.ShareScan, fs []apigen.ShareFinding) {
	if left := MaxFindings - len(res.Findings); len(fs) > left {
		res.Truncated = true
		fs = fs[:left]
	}
	res.Findings = append(res.Findings, fs...)
}

// scanEntry 返回一条条目的全部命中（先 vault_secret，再按规则表顺序）。
// 给了 seen 时按值累计次数，供导出与成品文件对账。
func scanEntry(e transcript.Entry, needles []vaultNeedle, seen map[matchKey]int) []apigen.ShareFinding {
	var role, tool *string
	located := false
	return scanBytes([]byte(e.Payload), needles, seen, func(f apigen.ShareFinding) apigen.ShareFinding {
		if !located {
			located = true
			if m, ok := transcript.ParseMessage(e); ok {
				if m.Role != "" {
					role = &m.Role
				}
				if m.Role == "toolResult" && m.ToolName != "" {
					tool = &m.ToolName
				}
			}
		}
		f.Seq, f.EntryID, f.Role, f.Tool = e.Seq, e.EntryID, role, tool
		return f
	})
}

// scanText 扫描一段纯文本（标题、附件名），命中项的 entryId 为 id、seq 为 0。
func scanText(id, text string, needles []vaultNeedle, seen map[matchKey]int) []apigen.ShareFinding {
	if text == "" {
		return nil
	}
	return scanBytes([]byte(text), needles, seen, func(f apigen.ShareFinding) apigen.ShareFinding {
		f.EntryID = id
		return f
	})
}

// ScanContent 用同一套规则（规则表与密钥库）扫描一组文件内容（M14 发布 artifact 前用）：每个文件算一个条目，
// 命中项的 entryId 是文件路径、seq 为 0；按路径顺序扫描，命中超过 MaxFindings 时截断。
func (s *Service) ScanContent(ctx context.Context, files map[string][]byte) (apigen.ShareScan, error) {
	res := apigen.ShareScan{Findings: []apigen.ShareFinding{}}
	needles, err := s.vaultNeedles(ctx)
	if err != nil {
		return res, err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		res.Scanned++
		for _, f := range scanBytes(files[p], needles, nil, func(f apigen.ShareFinding) apigen.ShareFinding {
			f.EntryID = p
			return f
		}) {
			if len(res.Findings) >= MaxFindings {
				res.Truncated = true
				break
			}
			res.Findings = append(res.Findings, f)
		}
	}
	return res, nil
}

// matchKey 标识一个命中的值，只在内存里用来对账：规则命中用原文，密钥库命中用密钥名。
type matchKey struct {
	rule  apigen.ShareFindingRule
	value string
}

// countMatches 按值统计 p 里的命中次数（同 scanBytes 的口径），按规则首次命中的顺序交给 visit。
func countMatches(p []byte, needles []vaultNeedle, visit func(k matchKey, preview string, n int)) {
	for _, nd := range needles {
		n := bytes.Count(p, nd.raw)
		if nd.escaped != nil {
			n += bytes.Count(p, nd.escaped)
		}
		if n > 0 {
			visit(matchKey{rule: apigen.ShareFindingRuleVaultSecret, value: nd.name}, nd.preview, n)
		}
	}
	for _, r := range scanRules {
		for _, m := range r.re.FindAllSubmatchIndex(p, -1) {
			v := string(p[m[2*r.group]:m[2*r.group+1]])
			visit(matchKey{rule: r.name, value: v}, previewOf(v), 1)
		}
	}
}

// scanBytes 对 p 跑 vault_secret 与规则表，每条命中的规则经 locate 补上位置信息后返回。
// seen 不为 nil 时累加每个值的次数。
func scanBytes(p []byte, needles []vaultNeedle, seen map[matchKey]int, locate func(apigen.ShareFinding) apigen.ShareFinding) []apigen.ShareFinding {
	var out []apigen.ShareFinding
	countMatches(p, needles, func(k matchKey, preview string, n int) {
		if seen != nil {
			seen[k] += n
		}
		out = mergeFinding(out, k, preview, n)
	})
	for i := range out {
		out[i] = locate(out[i])
	}
	return out
}

// mergeFinding 把一处命中并进 out：同一规则（密钥库另按名称）合成一项，预览取第一处。命中按规则成批到来，只需看最后一项。
func mergeFinding(out []apigen.ShareFinding, k matchKey, preview string, n int) []apigen.ShareFinding {
	vault := k.rule == apigen.ShareFindingRuleVaultSecret
	if last := len(out) - 1; !vault && last >= 0 && out[last].Rule == k.rule {
		out[last].Count += n
		return out
	}
	f := apigen.ShareFinding{Rule: k.rule, Preview: preview, Count: n}
	if vault {
		f.SecretName = &k.value
	}
	return append(out, f)
}

// RedactPlaceholder 是 RedactText 替换命中片段用的占位符。
const RedactPlaceholder = "〔已脱敏〕"

// RedactText 用同一套规则（密钥库与规则表）把纯文本 text 里命中的片段替换成 RedactPlaceholder，返回替换后的文本与替换处数
// （M17 写入主人记忆前用）。bounded 规则只替换捕获组（前面的边界字符保留）；相互重叠的命中合并成一处。
// 密钥库未配置（零值 Service）时只用规则表。
func (s *Service) RedactText(ctx context.Context, text string) (string, int) {
	if text == "" {
		return text, 0
	}
	type span struct{ from, to int }
	var spans []span
	var known []vaultNeedle
	if s.sec != nil {
		// 这里的文本不公开；读不到密钥时仍按规则表替换，不丢掉整段内容
		all, err := s.sec.All(ctx)
		if err != nil {
			slog.Warn("脱敏：读取密钥库失败，只按规则表替换", "err", err)
		}
		known = needlesOf(all)
	}
	for _, nd := range known {
		for _, needle := range [][]byte{nd.raw, nd.escaped} {
			if len(needle) == 0 {
				continue
			}
			n := string(needle)
			for i := 0; ; {
				j := strings.Index(text[i:], n)
				if j < 0 {
					break
				}
				spans = append(spans, span{i + j, i + j + len(n)})
				i += j + len(n)
			}
		}
	}
	for _, r := range scanRules {
		for _, m := range r.re.FindAllStringSubmatchIndex(text, -1) {
			spans = append(spans, span{m[2*r.group], m[2*r.group+1]})
		}
	}
	if len(spans) == 0 {
		return text, 0
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var b strings.Builder
	count, last := 0, 0
	for i := 0; i < len(spans); {
		from, to := spans[i].from, spans[i].to
		for i++; i < len(spans) && spans[i].from < to; i++ {
			to = max(to, spans[i].to)
		}
		b.WriteString(text[last:from])
		b.WriteString(RedactPlaceholder)
		last = to
		count++
	}
	b.WriteString(text[last:])
	return b.String(), count
}
