package importer

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots/templates"
	"github.com/Lynricsy/Oryn/internal/redact"
)

var testNow = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

// pkg 拼一个只有一个 Bot 的包。
func pkg(bot map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"schema": "oryn.bot", "version": 1, "bots": []any{bot}})
	return b
}

func hasWarning(list []string, sub string) bool {
	for _, w := range list {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

func TestNormalizeErrors(t *testing.T) {
	deep := any("x")
	for range MaxDepth {
		deep = []any{deep}
	}
	deepBot := map[string]any{"name": "a", "notes": deep}
	cases := []struct {
		name   string
		raw    []byte
		status int
		msg    string
	}{
		{"不是 JSON", []byte("{"), 400, "不是有效的 JSON"},
		{"两个值", []byte(`{} {}`), 400, "只能有一个"},
		{"数组", []byte(`[]`), 400, "JSON 对象"},
		{"schema 不对", []byte(`{"schema":"rokbot.migrate","version":1,"bots":[{"name":"a"}]}`), 400, "schema"},
		{"版本 2", []byte(`{"schema":"oryn.bot","version":2,"bots":[{"name":"a"}]}`), 400, "版本"},
		{"版本是字符串", []byte(`{"schema":"oryn.bot","version":"1","bots":[{"name":"a"}]}`), 400, "版本"},
		{"没有 Bot", []byte(`{"schema":"oryn.bot","version":1,"bots":[]}`), 400, "没有 Bot"},
		{"bots 不是数组", []byte(`{"schema":"oryn.bot","version":1,"bots":{}}`), 400, "没有 Bot"},
		{"Bot 不是对象", []byte(`{"schema":"oryn.bot","version":1,"bots":["a"]}`), 400, "需要是对象"},
		{"缺名字", pkg(map[string]any{"title": "x"}), 400, "缺少名字"},
		{"名字全是空白与控制字符", pkg(map[string]any{"name": " \u0001\n "}), 400, "缺少名字"},
		{"嵌套过深", pkg(deepBot), 400, "嵌套超过"},
		{"超过 2 MiB", pkg(map[string]any{"name": "a", "persona": strings.Repeat("x", MaxPackageBytes)}), 413, "2 MiB"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Normalize(c.raw, testNow)
			var e *Error
			require.ErrorAs(t, err, &e)
			assert.Equal(t, c.status, e.Status)
			assert.Contains(t, e.Message, c.msg)
		})
	}
	// 恰好 14 层可以
	ok := any("x")
	for range MaxDepth - 3 { // $ → bots → bot → notes 已占 3 层
		ok = []any{ok}
	}
	_, err := Normalize(pkg(map[string]any{"name": "a", "notes": ok}), testNow)
	require.NoError(t, err)
}

func TestNormalizeBot(t *testing.T) {
	cases := []struct {
		name  string
		bot   map[string]any
		check func(t *testing.T, b Bot)
	}{
		{"最小包没有警告", map[string]any{"name": " Ada ", "persona": "你是研究员。"}, func(t *testing.T, b Bot) {
			assert.Equal(t, "Ada", b.Name)
			assert.Equal(t, "name:ada", b.Key)
			assert.Equal(t, "你是研究员。", b.Persona)
			assert.Empty(t, b.Warnings)
		}},
		{"sourceId 作来源键", map[string]any{"name": "Ada", "sourceId": "grok:42"}, func(t *testing.T, b Bot) {
			assert.Equal(t, "id:grok:42", b.Key)
		}},
		{"非法 sourceId 退回名字", map[string]any{"name": "Ada", "sourceId": "a b/c"}, func(t *testing.T, b Bot) {
			assert.Equal(t, "name:ada", b.Key)
			assert.True(t, hasWarning(b.Warnings, "sourceId"))
		}},
		{"未知字段丢弃并汇总", map[string]any{"name": "Ada", "effort": "high", "computerBinding": "orb-x",
			"skills": []any{map[string]any{"name": "a", "description": "d", "content": "c", "files": []any{}}}}, func(t *testing.T, b Bot) {
			assert.True(t, hasWarning(b.Warnings, "已忽略 3 个未定义字段"), b.Warnings)
			assert.True(t, hasWarning(b.Warnings, "bots[0].computerBinding"))
			assert.True(t, hasWarning(b.Warnings, "skills[0].files"))
		}},
		{"截断并警告", map[string]any{"name": strings.Repeat("名", 50), "title": strings.Repeat("t", 81),
			"persona": strings.Repeat("p", 30001), "notes": strings.Repeat("n", 1501)}, func(t *testing.T, b Bot) {
			assert.Equal(t, strings.Repeat("名", 40), b.Name)
			assert.Len(t, b.Title, 80)
			assert.Len(t, b.Persona, 30000)
			assert.Len(t, b.Notes, 1500)
			assert.True(t, hasWarning(b.Warnings, "名字超过 40 字"))
			assert.True(t, hasWarning(b.Warnings, "persona超过 30000 字"))
		}},
		{"控制字符去掉、单行字段折成一行", map[string]any{"name": "A\u0000da", "title": "x\ny", "persona": "a\r\nb\u0007"}, func(t *testing.T, b Bot) {
			assert.Equal(t, "Ada", b.Name)
			assert.Equal(t, "x y", b.Title)
			assert.Equal(t, "a\nb", b.Persona)
		}},
		{"头像不是单个字形", map[string]any{"name": "Ada", "avatarIcon": "abc"}, func(t *testing.T, b Bot) {
			assert.Empty(t, b.AvatarIcon)
			assert.True(t, hasWarning(b.Warnings, "头像图标"))
		}},
		{"密钥脱敏", map[string]any{"name": "Ada", "persona": "用 sk-ant-abcdefghijklmnopqrstuvwxyz 调用",
			"skills": []any{map[string]any{"name": "a", "description": "d", "content": "token: ghp_abcdefghijklmnopqrstuvwxyz0123"}}}, func(t *testing.T, b Bot) {
			assert.Equal(t, "用 "+Redacted+" 调用", b.Persona)
			assert.Equal(t, "token: "+Redacted, b.Skills[0].Content)
			assert.True(t, hasWarning(b.Warnings, "已移除 2 处疑似密钥"))
		}},
		{"secrets 只留名字与说明", map[string]any{"name": "Ada", "secrets": []any{
			map[string]any{"name": "GITHUB_TOKEN", "description": "推送", "value": "ghp_x", "apiKey": "k"},
			"NOTION_TOKEN", map[string]any{"name": "GITHUB_TOKEN"}}}, func(t *testing.T, b Bot) {
			assert.Equal(t, []Secret{{Name: "GITHUB_TOKEN", Description: "推送"}, {Name: "NOTION_TOKEN"}}, b.Secrets)
			assert.True(t, hasWarning(b.Warnings, "带的值已丢弃"))
			assert.False(t, hasWarning(b.Warnings, "未定义字段"), "值字段不算未知字段，也不回显")
		}},
		{"技能名规范化与去重", map[string]any{"name": "Ada", "skills": []any{
			map[string]any{"name": "Weekly Report!", "description": "d", "content": "a"},
			map[string]any{"name": "weekly-report", "description": "d", "content": "b"},
			map[string]any{"name": "周报", "description": "d", "content": "c"},
			map[string]any{"name": "ok", "description": "", "content": "   "},
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Skills, 3)
			assert.Equal(t, "weekly-report", b.Skills[0].Name)
			assert.Equal(t, "weekly-report-2", b.Skills[1].Name)
			assert.Regexp(t, `^skill-[0-9a-f]{8}$`, b.Skills[2].Name)
			assert.True(t, hasWarning(b.Warnings, "技能名「Weekly Report!」不符合规则"))
			assert.True(t, hasWarning(b.Warnings, "技能「ok」没有正文"))
			assert.Equal(t, Digest("weekly-report", "a"), b.Skills[0].Key)
		}},
		{"剥外来 frontmatter，说明缺省取它", map[string]any{"name": "Ada", "skills": []any{
			map[string]any{"name": "x", "content": "---\nname: other\ndescription: \"写周报时用\"\n---\n\n# 正文"},
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Skills, 1)
			assert.Equal(t, "# 正文", b.Skills[0].Content)
			assert.Equal(t, "写周报时用", b.Skills[0].Description)
			assert.True(t, hasWarning(b.Warnings, "frontmatter"))
		}},
		{"技能正文超 64 KiB 截断", map[string]any{"name": "Ada", "skills": []any{
			map[string]any{"name": "x", "description": "d", "content": strings.Repeat("字", 30000)},
		}}, func(t *testing.T, b Bot) {
			assert.LessOrEqual(t, len(b.Skills[0].Content), 64<<10)
			assert.True(t, hasWarning(b.Warnings, "超过 64 KiB"))
		}},
		{"例程：合法 cron / every 保留", map[string]any{"name": "Ada", "routines": []any{
			map[string]any{"name": "早报", "prompt": "p", "cron": " 0  9 * * 1-5 ", "timezone": "Asia/Shanghai"},
			map[string]any{"name": "巡检", "prompt": "q", "every": "90m", "timezone": "UTC"},
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Routines, 2)
			assert.Equal(t, Routine{Key: Digest("早报", "p"), Name: "早报", Prompt: "p", Kind: KindCron, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai"}, b.Routines[0])
			assert.Equal(t, KindEvery, b.Routines[1].Kind)
			assert.Equal(t, "1h30m0s", b.Routines[1].Every)
			assert.Empty(t, b.Warnings)
		}},
		{"例程：不合法退成手动并写进说明", map[string]any{"name": "Ada", "routines": []any{
			map[string]any{"name": "a", "prompt": "p", "cron": "every monday", "timezone": "Asia/Shanghai", "description": "周报"},
			map[string]any{"name": "b", "prompt": "p", "cron": "0 9 * * *", "timezone": "Mars/Base"},
			map[string]any{"name": "c", "prompt": "p", "every": "10s"},
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Routines, 3)
			for _, r := range b.Routines {
				assert.Equal(t, KindManual, r.Kind, r.Name)
				assert.Empty(t, r.Cron+r.Every)
			}
			assert.Equal(t, "周报；原触发时间：cron every monday（时区 Asia/Shanghai），Oryn 无法识别，已改为手动触发", b.Routines[0].Description)
			assert.Equal(t, "Asia/Shanghai", b.Routines[0].Timezone)
			assert.Contains(t, b.Routines[1].Description, "时区 Mars/Base")
			assert.Equal(t, "UTC", b.Routines[1].Timezone)
			assert.True(t, hasWarning(b.Warnings, "例程「c」没有时区，按 UTC"))
		}},
		{"例程：缺 prompt 跳过、缺名字补名、同时给 cron 与 every", map[string]any{"name": "Ada", "routines": []any{
			map[string]any{"name": "a"},
			map[string]any{"prompt": "p", "cron": "0 9 * * *", "every": "1h", "timezone": "UTC"},
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Routines, 1)
			assert.Equal(t, "导入的例程 2", b.Routines[0].Name)
			assert.Equal(t, KindCron, b.Routines[0].Kind)
			assert.True(t, hasWarning(b.Warnings, "没有 prompt"))
			assert.True(t, hasWarning(b.Warnings, "只用 cron"))
		}},
		{"例程 prompt 截断", map[string]any{"name": "Ada", "routines": []any{
			map[string]any{"name": "a", "prompt": strings.Repeat("p", 20001)}}}, func(t *testing.T, b Bot) {
			assert.Len(t, b.Routines[0].Prompt, 20000)
		}},
		{"记忆：字符串与对象、去重、截断", map[string]any{"name": "Ada", "memory": []any{
			"喜欢简短", map[string]any{"content": "喜欢简短"}, map[string]any{"content": strings.Repeat("m", 2001)}, 3,
		}}, func(t *testing.T, b Bot) {
			require.Len(t, b.Memory, 2)
			assert.Equal(t, "喜欢简短", b.Memory[0].Content)
			assert.Len(t, b.Memory[1].Content, 2000)
			assert.True(t, hasWarning(b.Warnings, "记忆第 4 条格式无效"))
			assert.True(t, hasWarning(b.Warnings, "记忆超过 2000 字"))
		}},
		{"列表超限只保留前若干项", map[string]any{"name": "Ada", "memory": func() []any {
			out := make([]any, MaxMemory+5)
			for i := range out {
				out[i] = strings.Repeat("m", i+1)
			}
			return out
		}()}, func(t *testing.T, b Bot) {
			assert.Len(t, b.Memory, MaxMemory)
			assert.True(t, hasWarning(b.Warnings, "记忆超过 500 项"))
		}},
		{"列表字段类型不对", map[string]any{"name": "Ada", "skills": "x"}, func(t *testing.T, b Bot) {
			assert.Empty(t, b.Skills)
			assert.True(t, hasWarning(b.Warnings, "技能需要是数组"))
		}},
		{"onboarding：文本截断、触发上限与事件白名单", map[string]any{"name": "Ada", "onboarding": map[string]any{
			"firstChat": strings.Repeat("f", MaxFirstChatRunes+1), "reports": "每周一\n早 9 点", "reportFirst": true, "extra": 1,
			"triggers": []any{
				map[string]any{"event": "pull_request_opened", "name": "PR", "prompt": strings.Repeat("p", MaxTriggerPromptRunes+1)},
				map[string]any{"source": "github", "event": "issue_labeled", "label": "bug", "prompt": "复现", "x": 1},
				map[string]any{"event": "mention", "label": "ignored", "prompt": "看看"},
				map[string]any{"event": "workflow_run_completed", "prompt": "发布哨兵专用"},
				map[string]any{"source": "slack", "event": "mention", "prompt": "不支持的来源"},
				map[string]any{"event": "issue_opened"},
				"x",
			},
		}}, func(t *testing.T, b Bot) {
			o := b.Onboarding
			require.NotNil(t, o)
			assert.Len(t, o.FirstChat, MaxFirstChatRunes)
			assert.Equal(t, "每周一 早 9 点", o.Reports, "reports 单行")
			assert.True(t, o.ReportFirst)
			assert.True(t, *o.API().ReportFirst)
			require.Len(t, o.Triggers, 3, "只取前 5 项，再丢掉不合规的")
			assert.Equal(t, OnboardingTrigger{Event: "pull_request_opened", Name: "PR", Prompt: strings.Repeat("p", MaxTriggerPromptRunes)}, o.Triggers[0])
			assert.Equal(t, OnboardingTrigger{Event: "issue_labeled", Name: "issue_labeled", Label: "bug", Prompt: "复现"}, o.Triggers[1])
			assert.Equal(t, OnboardingTrigger{Event: "mention", Name: "mention", Prompt: "看看"}, o.Triggers[2], "label 只对 issue_labeled")
			assert.True(t, hasWarning(b.Warnings, "firstChat超过 400 字"), b.Warnings)
			assert.True(t, hasWarning(b.Warnings, "prompt超过 4000 字"))
			assert.True(t, hasWarning(b.Warnings, "建议的触发超过 5 项"))
			assert.True(t, hasWarning(b.Warnings, "「workflow_run_completed」不支持"))
			assert.True(t, hasWarning(b.Warnings, "来源「slack」不支持"))
			assert.True(t, hasWarning(b.Warnings, "bots[0].onboarding.extra"))
			assert.True(t, hasWarning(b.Warnings, "bots[0].onboarding.triggers[1].x"))
			api := o.API()
			require.Len(t, api.Triggers, 3)
			assert.Equal(t, "bug", *api.Triggers[1].Label)
			assert.Nil(t, api.Triggers[0].Label)
		}},
		{"onboarding：reportFirst 不是布尔值时忽略", map[string]any{"name": "Ada", "onboarding": map[string]any{
			"reports": "r", "reportFirst": "yes"}}, func(t *testing.T, b Bot) {
			require.NotNil(t, b.Onboarding)
			assert.False(t, b.Onboarding.ReportFirst)
			assert.Nil(t, b.Onboarding.API().ReportFirst, "否 = 省略")
			assert.True(t, hasWarning(b.Warnings, "reportFirst 需要是布尔值"))
		}},
		{"onboarding：只有 reportFirst 也算", map[string]any{"name": "Ada", "onboarding": map[string]any{"reportFirst": true}},
			func(t *testing.T, b Bot) {
				require.NotNil(t, b.Onboarding)
				assert.True(t, b.Onboarding.ReportFirst)
				assert.Empty(t, b.Warnings)
			}},
		{"onboarding：类型不对或全空时没有", map[string]any{"name": "Ada", "onboarding": "x"}, func(t *testing.T, b Bot) {
			assert.Nil(t, b.Onboarding)
			assert.True(t, hasWarning(b.Warnings, "onboarding 需要是对象"))
		}},
		{"onboarding：空对象", map[string]any{"name": "Ada", "onboarding": map[string]any{"triggers": []any{}}}, func(t *testing.T, b Bot) {
			assert.Nil(t, b.Onboarding)
			assert.Empty(t, b.Warnings)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := Normalize(pkg(c.bot), testNow)
			require.NoError(t, err)
			require.Len(t, p.Bots, 1)
			c.check(t, p.Bots[0])
		})
	}
}

func TestNormalizePackageLevel(t *testing.T) {
	list := make([]any, MaxBots+2)
	for i := range list {
		list[i] = map[string]any{"name": "Bot" + strings.Repeat("x", i)}
	}
	list[1] = map[string]any{"name": "BOT"} // 与 bots[0] 同名（忽略大小写）
	raw, _ := json.Marshal(map[string]any{"schema": "oryn.bot", "version": 1, "extra": true,
		"source": map[string]any{"product": "Grok Bot", "exportedAt": "2026-12-01T00:00:00Z", "by": "x"}, "bots": list})
	p, err := Normalize(raw, testNow)
	require.NoError(t, err)
	assert.Len(t, p.Bots, MaxBots-1)
	assert.Equal(t, "Grok Bot", p.Product)
	assert.True(t, hasWarning(p.Warnings, "Bot 超过 20 个"))
	assert.True(t, hasWarning(p.Warnings, "来源相同"))
	assert.True(t, hasWarning(p.Warnings, "$.extra"))
	assert.True(t, hasWarning(p.Warnings, "$.source.by"))
}

func TestRedactSecrets(t *testing.T) {
	cases := map[string]string{
		"私钥":        "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----",
		"OpenAI":    "sk-proj-abcdefghijklmnopqrstuv",
		"xAI":       "xai-abcdefghijklmnopqrstuvwx",
		"Anthropic": "sk-ant-api03-abcdefghijklmnopqrst",
		"apikey_":   "apikey_" + strings.Repeat("a1", 21),
		"GitHub":    "ghp_" + strings.Repeat("A", 30),
		"Slack":     "xoxb-1234567890-abcdef",
		"AWS":       "AKIAABCDEFGHIJKLMNOP",
		"Google":    "AIza" + strings.Repeat("B", 35),
		"JWT":       "eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.SflKxwRJSMeKKF2QT4",
		"Bearer":    "Bearer " + strings.Repeat("t", 30),
	}
	for name, secret := range cases {
		t.Run(name, func(t *testing.T) {
			out, n := redact.Secrets("前 "+secret+" 后", Redacted)
			assert.Equal(t, 1, n)
			assert.Equal(t, "前 "+Redacted+" 后", out)
		})
	}
	out, n := redact.Secrets("sk-short 与普通文本", Redacted)
	assert.Zero(t, n)
	assert.Equal(t, "sk-short 与普通文本", out)
}

// 内置模板都能无警告地通过归一化（表驱动）：顺序、分类、技能数、例程（全是 cron、时区北京时间）、建议的触发；每个都有
// 上手说明，新模板的上手说明带 reportFirst（「先报告，你说了再动手」），persona 与技能也写明。
func TestTemplatesNormalize(t *testing.T) {
	type want struct {
		category    string
		skills      int
		crons       []string
		events      []string
		reportFirst bool
	}
	cases := []struct {
		id string
		want
	}{
		{"researcher", want{templates.CategoryGeneral, 2, nil, nil, false}},
		{"writer", want{templates.CategoryGeneral, 2, nil, nil, false}},
		{"code-reviewer", want{templates.CategoryCoding, 2, nil, nil, false}},
		{"daily-briefing", want{templates.CategoryReports, 1, []string{"0 9 * * 1-5"}, nil, false}},
		{"pr-review", want{templates.CategoryCoding, 1, nil, []string{"pull_request_opened"}, true}},
		{"ci-triage", want{templates.CategoryTriage, 1, []string{"0 9 * * 1"}, nil, true}},
		{"issue-triage", want{templates.CategoryTriage, 1, nil, []string{"issue_opened"}, true}},
		{"bug-repro", want{templates.CategoryTriage, 1, nil, []string{"issue_labeled"}, true}},
		{"dep-upgrade", want{templates.CategoryCoding, 1, []string{"0 10 * * 1"}, nil, true}},
		{"security-sweep", want{templates.CategoryTriage, 1, []string{"30 9 * * 1"}, nil, true}},
		{"release-notes", want{templates.CategoryRelease, 1, nil, nil, true}},
		{"release-readiness", want{templates.CategoryRelease, 1, []string{"30 9 * * 1-5"}, nil, true}},
		{"docs-sync", want{templates.CategoryGeneral, 1, []string{"0 10 * * 3"}, nil, true}},
		{"weekly-report", want{templates.CategoryReports, 1, []string{"0 17 * * 5"}, nil, true}},
	}
	list, err := Templates()
	require.NoError(t, err)
	require.Len(t, list, len(cases))
	files, err := templates.FS.ReadDir(".")
	require.NoError(t, err)
	assert.Len(t, files, len(templates.Order), "每个模板文件都在 Order 里")
	assert.Len(t, templates.Category, len(templates.Order), "每个模板都有分类")
	for i, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			tpl := list[i]
			require.Equal(t, c.id, tpl.ID, "顺序")
			assert.EqualValues(t, c.category, tpl.Category)
			raw, err := templates.FS.ReadFile(tpl.ID + templates.Suffix)
			require.NoError(t, err)
			p, err := Normalize(raw, testNow)
			require.NoError(t, err)
			assert.Empty(t, p.Warnings)
			require.Len(t, p.Bots, 1)
			b := p.Bots[0]
			assert.Empty(t, b.Warnings)
			assert.Equal(t, tpl.Name, b.Name)
			assert.NotEmpty(t, tpl.Summary)
			assert.Contains(t, b.Persona, "你是")
			assert.NotEmpty(t, b.AvatarIcon)
			assert.Len(t, b.Skills, c.skills)
			assert.Equal(t, "id:oryn-template:"+tpl.ID, b.Key)
			id, ok := TemplateIDOfKey(b.Key)
			assert.True(t, ok)
			assert.Equal(t, tpl.ID, id)

			var crons []string
			for _, r := range b.Routines {
				assert.Equal(t, KindCron, r.Kind, "例程用 cron")
				assert.Equal(t, "Asia/Shanghai", r.Timezone)
				crons = append(crons, r.Cron)
			}
			assert.Equal(t, c.crons, crons)

			o := b.Onboarding
			require.NotNil(t, o, "每个模板都有上手说明")
			assert.NotEmpty(t, o.FirstChat)
			assert.NotEmpty(t, o.Reports)
			var events []string
			for _, tr := range o.Triggers {
				events = append(events, tr.Event)
				assert.Contains(t, tr.Prompt, "不要", "触发的指令写明不动手")
			}
			assert.Equal(t, c.events, events)
			assert.Equal(t, o, TemplateOnboarding(b.Key), "运行时按台账来源键取到同一份说明")
			assert.Equal(t, c.reportFirst, o.ReportFirst)
			assert.Equal(t, c.reportFirst, o.API().ReportFirst != nil && *o.API().ReportFirst, "API 形状带 reportFirst")
			if c.reportFirst {
				assert.Contains(t, b.Persona, "先报告，主人说了再动手")
				for _, sk := range b.Skills {
					assert.Contains(t, sk.Content, "## 报告", sk.Name)
				}
			}
		})
	}
	_, ok := TemplateIDOfKey("id:oryn-template:nope")
	assert.False(t, ok, "不是内置模板")
	_, ok = TemplateIDOfKey("name:pr-review")
	assert.False(t, ok)
	assert.Nil(t, TemplateOnboarding("id:grok:1"))
}

// 导出提示词里的 JSON 示例本身是合法的包，且没有警告；两种语言都写明了上限。
func TestPromptExample(t *testing.T) {
	block := regexp.MustCompile("(?s)```json\n(.*?)\n```")
	for _, lang := range []string{"zh", "en"} {
		text := Prompt(lang)
		m := block.FindStringSubmatch(text)
		require.NotNil(t, m, lang)
		p, err := Normalize([]byte(m[1]), testNow)
		require.NoError(t, err, lang)
		assert.Empty(t, p.Warnings, lang)
		require.Len(t, p.Bots, 1)
		assert.Empty(t, p.Bots[0].Warnings, lang)
		assert.Len(t, p.Bots[0].Routines, 1)
		assert.Equal(t, KindCron, p.Bots[0].Routines[0].Kind)
		for _, s := range []string{"oryn.bot", "30000", "64 KiB", "2 MiB"} {
			assert.Contains(t, strings.ReplaceAll(text, ",", ""), s, lang)
		}
	}
	assert.NotEqual(t, Prompt("zh"), Prompt("en"))
	assert.Equal(t, Prompt("zh"), Prompt("xx"), "其它语言缺省中文")
}
