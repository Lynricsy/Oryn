package importer

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots/templates"
)

//go:embed prompts/export.zh.md prompts/export.en.md
var prompts embed.FS

// Prompt 返回给旧助手的导出提示词：lang 为 en 时英文，其余中文。主人把它复制给别的助手，让它按 `oryn.bot` v1 输出 JSON。
func Prompt(lang string) string {
	name := "prompts/export.zh.md"
	if lang == string(apigen.BotImportPromptEn) {
		name = "prompts/export.en.md"
	}
	b, err := prompts.ReadFile(name)
	if err != nil {
		panic(err) // embed 的文件总在
	}
	return string(b)
}

// Templates 返回内置模板（按 templates.Order）：id 为文件名去掉后缀，名字与一句话介绍取包里唯一那个 Bot 的 name 与 title。
func Templates() ([]apigen.BotTemplate, error) {
	out := make([]apigen.BotTemplate, 0, len(templates.Order))
	for _, id := range templates.Order {
		raw, err := templates.FS.ReadFile(id + templates.Suffix)
		if err != nil {
			return nil, err
		}
		var p apigen.BotPackage
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("模板 %s: %w", id, err)
		}
		if len(p.Bots) != 1 {
			return nil, fmt.Errorf("模板 %s 应只有一个 Bot", id)
		}
		b := p.Bots[0]
		out = append(out, apigen.BotTemplate{ID: id, Name: b.Name, Summary: strings.TrimSpace(deref(b.Title)), Package: p})
	}
	return out, nil
}
