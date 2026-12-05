// Package templates 是内置的 Bot 模板（M47）：每个 `*.oryn-bot.json` 是一个 `oryn.bot` v1 包（只含 persona、技能、例程），
// 「从模板创建」走与导入相同的预览与确认（见 internal/bots/importer）。
package templates

import "embed"

// FS 是全部模板文件。
//
//go:embed *.oryn-bot.json
var FS embed.FS

// Suffix 是模板文件的后缀；文件名去掉它即模板 id。
const Suffix = ".oryn-bot.json"

// Order 是模板的展示顺序（模板 id）。
var Order = []string{"researcher", "writer", "code-reviewer", "daily-briefing"}
