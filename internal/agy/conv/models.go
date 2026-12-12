package conv

import (
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// 上下文窗口（计划默认 19）：agy 的设置里写 contextWindow 512K，目录里声明 440,000，让 omp 的压缩先于 agy 自己的压缩触发。
const (
	DeclaredContextWindow = 440_000
	// FallbackContextWindow 是元数据表之外的模型的保守窗口。
	FallbackContextWindow = 200_000
	// fallbackMaxTokens 是表外模型的保守输出上限。
	fallbackMaxTokens = 32_768
)

type modelMeta struct {
	name      string
	context   int
	maxTokens int
	images    bool
	efforts   []string
	def       string
}

var (
	effortsLMH  = []string{"low", "medium", "high"}
	effortsLMHX = []string{"low", "medium", "high", "xhigh"}
)

// modelTable 照 Core 的 packages/catalog/src/compat/rules/providers/antigravity-cli.kdl（agy acp 1.5.12 的名单、窗口、输出上限与档位）。
var modelTable = map[string]modelMeta{
	"gemini-4-carbon":   {"Gemini 4 Carbon", 1_048_576, 262_144, true, effortsLMH, "medium"},
	"gemini-4-argon":    {"Gemini 4 Argon", 1_048_576, 65_536, true, effortsLMH, "medium"},
	"gemini-4-hydrogen": {"Gemini 4 Hydrogen", 1_048_576, 262_144, true, effortsLMHX, "medium"},
	// agy 1.5.12 打开 Neon 会话时是 high。
	"gemini-4-neon":     {"Gemini 4 Neon", 1_048_576, 262_144, true, effortsLMHX, "high"},
	"gemini-3.8-flash":  {"Gemini 3.8 Flash", 1_048_576, 65_536, true, effortsLMH, "medium"},
	"claude-opus-5-5":   {"Claude Opus 5.5", 1_000_000, 128_000, true, effortsLMH, "medium"},
	"claude-sonnet-5-5": {"Claude Sonnet 5.5", 1_000_000, 128_000, true, effortsLMH, "medium"},
	// agy 不给它思考档位：id 本身钉住了 medium。
	"gpt-oss-120b-medium": {"GPT-OSS 120B (Medium)", 131_072, 32_768, false, nil, ""},
}

// ModelMeta 返回模型 id 的元数据。efforts 是 agy 为它报的思考档位（可空）：非空时以它为准，否则用表里的。
// 窗口取 min(DeclaredContextWindow, 模型本身的窗口)；表外的模型窗口按 FallbackContextWindow、只收文本、输出上限保守。
func ModelMeta(id string, efforts []string) agyapi.Model {
	meta, ok := modelTable[id]
	if !ok {
		meta = modelMeta{name: displayName(id), context: FallbackContextWindow, maxTokens: fallbackMaxTokens}
	}
	if len(efforts) > 0 {
		meta.efforts = efforts
	}
	m := agyapi.Model{
		ID:            id,
		Name:          meta.name,
		Efforts:       slices.Clone(meta.efforts),
		ContextWindow: min(meta.context, DeclaredContextWindow),
		MaxTokens:     meta.maxTokens,
		Input:         []string{"text"},
	}
	if meta.images {
		m.Input = append(m.Input, "image")
	}
	if len(m.Efforts) > 0 {
		switch {
		case slices.Contains(m.Efforts, meta.def):
			m.DefaultEffort = meta.def
		case slices.Contains(m.Efforts, "medium"):
			m.DefaultEffort = "medium"
		default:
			m.DefaultEffort = m.Efforts[0]
		}
	}
	return m
}

// displayName 由 id 生成显示名：按 - 切开、首字母大写（gemini-5-foo → Gemini 5 Foo）。
func displayName(id string) string {
	parts := strings.Split(id, "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

// knownEfforts 是 agy 用作模型值后缀的档位名。
var knownEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// Roster 由 session/new 的 configOptions 生成模型名单：models 是 model 的可选值，levels 是 thought_level 的可选值。
// agy 依登录身份不同，可能只广播带档位后缀的值（gemini-4-hydrogen-high，Core #19638）：没有裸 id 的这类值按后缀并成一个模型，
// 档位取各后缀。以 -disabled 结尾的值（账号不再提供的模型）不收。顺序按首次出现。
func Roster(models, levels []string) []agyapi.Model {
	bare := make(map[string]bool, len(models))
	for _, v := range models {
		bare[v] = true
	}
	var order []string
	efforts := map[string][]string{}
	for _, v := range models {
		if v == "" || strings.HasSuffix(v, "-disabled") {
			continue
		}
		id, level := v, ""
		for _, e := range knownEfforts {
			if base, ok := strings.CutSuffix(v, "-"+e); ok && !bare[base] {
				if _, inTable := modelTable[v]; !inTable {
					id, level = base, e
				}
				break
			}
		}
		if _, seen := efforts[id]; !seen {
			order = append(order, id)
			efforts[id] = nil
		}
		if level != "" {
			efforts[id] = append(efforts[id], level)
		}
	}
	out := make([]agyapi.Model, 0, len(order))
	for _, id := range order {
		ef := efforts[id]
		if len(ef) == 0 {
			ef = levels
			if _, inTable := modelTable[id]; inTable && len(modelTable[id].efforts) == 0 {
				ef = nil
			}
		}
		out = append(out, ModelMeta(id, ef))
	}
	return out
}

// AgyModelValue 是 omp 的模型 id 在 agy 里的 model 取值（照 Core 的 agyModelValue）：agy 广播了裸 id 就用它（档位另发 thought_level）；
// 否则依次试请求的档位与默认档的后缀形；都没有时用裸 id。advertised 为空时不做判断。
func AgyModelValue(id, effort, defaultEffort string, advertised []string) string {
	if len(advertised) == 0 || slices.Contains(advertised, id) {
		return id
	}
	for _, level := range []string{effort, defaultEffort} {
		if level != "" && slices.Contains(advertised, id+"-"+level) {
			return id + "-" + level
		}
	}
	return id
}

// MapEffort 把请求的 reasoning_effort 映射成 thought_level 的取值：在档位里就用它；minimal 取最低档，xhigh / max 取最高档；
// 其余（包括 persistent：它是持久模式而不是推理深度，照 omp 回退到默认档）或空返回默认档。efforts 为空（模型不支持档位）时返回空串。
func MapEffort(requested string, efforts []string, def string) string {
	if len(efforts) == 0 {
		return ""
	}
	if def == "" || !slices.Contains(efforts, def) {
		def = efforts[0]
		if slices.Contains(efforts, "medium") {
			def = "medium"
		}
	}
	switch {
	case requested == "":
		return def
	case slices.Contains(efforts, requested):
		return requested
	case requested == "minimal" || requested == "none":
		return efforts[0]
	case requested == "xhigh" || requested == "max":
		return efforts[len(efforts)-1]
	}
	return def
}
