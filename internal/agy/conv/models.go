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
	media     bool // 音频与视频输入
	efforts   []string
	def       string
}

var (
	effortsLMH  = []string{"low", "medium", "high"}
	effortsLMHX = []string{"low", "medium", "high", "xhigh"}
	effortsAll  = []string{"minimal", "low", "medium", "high", "xhigh"}
)

// modelTable 照 Core 的 packages/catalog/src/compat/rules/providers/antigravity-cli.kdl（agy acp 1.5.12 的名单、窗口、输出上限与档位）；
// 音视频输入照同目录 classes/gemini.kdl 的 input-modalities。
var modelTable = map[string]modelMeta{
	"gemini-4-carbon":   {"Gemini 4 Carbon", 1_048_576, 262_144, true, true, effortsLMH, "medium"},
	"gemini-4-argon":    {"Gemini 4 Argon", 1_048_576, 65_536, true, true, effortsLMH, "medium"},
	"gemini-4-hydrogen": {"Gemini 4 Hydrogen", 1_048_576, 262_144, true, true, effortsLMHX, "medium"},
	// agy 1.5.12 打开 Neon 会话时是 high。
	"gemini-4-neon":     {"Gemini 4 Neon", 1_048_576, 262_144, true, true, effortsLMHX, "high"},
	"gemini-helium":     {"Gemini Helium", 1_048_576, 262_144, true, true, effortsAll, "high"},
	"gemini-3.8-flash":  {"Gemini 3.8 Flash", 1_048_576, 65_536, true, true, effortsLMH, "medium"},
	"claude-opus-5-5":   {"Claude Opus 5.5", 1_000_000, 128_000, true, false, effortsLMH, "medium"},
	"claude-sonnet-5-5": {"Claude Sonnet 5.5", 1_000_000, 128_000, true, false, effortsLMH, "medium"},
	// agy 不给它思考档位：id 本身钉住了 medium。
	"gpt-oss-120b-medium": {"GPT-OSS 120B (Medium)", 131_072, 32_768, false, false, nil, ""},
}

// InTable 报告 id 在不在元数据表里。
func InTable(id string) bool {
	_, ok := modelTable[id]
	return ok
}

// MediaInputs 报告 id 是不是已知能收音频与视频的 Gemini（认带档位后缀的形）。模型能收不等于 agy 能传：
// 声明与发送之前都要再看连接的握手能力。
func MediaInputs(id string) bool {
	if m, ok := modelTable[id]; ok {
		return m.media
	}
	base, level := cutEffort(id)
	return level != "" && modelTable[base].media
}

// ModelMeta 返回模型 id 的元数据。efforts 是 agy 为它报的思考档位（可空）：非空时以它为准，否则用表里的。
// 窗口取 min(DeclaredContextWindow, 模型本身的窗口)；表外的模型窗口按 FallbackContextWindow、只收文本、输出上限保守。
// Input 只列文本与图片：音频与视频取决于连接的握手能力，由网关按 MediaInputs 补。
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

// knownEfforts 是 agy 的档位名（thought_level 的取值，也用作模型值的后缀），由低到高；Core 的模型配置只认这些。
var knownEfforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// cutEffort 切下模型值末尾的档位后缀；没有时 level 为空。
func cutEffort(value string) (base, level string) {
	for _, e := range knownEfforts {
		if b, ok := strings.CutSuffix(value, "-"+e); ok {
			return b, e
		}
	}
	return value, ""
}

// sortEfforts 去重、去掉不认识的档位，由低到高排（MapEffort 按两端取最低与最高档）。
func sortEfforts(levels []string) []string {
	var out []string
	for _, e := range knownEfforts {
		if slices.Contains(levels, e) {
			out = append(out, e)
		}
	}
	return out
}

// Discovered 是在 agy 里选中一个模型后看到的配置；零值表示什么都没看到。
type Discovered struct {
	// Levels 是 thought_level 的可选值；LevelsKnown 为真而 Levels 为空表示这个模型没有思考档位。
	Levels      []string
	LevelsKnown bool
	// Default 是选中后的当前档位。Inherited 为真时它与换模型之前的相同，分不清是默认还是沿用，表里的默认优先。
	Default   string
	Inherited bool
	// Window 是 agy 报的上下文窗口；0 = 没报。
	Window int
}

// rosterGroup 是名单里的一个模型：values 是它在 agy 里的取值，levels 是取值后缀给出的档位（裸 id 时为空）。
type rosterGroup struct {
	id     string
	values []string
	levels []string
}

// groupValues 把 model 的可选值归成模型。agy 依登录身份不同，可能只广播带档位后缀的值（gemini-4-hydrogen-high，
// Core #19638）：没有裸 id 的这类值按后缀并成一个模型。以 -disabled 结尾的值（账号不再提供的模型）不收。顺序按首次出现。
func groupValues(values []string) []rosterGroup {
	bare := make(map[string]bool, len(values))
	for _, v := range values {
		bare[v] = true
	}
	var out []rosterGroup
	index := map[string]int{}
	for _, v := range values {
		if v == "" || strings.HasSuffix(v, "-disabled") {
			continue
		}
		id, level := cutEffort(v)
		if level == "" || bare[id] || InTable(v) {
			id, level = v, ""
		}
		i, seen := index[id]
		if !seen {
			i = len(out)
			index[id] = i
			out = append(out, rosterGroup{id: id})
		}
		out[i].values = append(out[i].values, v)
		if level != "" {
			out[i].levels = append(out[i].levels, level)
		}
	}
	return out
}

// ProbeValues 返回逐个查看模型配置时要选中的取值：每个模型一个，档位已由后缀给出的模型只取第一个。
func ProbeValues(values []string) []string {
	groups := groupValues(values)
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.values[0]
	}
	return out
}

// Roster 由 agy 的 model 可选值生成模型名单。found 是逐个模型看到的配置，按取值或模型 id 索引；没看到的照元数据表，
// 不拿别的模型的档位顶替。带后缀的模型档位取各后缀。
func Roster(values []string, found map[string]Discovered) []agyapi.Model {
	groups := groupValues(values)
	out := make([]agyapi.Model, 0, len(groups))
	for _, g := range groups {
		d := found[g.id]
		if len(g.levels) > 0 {
			d.Levels, d.LevelsKnown = g.levels, true
			for _, v := range g.values {
				if w := found[v].Window; w > 0 {
					d.Window = w
					break
				}
			}
		}
		levels := sortEfforts(d.Levels)
		if meta, ok := modelTable[g.id]; ok && len(meta.efforts) == 0 {
			levels = nil
		}
		m := ModelMeta(g.id, levels)
		if d.LevelsKnown && len(d.Levels) == 0 {
			m.Efforts, m.DefaultEffort = nil, ""
		}
		if slices.Contains(m.Efforts, d.Default) && (!d.Inherited || !InTable(g.id)) {
			m.DefaultEffort = d.Default
		}
		switch {
		case d.Window <= 0:
		case InTable(g.id):
			m.ContextWindow = min(m.ContextWindow, d.Window)
		default:
			m.ContextWindow = min(DeclaredContextWindow, d.Window)
		}
		out = append(out, m)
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
