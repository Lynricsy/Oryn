// Package templates 是内置的 Bot 模板（M47）：每个 `*.oryn-bot.json` 是一个 `oryn.bot` v1 包（只含 persona、技能、例程，
// M49 起另有上手说明 onboarding），「从模板创建」走与导入相同的预览与确认（见 internal/bots/importer）。
package templates

import "embed"

// FS 是全部模板文件。
//
//go:embed *.oryn-bot.json
var FS embed.FS

// Suffix 是模板文件的后缀；文件名去掉它即模板 id。
const Suffix = ".oryn-bot.json"

// SourceIDPrefix 是模板里 Bot 的 sourceId 前缀：`oryn-template:<模板 id>`（导入台账的来源键即 `id:` + sourceId）。
const SourceIDPrefix = "oryn-template:"

// Order 是模板的展示顺序（模板 id）。
var Order = []string{
	"researcher", "writer", "code-reviewer", "daily-briefing",
	"pr-review", "ci-triage", "issue-triage", "bug-repro", "dep-upgrade", "security-sweep",
	"release-notes", "release-readiness", "docs-sync", "weekly-report",
}

// 模板分类（M49，只用于展示，不进包格式）；值与 OpenAPI BotTemplate.category 的枚举一致。
const (
	CategoryCoding  = "coding"  // 写代码与评审
	CategoryTriage  = "triage"  // 分诊与排查
	CategoryRelease = "release" // 发布
	CategoryReports = "reports" // 简报与汇报
	CategoryGeneral = "general" // 研究与写作
)

// Category 是每个模板的分类（模板 id → 分类）。
var Category = map[string]string{
	"researcher":        CategoryGeneral,
	"writer":            CategoryGeneral,
	"docs-sync":         CategoryGeneral,
	"code-reviewer":     CategoryCoding,
	"pr-review":         CategoryCoding,
	"dep-upgrade":       CategoryCoding,
	"ci-triage":         CategoryTriage,
	"issue-triage":      CategoryTriage,
	"bug-repro":         CategoryTriage,
	"security-sweep":    CategoryTriage,
	"release-notes":     CategoryRelease,
	"release-readiness": CategoryRelease,
	"daily-briefing":    CategoryReports,
	"weekly-report":     CategoryReports,
}
