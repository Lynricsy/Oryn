package importer

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots/templates"
	"github.com/Lynricsy/Oryn/internal/store/db"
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

// Templates 返回内置模板（按 templates.Order）：id 为文件名去掉后缀，名字与一句话介绍取包里唯一那个 Bot 的 name 与 title，
// 分类取 templates.Category。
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
		cat, ok := templates.Category[id]
		if !ok {
			return nil, fmt.Errorf("模板 %s 没有分类", id)
		}
		b := p.Bots[0]
		out = append(out, apigen.BotTemplate{ID: id, Category: apigen.BotTemplateCategory(cat), Name: b.Name,
			Summary: strings.TrimSpace(deref(b.Title)), Package: p})
	}
	return out, nil
}

// TemplateIDOfKey 从导入台账的来源键（`id:oryn-template:<id>`）取内置模板 id；不是某个内置模板的 → false。
func TemplateIDOfKey(key string) (string, bool) {
	id, ok := strings.CutPrefix(key, "id:"+templates.SourceIDPrefix)
	if !ok || !slices.Contains(templates.Order, id) {
		return "", false
	}
	return id, true
}

// templateOnboarding 是各内置模板归一化后的上手说明（模板 id → 说明；没有说明的不在表里），进程内只算一次。
var templateOnboarding = sync.OnceValue(func() map[string]*Onboarding {
	out := map[string]*Onboarding{}
	for _, id := range templates.Order {
		raw, err := templates.FS.ReadFile(id + templates.Suffix)
		if err != nil {
			continue
		}
		// now 只影响 cron 是否还会触发的校验，与上手说明无关
		p, err := Normalize(raw, time.Now())
		if err != nil || len(p.Bots) != 1 {
			slog.Warn("importer: 内置模板归一化失败", "template", id, "err", err)
			continue
		}
		if o := p.Bots[0].Onboarding; o != nil {
			out[id] = o
		}
	}
	return out
})

// TemplateOnboarding 返回来源键（导入台账的 source_key）所指内置模板的上手说明；不是内置模板或模板没有说明 → nil。
// 运行时读模板文件（不存到 Bot 上）：模板更新后，首轮还没结束的老 Bot 也拿到新说明。
func TemplateOnboarding(sourceKey string) *Onboarding {
	id, ok := TemplateIDOfKey(sourceKey)
	if !ok {
		return nil
	}
	return templateOnboarding()[id]
}

// BotOnboarding 经导入台账反查 Bot 来自的内置模板，返回模板的上手说明；不是从内置模板建的（手写、旧助手导入）→ nil。
func BotOnboarding(ctx context.Context, q *db.Queries, botID string) (*Onboarding, error) {
	rows, err := q.ListBotImportsByBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if o := TemplateOnboarding(r.SourceKey); o != nil {
			return o, nil
		}
	}
	return nil, nil
}
