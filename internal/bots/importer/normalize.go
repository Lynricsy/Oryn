// Package importer 是 Bot 包 `oryn.bot` v1 的导入与导出（M47）：解析与归一化（纯函数）、预览、按选择导入、导出、内置模板与
// 给旧助手的导出提示词。包里的一切都是不可信数据：只认白名单字段，逐项设上限并截断，疑似密钥替换掉，密钥只留名字，
// 例程一律暂停；这里从不把任何字段当成指令执行。
package importer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/identity"
	"github.com/Lynricsy/Oryn/internal/schedule"
)

// 包格式与上限。文本上限与 Oryn 各处的现有上限一致：名字 / 头衔 / persona 同 identity，技能同 bots，例程同定时，
// 记忆同 Bot 工作日志（ownermem 的 2000 字），备忘同 bots.MaxNotesRunes。
const (
	Schema  = "oryn.bot"
	Version = 1

	MaxPackageBytes = 2 << 20
	MaxDepth        = 14
	MaxBots         = 20
	MaxSkills       = 300
	MaxRoutines     = 300
	MaxMemory       = 500
	MaxSecrets      = 100

	MaxRoutineNameRunes   = 80
	MaxRoutinePromptRunes = 20000
	MaxRoutineDescRunes   = 500
	MaxMemoryRunes        = 2000
	MaxSecretNameRunes    = 100
	MaxSecretDescRunes    = 500
	maxSourceTextRunes    = 80
	maxRawSkillNameRunes  = 100
	maxWarnings           = 200

	// Redacted 替换疑似密钥。
	Redacted = "[已移除疑似密钥]"
)

// 例程的触发种类（与定时的 kind 同值）。
const (
	KindCron   = schedule.KindCron
	KindEvery  = schedule.KindEvery
	KindManual = schedule.KindManual
)

// Error 是导入的错误（带 HTTP 状态与错误码）。
type Error struct {
	Status        int
	Code, Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func invalid(format string, args ...any) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "invalid_request", Message: fmt.Sprintf(format, args...)}
}

// Package 是归一化后的包。
type Package struct {
	Product, ExportedAt string
	Bots                []Bot
	// Warnings 是全包的警告（顶层未知字段、Bot 超限、重复的 Bot 等）。
	Warnings []string
}

// Bot 是归一化后的一个 Bot。
type Bot struct {
	// Key 是来源键：`id:<sourceId>` 或 `name:<小写名字>`，即台账的 source_key。
	Key, SourceID                                   string
	Name, Title, Duties, Persona, AvatarIcon, Notes string
	Skills                                          []Skill
	Routines                                        []Routine
	Memory                                          []Memory
	Secrets                                         []Secret
	// Onboarding 是上手说明（M49；包里没有 = nil）。
	Onboarding *Onboarding
	Warnings   []string
}

// 上手说明的上限（M49）。
const (
	MaxFirstChatRunes      = 400
	MaxReportsRunes        = 200
	MaxOnboardingTriggers  = 5
	MaxTriggerNameRunes    = 100
	MaxTriggerLabelRunes   = 100
	MaxTriggerPromptRunes  = 4000
	onboardingTriggerSrcGH = "github"
)

// OnboardingEvents 是上手说明能建议的 GitHub 事件：GitHubTriggerEvent 去掉发布哨兵专用的 workflow_run_completed。
var OnboardingEvents = []string{
	string(apigen.BotOnboardingIssueOpened), string(apigen.BotOnboardingIssueReopened), string(apigen.BotOnboardingIssueLabeled),
	string(apigen.BotOnboardingMention), string(apigen.BotOnboardingPullRequestOpened),
}

// Onboarding 是归一化后的上手说明：首轮空状态文案、什么时候汇报、建议接的触发，以及是否「先报告，你说了再动手」
// （ReportFirst：只是模板的承诺，给 Web 显示标记用，没有代码强制）。都是数据，从不自动执行。
type Onboarding struct {
	FirstChat, Reports string
	ReportFirst        bool
	Triggers           []OnboardingTrigger
}

// OnboardingTrigger 是一条建议的 GitHub 触发（Source 只有 github）。Label 只对 issue_labeled 有意义。
type OnboardingTrigger struct{ Event, Name, Label, Prompt string }

// Skill 是规范化后的技能；Key 为 Digest(Name, Content)。
type Skill struct{ Key, Name, Description, Content string }

// Routine 是规范化后的例程；Key 为 Digest(Name, Prompt)。Kind 为 cron / every / manual，Cron / Every 已按定时的规则规范化。
type Routine struct{ Key, Name, Prompt, Kind, Cron, Every, Timezone, Description string }

// Memory 是一条记忆；Key 为 Digest("", Content)。
type Memory struct{ Key, Content string }

// Secret 是需要主人重新填写的密钥：只有名字与说明。
type Secret struct{ Name, Description string }

// Digest 是技能 / 例程 / 记忆的内容摘要 `sha256(name + "\n" + body)`（十六进制）；记忆的 name 为空。
func Digest(name, body string) string {
	h := sha256.Sum256([]byte(name + "\n" + body))
	return hex.EncodeToString(h[:])
}

// secretPatterns 是 10 种疑似密钥（与 RokBot 迁移的口径一致）：私钥块、OpenAI / xAI 风格、Anthropic、apikey_、GitHub、
// Slack、AWS Access Key、Google API Key、JWT、Bearer 令牌。
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`\b(?:sk|xai|rk|pk)-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bapikey_[a-f0-9_]{40,}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{24,}\b`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
	regexp.MustCompile(`\b[Bb]earer\s+[A-Za-z0-9._~+/-]{24,}=*`),
}

// RedactSecrets 把疑似密钥替换成 Redacted，返回替换后的文本与替换处数。
func RedactSecrets(s string) (string, int) {
	n := 0
	for _, re := range secretPatterns {
		s = re.ReplaceAllStringFunc(s, func(string) string { n++; return Redacted })
	}
	return s, n
}

var (
	sourceIDRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	skillNameRe = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	nonSlugRe   = regexp.MustCompile(`[^a-z0-9]+`)
	// secretValueKey 认出密钥项里的值字段（value、token、password、apiKey、secret、key、credential…）。
	secretValueKey = regexp.MustCompile(`(?i)value|token|password|passwd|secret|key|credential|cookie`)
)

// warner 收集一个范围（全包或一个 Bot）的警告：未知字段与脱敏处数最后汇总成一条。
type warner struct {
	list       []string
	ignored    []string
	redactions int
}

func (w *warner) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if len(w.list) < maxWarnings && !slices.Contains(w.list, msg) {
		w.list = append(w.list, msg)
	}
}

// ignore 记下 obj 里不在 allowed 中的字段（path 为它们的父路径）。
func (w *warner) ignore(path string, obj map[string]any, allowed ...string) {
	for _, k := range sortedKeys(obj) {
		if !slices.Contains(allowed, k) {
			w.ignored = append(w.ignored, path+"."+k)
		}
	}
}

func (w *warner) finish() []string {
	if n := len(w.ignored); n > 0 {
		shown := strings.Join(w.ignored[:min(n, 8)], "、")
		if n > 8 {
			shown += " 等"
		}
		w.warn("已忽略 %d 个未定义字段：%s", n, shown)
	}
	if w.redactions > 0 {
		w.warn("已移除 %d 处疑似密钥或令牌", w.redactions)
	}
	if w.list == nil {
		return []string{}
	}
	return w.list
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Normalize 校验并归一化一个 `oryn.bot` v1 包。结构性问题（不是 JSON 对象、schema / version 不对、没有 Bot、Bot 缺名字、
// 嵌套过深）回 400，超过 MaxPackageBytes 回 413；其余问题（未知字段、超限、截断、密钥、非法技能名与时间）修正后记成警告。
// now 只用于校验 cron 表达式是否还会触发。
func Normalize(raw []byte, now time.Time) (*Package, error) {
	if len(raw) > MaxPackageBytes {
		return nil, &Error{Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "Bot 包超过 2 MiB"}
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, invalid("Bot 包不是有效的 JSON：%v", err)
	}
	if dec.More() {
		return nil, invalid("Bot 包只能有一个 JSON 值")
	}
	if depth(root) > MaxDepth {
		return nil, invalid("Bot 包嵌套超过 %d 层", MaxDepth)
	}
	top, ok := root.(map[string]any)
	if !ok {
		return nil, invalid("Bot 包需要是 JSON 对象")
	}
	if s, _ := top["schema"].(string); s != Schema {
		return nil, invalid("不是 Oryn 的 Bot 包（schema 应为 %s）", Schema)
	}
	if v, ok := top["version"].(json.Number); !ok || v.String() != strconv.Itoa(Version) {
		return nil, invalid("不支持的 Bot 包版本 %s（当前支持 %d）", clip(fmt.Sprint(top["version"]), 20), Version)
	}
	var w warner
	w.ignore("$", top, "schema", "version", "source", "bots")
	out := &Package{}
	if src, ok := top["source"].(map[string]any); ok {
		w.ignore("$.source", src, "product", "exportedAt")
		out.Product = text(&w, src["product"], maxSourceTextRunes, "source.product", true)
		out.ExportedAt = text(&w, src["exportedAt"], 40, "source.exportedAt", true)
	}
	list, ok := top["bots"].([]any)
	if !ok || len(list) == 0 {
		return nil, invalid("Bot 包里没有 Bot（bots 需要是非空数组）")
	}
	if len(list) > MaxBots {
		w.warn("Bot 超过 %d 个，只保留前 %d 个", MaxBots, MaxBots)
		list = list[:MaxBots]
	}
	for i, item := range list {
		b, err := normalizeBot(item, i, now)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out.Bots, func(o Bot) bool { return o.Key == b.Key }) {
			w.warn("bots[%d]「%s」与前面的 Bot 来源相同，已跳过", i, b.Name)
			continue
		}
		out.Bots = append(out.Bots, b)
	}
	out.Warnings = w.finish()
	return out, nil
}

// depth 返回 JSON 值的嵌套层数：标量为 0，每层数组 / 对象加 1。
func depth(v any) int {
	d := 0
	switch t := v.(type) {
	case map[string]any:
		for _, c := range t {
			d = max(d, depth(c))
		}
		return d + 1
	case []any:
		for _, c := range t {
			d = max(d, depth(c))
		}
		return d + 1
	}
	return 0
}

func normalizeBot(item any, i int, now time.Time) (Bot, error) {
	obj, ok := item.(map[string]any)
	if !ok {
		return Bot{}, invalid("bots[%d] 需要是对象", i)
	}
	var w warner
	w.ignore("bots["+strconv.Itoa(i)+"]", obj, "sourceId", "name", "title", "duties", "persona", "avatarIcon", "skills", "routines",
		"memory", "notes", "secrets", "onboarding")
	b := Bot{Name: text(&w, obj["name"], identity.MaxNameRunes, "名字", true)}
	if b.Name == "" {
		return Bot{}, invalid("bots[%d] 缺少名字（name）", i)
	}
	if v, ok := obj["sourceId"]; ok && v != nil {
		if s, ok := v.(string); ok && sourceIDRe.MatchString(s) {
			b.SourceID = s
		} else {
			w.warn("sourceId 不合规则（[A-Za-z0-9._:-]，≤128 个字符），已忽略；按名字识别来源")
		}
	}
	if b.SourceID != "" {
		b.Key = "id:" + b.SourceID
	} else {
		b.Key = "name:" + strings.ToLower(b.Name)
	}
	b.Title = text(&w, obj["title"], identity.MaxTitleRunes, "头衔（title）", true)
	b.Duties = text(&w, obj["duties"], identity.MaxPersonaRunes, "工作内容（duties）", false)
	b.Persona = text(&w, obj["persona"], identity.MaxPersonaRunes, "persona", false)
	if icon := text(&w, obj["avatarIcon"], 64, "头像图标", true); icon != "" {
		if glyph.Single(icon, identity.MaxAvatarIconBytes) {
			b.AvatarIcon = icon
		} else {
			w.warn("头像图标不是单个字形，已忽略")
		}
	}
	b.Notes = text(&w, obj["notes"], bots.MaxNotesRunes, "备忘（notes）", false)

	for j, it := range items(&w, obj["skills"], MaxSkills, "技能") {
		if sk, ok := normalizeSkill(&w, it, j, b.Skills); ok {
			b.Skills = append(b.Skills, sk)
		}
	}
	for j, it := range items(&w, obj["routines"], MaxRoutines, "例程") {
		if r, ok := normalizeRoutine(&w, it, j, now); ok {
			if slices.ContainsFunc(b.Routines, func(o Routine) bool { return o.Key == r.Key }) {
				w.warn("例程「%s」重复，已合并", r.Name)
				continue
			}
			b.Routines = append(b.Routines, r)
		}
	}
	for j, it := range items(&w, obj["memory"], MaxMemory, "记忆") {
		if s, ok := it.(string); ok {
			it = map[string]any{"content": s}
		}
		m, ok := it.(map[string]any)
		if !ok {
			w.warn("记忆第 %d 条格式无效，已跳过", j+1)
			continue
		}
		w.ignore("memory["+strconv.Itoa(j)+"]", m, "content")
		c := text(&w, m["content"], MaxMemoryRunes, "记忆", false)
		if c == "" {
			continue
		}
		key := Digest("", c)
		if !slices.ContainsFunc(b.Memory, func(o Memory) bool { return o.Key == key }) {
			b.Memory = append(b.Memory, Memory{Key: key, Content: c})
		}
	}
	for j, it := range items(&w, obj["secrets"], MaxSecrets, "密钥") {
		if s, ok := it.(string); ok {
			it = map[string]any{"name": s}
		}
		m, ok := it.(map[string]any)
		if !ok {
			w.warn("密钥第 %d 项格式无效，已跳过", j+1)
			continue
		}
		dropped := false
		for _, k := range sortedKeys(m) {
			switch {
			case k == "name" || k == "description":
			case secretValueKey.MatchString(k):
				dropped = true
			default:
				w.ignored = append(w.ignored, "secrets["+strconv.Itoa(j)+"]."+k)
			}
		}
		name := text(&w, m["name"], MaxSecretNameRunes, "密钥名", true)
		if dropped {
			w.warn("密钥「%s」带的值已丢弃：Oryn 只保留需要重新填写的名字", name)
		}
		if name == "" || slices.ContainsFunc(b.Secrets, func(o Secret) bool { return o.Name == name }) {
			continue
		}
		b.Secrets = append(b.Secrets, Secret{Name: name, Description: text(&w, m["description"], MaxSecretDescRunes, "密钥说明", true)})
	}
	b.Onboarding = normalizeOnboarding(&w, obj["onboarding"], "bots["+strconv.Itoa(i)+"]")
	b.Warnings = w.finish()
	return b, nil
}

// items 取一个列表字段：缺省为空；不是数组时警告并忽略；超过 max 时只保留前 max 项。
func items(w *warner, v any, max int, label string) []any {
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		w.warn("%s需要是数组，已忽略", label)
		return nil
	}
	if len(list) > max {
		w.warn("%s超过 %d 项，只保留前 %d 项", label, max, max)
		list = list[:max]
	}
	return list
}

// normalizeOnboarding 归一化 Bot 的 onboarding：不是对象时警告并忽略；文本按上限截断；触发最多 MaxOnboardingTriggers 条，
// source 不是 github、事件不在 OnboardingEvents 里、没有 prompt 的丢弃并警告；没有名字的按事件起名。全空 → nil。
func normalizeOnboarding(w *warner, v any, path string) *Onboarding {
	if v == nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		w.warn("onboarding 需要是对象，已忽略")
		return nil
	}
	w.ignore(path+".onboarding", m, "firstChat", "reports", "reportFirst", "triggers")
	o := Onboarding{
		FirstChat: text(w, m["firstChat"], MaxFirstChatRunes, "上手说明的 firstChat", false),
		Reports:   text(w, m["reports"], MaxReportsRunes, "上手说明的 reports", true),
	}
	switch v := m["reportFirst"].(type) {
	case nil:
	case bool:
		o.ReportFirst = v
	default:
		w.warn("上手说明的 reportFirst 需要是布尔值，已忽略")
	}
	for j, it := range items(w, m["triggers"], MaxOnboardingTriggers, "建议的触发") {
		t, ok := it.(map[string]any)
		if !ok {
			w.warn("建议的触发第 %d 项格式无效，已跳过", j+1)
			continue
		}
		w.ignore(path+".onboarding.triggers["+strconv.Itoa(j)+"]", t, "source", "event", "name", "label", "prompt")
		if src := text(w, t["source"], 40, "建议的触发的 source", true); src != "" && src != onboardingTriggerSrcGH {
			w.warn("建议的触发第 %d 项来源「%s」不支持（只支持 github），已跳过", j+1, src)
			continue
		}
		ev := text(w, t["event"], 40, "建议的触发的 event", true)
		if !slices.Contains(OnboardingEvents, ev) {
			w.warn("建议的触发第 %d 项的事件「%s」不支持，已跳过", j+1, ev)
			continue
		}
		tr := OnboardingTrigger{Event: ev, Name: text(w, t["name"], MaxTriggerNameRunes, "建议的触发名", true),
			Prompt: text(w, t["prompt"], MaxTriggerPromptRunes, "建议的触发的 prompt", false)}
		if tr.Prompt == "" {
			w.warn("建议的触发第 %d 项没有 prompt，已跳过", j+1)
			continue
		}
		if tr.Name == "" {
			tr.Name = ev
		}
		if ev == string(apigen.BotOnboardingIssueLabeled) {
			tr.Label = text(w, t["label"], MaxTriggerLabelRunes, "建议的触发的 label", true)
		}
		o.Triggers = append(o.Triggers, tr)
	}
	if o.FirstChat == "" && o.Reports == "" && !o.ReportFirst && len(o.Triggers) == 0 {
		return nil
	}
	return &o
}

// API 把上手说明转成 API 形状（nil → nil）。
func (o *Onboarding) API() *apigen.BotOnboarding {
	if o == nil {
		return nil
	}
	out := &apigen.BotOnboarding{FirstChat: opt(o.FirstChat), Reports: opt(o.Reports)}
	if o.ReportFirst {
		out.ReportFirst = new(true)
	}
	for _, t := range o.Triggers {
		out.Triggers = append(out.Triggers, apigen.BotOnboardingTrigger{Source: new(apigen.BotOnboardingTriggerSourceGithub),
			Event: apigen.BotOnboardingEvent(t.Event), Name: t.Name, Label: opt(t.Label), Prompt: t.Prompt})
	}
	return out
}

func normalizeSkill(w *warner, it any, j int, prev []Skill) (Skill, bool) {
	m, ok := it.(map[string]any)
	if !ok {
		w.warn("技能第 %d 项格式无效，已跳过", j+1)
		return Skill{}, false
	}
	w.ignore("skills["+strconv.Itoa(j)+"]", m, "name", "description", "content")
	raw := text(w, m["name"], maxRawSkillNameRunes, "技能名", true)
	content, fmDesc, stripped := stripFrontmatter(text(w, m["content"], -1, "技能正文", false))
	label := raw
	if label == "" {
		label = "第 " + strconv.Itoa(j+1) + " 项"
	}
	if stripped {
		w.warn("技能「%s」正文开头的 frontmatter 已去掉", label)
	}
	if strings.TrimSpace(content) == "" {
		w.warn("技能「%s」没有正文，已跳过", label)
		return Skill{}, false
	}
	if len(content) > bots.MaxSkillContentBytes {
		w.warn("技能「%s」的正文超过 64 KiB，已截断", label)
		content = truncateBytes(content, bots.MaxSkillContentBytes)
	}
	name := SkillSlug(raw, content)
	if name != raw {
		w.warn("技能名「%s」不符合规则（a-z、0-9、-，≤40 个字符），已改为「%s」", label, name)
	}
	if base := name; slices.ContainsFunc(prev, func(o Skill) bool { return o.Name == name }) {
		for n := 2; slices.ContainsFunc(prev, func(o Skill) bool { return o.Name == name }); n++ {
			suffix := "-" + strconv.Itoa(n)
			name = strings.TrimRight(base[:min(len(base), 40-len(suffix))], "-") + suffix
		}
		w.warn("技能名「%s」重复，已改为「%s」", base, name)
	}
	desc := text(w, m["description"], bots.MaxSkillDescriptionRunes, "技能「"+label+"」的说明", true)
	if desc == "" {
		desc = oneLine(fmDesc)
	}
	if desc == "" {
		desc = label
	}
	desc = clip(desc, bots.MaxSkillDescriptionRunes)
	if _, _, err := bots.ValidateSkill(name, desc, content); err != nil {
		w.warn("技能「%s」无效（%v），已跳过", label, err)
		return Skill{}, false
	}
	return Skill{Key: Digest(name, content), Name: name, Description: desc, Content: content}, true
}

// SkillSlug 把技能名规范成 `^[a-z0-9-]{1,40}$`：小写，其余字符连成的段换成 -，去首尾 -，截到 40；什么都不剩（如全是中文）时
// 用 `skill-<正文摘要前 8 位>`。
func SkillSlug(name, content string) string {
	if skillNameRe.MatchString(name) {
		return name
	}
	s := strings.Trim(nonSlugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	s = strings.TrimRight(s[:min(len(s), 40)], "-")
	if s == "" {
		s = "skill-" + Digest(name, content)[:8]
	}
	return s
}

// stripFrontmatter 去掉正文开头的 `---` frontmatter（外来的 name / description 等），返回正文、其中的 description 与是否去掉了。
func stripFrontmatter(s string) (body, desc string, stripped bool) {
	if !strings.HasPrefix(s, "---\n") {
		return s, "", false
	}
	rest := s[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return s, "", false
	}
	after := rest[end+len("\n---"):]
	if after != "" && !strings.HasPrefix(after, "\n") {
		return s, "", false
	}
	for line := range strings.SplitSeq(rest[:end], "\n") {
		if v, ok := strings.CutPrefix(line, "description:"); ok {
			desc = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return strings.TrimLeft(after, "\n"), desc, true
}

func normalizeRoutine(w *warner, it any, j int, now time.Time) (Routine, bool) {
	m, ok := it.(map[string]any)
	if !ok {
		w.warn("例程第 %d 项格式无效，已跳过", j+1)
		return Routine{}, false
	}
	w.ignore("routines["+strconv.Itoa(j)+"]", m, "name", "prompt", "cron", "every", "timezone", "description")
	name := text(w, m["name"], MaxRoutineNameRunes, "例程名", true)
	if name == "" {
		name = "导入的例程 " + strconv.Itoa(j+1)
		w.warn("例程第 %d 项没有名字，已命名为「%s」", j+1, name)
	}
	prompt := text(w, m["prompt"], MaxRoutinePromptRunes, "例程「"+name+"」的 prompt", false)
	if prompt == "" {
		w.warn("例程「%s」没有 prompt，已跳过", name)
		return Routine{}, false
	}
	r := Routine{Key: Digest(name, prompt), Name: name, Prompt: prompt, Kind: KindManual, Timezone: "UTC",
		Description: text(w, m["description"], MaxRoutineDescRunes, "例程「"+name+"」的说明", true)}
	cronExpr := text(w, m["cron"], 120, "例程「"+name+"」的 cron", true)
	every := text(w, m["every"], 40, "例程「"+name+"」的 every", true)
	tz := text(w, m["timezone"], 64, "例程「"+name+"」的时区", true)
	if cronExpr == "" && every == "" {
		if tz != "" && validTimezone(tz) {
			r.Timezone = tz
		}
		return r, true
	}
	if cronExpr != "" && every != "" {
		w.warn("例程「%s」同时给了 cron 与 every，只用 cron", name)
		every = ""
	}
	in := schedule.Input{Mode: schedule.ModeNewThread, Name: "x", Prompt: "x", Kind: KindEvery, Every: every, Timezone: tz}
	orig := "every " + every
	if cronExpr != "" {
		in.Kind, in.Cron, in.Every = KindCron, cronExpr, ""
		orig = "cron " + cronExpr
	}
	if tz == "" {
		w.warn("例程「%s」没有时区，按 UTC", name)
	} else {
		orig += "（时区 " + tz + "）"
	}
	norm, _, err := schedule.Validate(in, now)
	if err != nil {
		note := "原触发时间：" + orig + "，Oryn 无法识别，已改为手动触发"
		w.warn("例程「%s」的%s", name, note)
		r.Description = clip(strings.TrimLeft(r.Description+"；"+note, "；"), MaxRoutineDescRunes)
		if tz != "" && validTimezone(tz) {
			r.Timezone = tz
		}
		return r, true
	}
	r.Kind, r.Cron, r.Every, r.Timezone = norm.Kind, norm.Cron, norm.Every, norm.Timezone
	return r, true
}

func validTimezone(tz string) bool {
	_, err := time.LoadLocation(tz)
	return err == nil && tz != "Local"
}

// text 取一个文本字段：去掉换行与制表符以外的控制字符，统一换行，去首尾空白；oneLine 时空白控制字符换成空格；
// 先脱敏再按 maxRunes（<0 = 不限）截断并警告。不是字符串（数字、布尔除外）时警告并当作空。
func text(w *warner, v any, maxRunes int, label string, single bool) string {
	var s string
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		s = t
	case json.Number:
		s = t.String()
	case bool:
		s = strconv.FormatBool(t)
	default:
		w.warn("%s格式无效，已忽略", label)
		return ""
	}
	s = clean(s)
	if single {
		s = oneLine(s)
	}
	s, n := RedactSecrets(s)
	w.redactions += n
	if maxRunes >= 0 && utf8.RuneCountInString(s) > maxRunes {
		w.warn("%s超过 %d 字，已截断", label, maxRunes)
		s = strings.TrimSpace(clip(s, maxRunes))
	}
	return s
}

// clean 统一换行为 \n，去掉其余控制字符与非法 UTF-8，去首尾空白。
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, s)
	return strings.TrimSpace(s)
}

// oneLine 把空白控制字符换成空格（再折叠首尾）。
func oneLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s))
}

// clip 截到 n 个字符。
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// truncateBytes 在字符边界上截到不超过 n 字节。
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
