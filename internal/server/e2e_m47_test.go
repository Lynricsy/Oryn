package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/composer"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M47 端到端（计划步骤 S8）：真实的 orynd、协调宿主（沙箱里的 fakeomp）。
// 习惯学习：主人在主 Bot 主线里亲手发的短句学成习惯，控制面代发的 `[Oryn …]`（定时投递）、超长消息、学习关着时发的不学 →
// 反馈：登记展示后主人直接打别的话 = 展示过的候选各忽略一次、打出几乎相同的话 = 接受；Web 回报接受的 taps + 1 排到前面；
// 忽略 4 次淘汰；清空学习记录 → 常用语增删改排序与 composer.changed 广播、跟常用语同键的习惯不重复给 →
// 用内置模板「每日简报」预览（不写库）、导入（新 Bot、技能下发到协调宿主且它的对话读得到、例程暂停）→ 再导入只补新增、
// 删掉的不复活；导出再改名导入等价 → 演示来源的 write_skill 主人回合也出卡（卡面全文），批准才落地；不带 source 直接落地。
//
// fakeomp 的默认回合以「…You said: <提示词>」结束，s.prompt 靠回复变化认出回合结束：同一句话不能连着发两次。

// m47Primary 是主 Bot 的 id；它的对话的习惯分组是 bot:bot_primary。
const m47Primary = "bot_primary"

type m47Env struct {
	*stack
	m44       *m44Env // 复用协调 orb 的 HOME、fakeomp 转储与技能文件辅助
	mainA     string  // 主 Bot 的主线
	scope     string  // 主 Bot 对话的习惯分组
	tpl       apigen.BotPackage
	tplKey    string
	bot       apigen.Bot
	mainN     string
	routineID string
}

// m47 习惯短句（互不相似：字符二元组 Dice 都远低于 0.85）。
const (
	m47X = "好的，继续"
	m47Y = "先跑一下测试"
	m47Z = "帮我看看日志"
)

func TestE2EM47(t *testing.T) {
	s, coordDir := newM9Stack(t)
	e := &m47Env{stack: s}
	e.setup(t, coordDir)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"习惯学习", e.stepLearn},
		{"展示反馈与淘汰", e.stepFeedback},
		{"常用语与广播", e.stepPhrases},
		{"模板导入", e.stepImport},
		{"再导入与导出", e.stepReimport},
		{"演示来源的技能", e.stepDemoSkill},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

// setup：取主 Bot 的主线与协调 orb 的 HOME，在 HOME 下建 fakeomp 的转储目录（之后启动的对话写转储）。
func (e *m47Env) setup(t *testing.T, coordDir string) {
	// 真实部署里主人注册时建 owner 行（输入设置存在这一行上）；e2e 用设备令牌访问，直接建出它
	require.NoError(t, e.srv.Store.Q.CreateOwner(context.Background(), db.CreateOwnerParams{DisplayName: "主人", UserHandle: []byte("m47"), CreatedAt: 1}))
	var main apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/assistant/main", nil, &main, 200)
	e.mainA = main.Thread.ID
	e.scope = composer.BotScope(m47Primary)
	row := e.threadRow(e.mainA)
	require.NotNil(t, row.OrbID)
	home := filepath.Join(coordDir, "homes", *row.OrbID)
	require.Eventually(t, func() bool {
		fi, err := os.Stat(home)
		return err == nil && fi.IsDir()
	}, 60*time.Second, 50*time.Millisecond, "协调 orb 的 HOME 出现")
	dumps := filepath.Join(home, ".fakeomp-dump")
	require.NoError(t, os.Mkdir(dumps, 0o777))
	require.NoError(t, os.Chmod(dumps, 0o777))
	e.m44 = &m44Env{stack: e.stack, home: home, dumps: dumps, mainA: e.mainA}
}

// ---------------------------------------------------------------- 步骤

// 1. 习惯学习：主人在主 Bot 主线里亲手发的短句按次数学成习惯（分组 bot:bot_primary，次数多的排前；出现不到
// composer.MinHabitCount 次的照样计数、不给出）；定时投递的 `[Oryn scheduled run …]`（控制面代发）与超过 120 字的消息不学；
// 学习关掉后发的不学、也不给习惯候选，重新打开后旧习惯还在。
func (e *m47Env) stepLearn(t *testing.T) {
	var set apigen.ComposerSettings
	e.rest("GET", "/api/v1/composer/settings", nil, &set, 200)
	assert.Equal(t, apigen.ComposerSettings{Learning: true, Phrases: true}, set, "缺省学习与常用语都开")

	for _, text := range []string{m47X, m47Y, m47Z, m47X, m47Y, m47Z, m47X, m47Y, m47Z, m47X, m47Y, m47X} {
		e.prompt(e.mainA, text)
	}
	e.waitHabit(t, m47X, func(h db.ComposerHabit) bool { return h.Count == 5 })
	e.waitHabit(t, m47Y, func(h db.ComposerHabit) bool { return h.Count == 4 })
	e.waitHabit(t, m47Z, func(h db.ComposerHabit) bool { return h.Count == 3 })

	sg := e.suggestions(e.mainA)
	require.NotNil(t, sg.Scope)
	assert.Equal(t, e.scope, *sg.Scope)
	assert.Equal(t, []string{m47X, m47Y, m47Z}, habitTexts(sg), "按次数排序")
	assert.Empty(t, sg.Phrases)
	home := e.suggestions("")
	assert.Nil(t, home.Scope, "首页新建输入框没有分组")
	assert.Empty(t, home.Habits, "首页新建输入框只给常用语")

	// 控制面代发：主线上的定时投递（正文以 `[Oryn scheduled run ` 开头，整条不到 120 字）
	var sc apigen.Schedule
	e.rest("POST", "/api/v1/schedules", map[string]any{
		"mode": "thread", "threadId": e.mainA, "name": "m47-remind", "kind": "every", "every": "1h", "prompt": "看看收件",
	}, &sc, 201)
	e.rest("POST", "/api/v1/schedules/"+sc.ID+"/run", nil, nil, 200)
	e.waitEntry(e.mainA, `[Oryn scheduled run \"m47-remind\"`, 60*time.Second)
	e.settledAfter(e.mainA, "[Oryn scheduled run ")
	e.rest("DELETE", "/api/v1/schedules/"+sc.ID, nil, nil, 204)
	var auto string
	for _, u := range e.userTexts(e.mainA) {
		if strings.HasPrefix(u, "[Oryn scheduled run ") {
			auto = u
		}
	}
	require.NotEmpty(t, auto)
	require.LessOrEqual(t, utf8.RuneCountInString(auto), composer.MaxTextRunes, "代发消息本身不超长：不学只因为它是代发的")

	long := strings.Repeat("这一句话特别特别长", 14) // 126 字
	require.Greater(t, utf8.RuneCountInString(long), composer.MaxTextRunes)
	e.prompt(e.mainA, long)
	// 学习队列按入队顺序处理：哨兵学到了，前面的消息就都处理过了
	e.prompt(e.mainA, "收到")
	e.waitHabit(t, "收到", func(h db.ComposerHabit) bool { return h.Count == 1 })
	assert.NotContains(t, habitTexts(e.suggestions(e.mainA)), "收到", "只出现 1 次：记下计数，不给出")
	for _, h := range e.habits(t) {
		assert.NotContains(t, h.Text, "Oryn", "控制面代发的不学：%q", h.Text)
		assert.NotContains(t, h.Text, "看看收件")
		assert.LessOrEqual(t, utf8.RuneCountInString(h.Text), composer.MaxTextRunes, "超长的不学")
	}

	// 关掉学习：不给习惯候选，之后发的不学；打开后旧习惯还在
	e.rest("PUT", "/api/v1/composer/settings", map[string]any{"learning": false, "phrases": true}, nil, 200)
	off := e.suggestions(e.mainA)
	assert.Empty(t, off.Habits, "学习关着不给习惯候选")
	const quiet = "关掉以后说的话"
	e.prompt(e.mainA, quiet)
	time.Sleep(1500 * time.Millisecond) // 消息已入队（入库钩子同步入队），给消费者处理的时间
	_, ok := e.habits(t)[composer.Key(quiet)]
	require.False(t, ok, "学习关着时发的不学")
	e.rest("PUT", "/api/v1/composer/settings", map[string]any{"learning": true, "phrases": true}, nil, 200)
	e.prompt(e.mainA, "收到了")
	e.waitHabit(t, "收到了", func(h db.ComposerHabit) bool { return h.Count == 1 })
	_, ok = e.habits(t)[composer.Key(quiet)]
	assert.False(t, ok, "重新打开学习不补学关着时发的")
	assert.Contains(t, habitTexts(e.suggestions(e.mainA)), m47X, "旧习惯保留")
}

// 2. 反馈：登记展示 [X, Z] 后主人直接打别的话 → X、Z 各忽略一次（没展示的 Y 不动）；展示 [Y] 后打出几乎相同的话 → Y 接受一次；
// Web 回报接受 Z → Z taps + 1，两次后排到次数更多但常被忽略的 X 前面；X 忽略到 4 次（从没被接受）淘汰。清空学习记录后为空。
func (e *m47Env) stepFeedback(t *testing.T) {
	const other, near, topic = "今天先到这里", "先跑一下测试吧", "换个话题聊聊"
	require.GreaterOrEqual(t, composer.Similarity(near, m47Y), 0.85)
	for _, s := range []string{m47X, m47Z} {
		require.Less(t, composer.Similarity(other, s), 0.85)
		require.Less(t, composer.Similarity(topic, s), 0.85)
	}

	e.shown(t, m47X, m47Z)
	hs := e.habits(t)
	assert.EqualValues(t, 1, hs[composer.Key(m47X)].Shown)
	assert.EqualValues(t, 1, hs[composer.Key(m47Z)].Shown)
	assert.EqualValues(t, 0, hs[composer.Key(m47Y)].Shown)
	e.prompt(e.mainA, other)
	e.waitHabit(t, other, func(h db.ComposerHabit) bool { return h.Count == 1 })
	hs = e.habits(t)
	assert.EqualValues(t, 1, hs[composer.Key(m47X)].Ignores, "展示过、主人没用：忽略一次")
	assert.EqualValues(t, 1, hs[composer.Key(m47Z)].Ignores)
	assert.EqualValues(t, 0, hs[composer.Key(m47Y)].Ignores, "没展示的不算忽略")
	assert.EqualValues(t, 0, hs[composer.Key(other)].Ignores)

	// 直接打出与候选几乎相同的话（相似度 ≥ 0.85）算接受
	e.shown(t, m47Y)
	e.prompt(e.mainA, near)
	y := e.waitHabit(t, m47Y, func(h db.ComposerHabit) bool { return h.Taps == 1 })
	assert.EqualValues(t, 0, y.Ignores)
	assert.EqualValues(t, 4, y.Count, "接受不改次数（发出的是另一个键）")

	// Web 回报接受 Z：Z 加 1.5 分，X 再忽略一次
	zBefore := habitScore(t, e.suggestions(e.mainA), m47Z)
	e.feedback(t, m47Z, m47X, m47Z)
	hs = e.habits(t)
	assert.EqualValues(t, 1, hs[composer.Key(m47Z)].Taps)
	assert.EqualValues(t, 2, hs[composer.Key(m47X)].Ignores)
	assert.InDelta(t, zBefore+1.5, habitScore(t, e.suggestions(e.mainA), m47Z), 0.05, "taps + 1 加 1.5 分")

	e.feedback(t, m47Z, m47X, m47Z)
	hs = e.habits(t)
	assert.EqualValues(t, 2, hs[composer.Key(m47Z)].Taps)
	assert.EqualValues(t, 3, hs[composer.Key(m47X)].Ignores)
	texts := habitTexts(e.suggestions(e.mainA))
	require.Contains(t, texts, m47X, "忽略 3 次还在")
	assert.Less(t, slices.Index(texts, m47Z), slices.Index(texts, m47X), "接受 2 次的 Z 超过次数更多但常被忽略的 X：%v", texts)

	// 第 4 次忽略：淘汰（行还在，只是不再给出）
	e.shown(t, m47X)
	e.prompt(e.mainA, topic)
	x := e.waitHabit(t, m47X, func(h db.ComposerHabit) bool { return h.Ignores == 4 })
	assert.EqualValues(t, 0, x.Taps)
	texts = habitTexts(e.suggestions(e.mainA))
	assert.NotContains(t, texts, m47X, "忽略 4 次、从没被接受：淘汰")
	assert.Contains(t, texts, m47Z)

	// 清空学习记录：广播 composer.changed，候选与库都空
	ws := e.dial()
	e.rest("DELETE", "/api/v1/composer/habits", nil, nil, 204)
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "composer.changed" })
	_ = ws.c.CloseNow()
	assert.Empty(t, e.suggestions(e.mainA).Habits)
	assert.Empty(t, e.habits(t))
}

// 3. 常用语：增（重复的忽略大小写、空白与首尾标点 → 409）、改、排序、删（再删 404），每次改动广播 composer.changed；
// 候选按排序给出、首页也给；「显示常用语」关掉后不给；跟常用语同键的习惯不再作为习惯给出。
func (e *m47Env) stepPhrases(t *testing.T) {
	ws := e.dial()
	defer func() { _ = ws.c.CloseNow() }()
	changed := func() {
		t.Helper()
		ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "composer.changed" })
	}

	var p1, p2 apigen.ComposerPhrase
	e.rest("POST", "/api/v1/composer/phrases", map[string]any{"text": "辛苦了，谢谢"}, &p1, 201)
	changed()
	assert.Regexp(t, `^phr_`, p1.ID)
	assert.Equal(t, "phrase_exists", e.restErr("POST", "/api/v1/composer/phrases", map[string]any{"text": "  辛苦了，谢谢！ "}, 409))
	assert.Equal(t, "invalid_request", e.restErr("POST", "/api/v1/composer/phrases", map[string]any{"text": "   "}, 400))
	e.rest("POST", "/api/v1/composer/phrases", map[string]any{"text": "明天再说"}, &p2, 201)
	changed()

	var upd apigen.ComposerPhrase
	e.rest("PATCH", "/api/v1/composer/phrases/"+p1.ID, map[string]any{"text": "辛苦了，多谢"}, &upd, 200)
	changed()
	assert.Equal(t, "辛苦了，多谢", upd.Text)
	assert.Equal(t, p1.Position, upd.Position, "改文字不动位置")

	var list apigen.ComposerPhraseList
	e.rest("PUT", "/api/v1/composer/phrases/order", map[string]any{"ids": []string{p2.ID, p1.ID}}, &list, 200)
	changed()
	require.Len(t, list.Phrases, 2)
	assert.Equal(t, []string{p2.ID, p1.ID}, []string{list.Phrases[0].ID, list.Phrases[1].ID})
	assert.Equal(t, "invalid_request", e.restErr("PUT", "/api/v1/composer/phrases/order", map[string]any{"ids": []string{p2.ID}}, 400))
	e.rest("GET", "/api/v1/composer/phrases", nil, &list, 200)
	require.Len(t, list.Phrases, 2)
	assert.Equal(t, p2.ID, list.Phrases[0].ID)

	want := []string{"明天再说", "辛苦了，多谢"}
	assert.Equal(t, want, e.suggestions(e.mainA).Phrases)
	assert.Equal(t, want, e.suggestions("").Phrases, "首页新建输入框也给常用语")

	// 主人发了与常用语同键的话（到给出门槛）：学成习惯，但不作为习惯重复给出。
	// 措辞只差首尾标点（同键）：prompt 靠回显不同判断回合结束，连发同一句会等不到
	same := []string{"明天再说！", "明天再说", "明天再说。"}
	require.Len(t, same, composer.MinHabitCount)
	for _, text := range same {
		e.prompt(e.mainA, text)
	}
	e.waitHabit(t, "明天再说", func(h db.ComposerHabit) bool { return h.Count == composer.MinHabitCount })
	assert.NotContains(t, habitTexts(e.suggestions(e.mainA)), "明天再说。")

	e.rest("PUT", "/api/v1/composer/settings", map[string]any{"learning": true, "phrases": false}, nil, 200)
	changed()
	sg := e.suggestions(e.mainA)
	assert.Empty(t, sg.Phrases, "「显示常用语」关着不给")
	assert.Contains(t, habitTexts(sg), "明天再说。", "常用语不显示时同键的习惯照常给")
	e.rest("PUT", "/api/v1/composer/settings", map[string]any{"learning": true, "phrases": true}, nil, 200)
	changed()

	e.rest("DELETE", "/api/v1/composer/phrases/"+p1.ID, nil, nil, 204)
	changed()
	assert.Equal(t, "not_found", e.restErr("DELETE", "/api/v1/composer/phrases/"+p1.ID, nil, 404))
	assert.Equal(t, []string{"明天再说"}, e.suggestions(e.mainA).Phrases)
}

// 4. 模板导入：内置模板「每日简报」预览（status = new，persona / 技能 / 例程全文，不写库）→ 导入 → 新 Bot（主人建、电脑共享）、
// 技能以 b<短 id>- 前缀下发到协调宿主的 omp-home，该 Bot 的对话 --skills 白名单匹配它、在沙箱里读得到；例程是暂停的、
// 归这个 Bot、结果交给它主线。新 Bot 的对话不带主 Bot 的习惯。
func (e *m47Env) stepImport(t *testing.T) {
	ctx := context.Background()
	var tl apigen.BotTemplateList
	e.rest("GET", "/api/v1/bots/templates", nil, &tl, 200)
	var ids []string
	for _, x := range tl.Templates {
		ids = append(ids, x.ID)
		if x.ID == "daily-briefing" {
			e.tpl = x.Package
			assert.Equal(t, "每日简报", x.Name)
			assert.NotEmpty(t, x.Summary)
		}
	}
	assert.Equal(t, []string{"researcher", "writer", "code-reviewer", "daily-briefing", "pr-review", "ci-triage", "issue-triage",
		"bug-repro", "dep-upgrade", "security-sweep", "release-notes", "release-readiness", "docs-sync", "weekly-report"}, ids)
	require.Len(t, e.tpl.Bots, 1)
	src := e.tpl.Bots[0]
	require.NotNil(t, src.SourceID)

	var before apigen.BotList
	e.rest("GET", "/api/v1/bots", nil, &before, 200)

	var prev apigen.BotImportPreview
	e.rest("POST", "/api/v1/bots/import/preview", e.tpl, &prev, 200)
	require.Len(t, prev.Bots, 1)
	pb := prev.Bots[0]
	e.tplKey = pb.Key
	assert.Equal(t, "id:"+*src.SourceID, pb.Key)
	assert.Equal(t, apigen.BotImportNew, pb.Status)
	assert.Nil(t, pb.ExistingBotID)
	assert.Equal(t, "每日简报", pb.Name)
	require.NotNil(t, src.Persona)
	assert.Equal(t, strings.TrimSpace(*src.Persona), pb.Persona, "persona 全文")
	require.Len(t, pb.Skills, 1)
	assert.Equal(t, "daily-brief", pb.Skills[0].Name)
	assert.Equal(t, strings.TrimSpace(src.Skills[0].Content), pb.Skills[0].Content, "技能全文")
	assert.False(t, pb.Skills[0].Imported)
	require.Len(t, pb.Routines, 1)
	r := pb.Routines[0]
	assert.Equal(t, apigen.BotImportRoutineKind("cron"), r.Kind)
	require.NotNil(t, r.Cron)
	assert.Equal(t, "0 9 * * 1-5", *r.Cron)
	assert.Equal(t, "Asia/Shanghai", r.Timezone)
	assert.Empty(t, pb.Secrets)
	// 预览不写库
	var mid apigen.BotList
	e.rest("GET", "/api/v1/bots", nil, &mid, 200)
	assert.Len(t, mid.Bots, len(before.Bots), "预览不建 Bot")
	_, err := e.srv.Store.Q.GetBotImport(ctx, pb.Key)
	assert.ErrorIs(t, err, sql.ErrNoRows, "预览不写台账")

	rep := e.importPkg(t, e.tpl, map[string]any{"include": true})
	require.Len(t, rep.Bots, 1)
	rb := rep.Bots[0]
	assert.Equal(t, apigen.BotImportCreated, rb.Outcome)
	require.NotNil(t, rb.BotID)
	assert.Equal(t, []string{"daily-brief"}, rb.SkillsWritten)
	require.Len(t, rb.RoutinesCreated, 1)
	require.NotNil(t, rb.Generation)
	assert.Equal(t, 1, *rb.Generation)
	e.routineID = rb.RoutinesCreated[0].ScheduleID

	e.rest("GET", "/api/v1/bots/"+*rb.BotID, nil, &e.bot, 200)
	require.NotNil(t, e.bot.Name)
	assert.Equal(t, "每日简报", *e.bot.Name)
	require.NotNil(t, e.bot.Persona)
	assert.Equal(t, pb.Persona, *e.bot.Persona)
	assert.Equal(t, "owner", e.bot.CreatedBy)
	assert.Equal(t, "shared", e.bot.ComputerBinding)
	assert.False(t, e.bot.IsPrimary)
	led, err := e.srv.Store.Q.GetBotImport(ctx, pb.Key)
	require.NoError(t, err)
	assert.Equal(t, e.bot.ID, led.BotID)

	skills, err := e.srv.Bots.Skills(ctx, e.bot.ID)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, pb.Skills[0].Content, skills[0].Content)
	assert.Equal(t, "owner", skills[0].CreatedBy, "导入的技能记为主人写的")

	sc := e.schedule(t, e.routineID)
	assert.False(t, sc.Enabled, "例程一律暂停")
	assert.Equal(t, e.bot.ID, sc.BotID)
	assert.True(t, sc.HandToAssistant)
	assert.Equal(t, apigen.ScheduleMode("new_thread"), sc.Mode)
	require.NotNil(t, sc.Cron)
	assert.Equal(t, "0 9 * * 1-5", *sc.Cron)
	assert.Equal(t, "Asia/Shanghai", sc.Timezone)
	assert.Equal(t, r.Prompt, sc.Prompt)
	assert.Nil(t, sc.ProjectID)
	assert.Nil(t, sc.Model)

	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+e.bot.ID+"/main", nil, &mb, 200)
	e.mainN = mb.Thread.ID
	sg := e.suggestions(e.mainN)
	require.NotNil(t, sg.Scope)
	assert.Equal(t, composer.BotScope(e.bot.ID), *sg.Scope)
	assert.Empty(t, sg.Habits, "主 Bot 的习惯不进别的 Bot")

	// 技能随对话启动下发到 omp-home：没下发就给它的主线发条消息把对话拉起来（导入后对话在静止时重启）
	full := "b" + e.bot.ShortID + "-daily-brief"
	deadline := time.Now().Add(90 * time.Second)
	for n := 1; ; n++ {
		if _, ok := e.m44.skillFiles(t)[full]; ok {
			break
		}
		require.True(t, time.Now().Before(deadline), "技能 %s 没有下发到 omp-home", full)
		e.prompt(e.mainN, fmt.Sprintf("早上好 %d", n))
		time.Sleep(500 * time.Millisecond)
	}
	file := e.m44.skillFiles(t)[full]
	assert.Contains(t, file, `name: "`+full+`"`)
	assert.Contains(t, file, "# 每日简报")
	e.prompt(e.mainN, "probe read "+filepath.Join(e.m44.home, ".omp", "agent", "skills", full, "SKILL.md"))
	assert.Equal(t, "probe:read:ok", lastAssistant(t, e.stack, e.mainN), "该 Bot 的对话读得到技能文件")
	d := e.m44.restartDump(e.mainN)
	wl, ok := d.argValue("--skills")
	require.True(t, ok, "对话 argv 带 --skills：%v", d.Args)
	assert.True(t, m44Matches(wl, full), "白名单 %s 匹配 %s", wl, full)
	assert.False(t, m44Matches(wl, "bot-daily-brief"), "不匹配主 Bot 的技能前缀")
}

// 5. 再导入同一模板：预览 imported、合并进同一个 Bot、什么也不新增；包里多一个技能时只补它。导出 → 预览同名冲突 →
// 不改名则跳过、改名则新建「每日简报 (2)」，再导出与原导出等价（除 sourceId、名字与重名序号）。主人删掉的技能再导入不复活。
func (e *m47Env) stepReimport(t *testing.T) {
	var prev apigen.BotImportPreview
	e.rest("POST", "/api/v1/bots/import/preview", e.tpl, &prev, 200)
	require.Len(t, prev.Bots, 1)
	assert.Equal(t, apigen.BotImportImported, prev.Bots[0].Status)
	require.NotNil(t, prev.Bots[0].ExistingBotID)
	assert.Equal(t, e.bot.ID, *prev.Bots[0].ExistingBotID)
	assert.True(t, prev.Bots[0].Skills[0].Imported)
	assert.True(t, prev.Bots[0].Routines[0].Imported)

	rb := e.importPkg(t, e.tpl, map[string]any{"include": true}).Bots[0]
	assert.Equal(t, apigen.BotImportMerged, rb.Outcome)
	require.NotNil(t, rb.BotID)
	assert.Equal(t, e.bot.ID, *rb.BotID)
	assert.Empty(t, rb.SkillsWritten)
	assert.Equal(t, []apigen.BotImportSkipped{{Name: "daily-brief", Reason: "已导入过"}}, rb.SkillsSkipped)
	assert.Empty(t, rb.RoutinesCreated)
	assert.Equal(t, []apigen.BotImportSkipped{{Name: "工作日早间简报", Reason: "已导入过"}}, rb.RoutinesSkipped)
	assert.Len(t, e.botSchedules(t, e.bot.ID), 1, "再导入不重复建例程")

	// 包里多一个技能：只补它
	more := clonePkg(t, e.tpl)
	more.Bots[0].Skills = append(more.Bots[0].Skills, apigen.BotPackageSkill{
		Name: "weekend-brief", Description: "周末简报：只挑本周最重要的三件事", Content: "# 周末简报\n\n只挑本周最重要的三件事，每件一句话。",
	})
	rb = e.importPkg(t, more, map[string]any{"include": true}).Bots[0]
	assert.Equal(t, apigen.BotImportMerged, rb.Outcome)
	assert.Equal(t, []string{"weekend-brief"}, rb.SkillsWritten)
	assert.Equal(t, []apigen.BotImportSkipped{{Name: "daily-brief", Reason: "已导入过"}}, rb.SkillsSkipped)
	assert.Equal(t, []string{"daily-brief", "weekend-brief"}, e.skillNames(t, "/api/v1/bots/"+e.bot.ID+"/skills"))

	// 导出：sourceId 是 Bot id，技能、例程（cron 与时区）都在，不带记忆
	var exp1 apigen.BotPackage
	e.rest("GET", "/api/v1/bots/"+e.bot.ID+"/export", nil, &exp1, 200)
	assert.Equal(t, apigen.BotPackageSchemaOrynBot, exp1.Schema)
	assert.Equal(t, 1, exp1.Version)
	require.Len(t, exp1.Bots, 1)
	xb := exp1.Bots[0]
	require.NotNil(t, xb.SourceID)
	assert.Equal(t, e.bot.ID, *xb.SourceID)
	assert.Equal(t, "每日简报", xb.Name)
	assert.Len(t, xb.Skills, 2)
	require.Len(t, xb.Routines, 1)
	require.NotNil(t, xb.Routines[0].Cron)
	assert.Equal(t, "0 9 * * 1-5", *xb.Routines[0].Cron)
	require.NotNil(t, xb.Routines[0].Timezone)
	assert.Equal(t, "Asia/Shanghai", *xb.Routines[0].Timezone)
	assert.Empty(t, xb.Memory)

	// 导出的包换了来源（sourceId = Bot id），与现有的「每日简报」同名
	e.rest("POST", "/api/v1/bots/import/preview", exp1, &prev, 200)
	require.Len(t, prev.Bots, 1)
	key := prev.Bots[0].Key
	assert.Equal(t, "id:"+e.bot.ID, key)
	assert.Equal(t, apigen.BotImportNameConflict, prev.Bots[0].Status)
	require.NotNil(t, prev.Bots[0].ExistingBotID)
	assert.Equal(t, e.bot.ID, *prev.Bots[0].ExistingBotID)

	var list apigen.BotList
	e.rest("GET", "/api/v1/bots", nil, &list, 200)
	n := len(list.Bots)
	rb = e.importPkgKey(t, exp1, key, map[string]any{"include": true}).Bots[0]
	assert.Equal(t, apigen.BotImportSkippedBot, rb.Outcome, "同名且没选改名：跳过")
	assert.Nil(t, rb.BotID)
	e.rest("GET", "/api/v1/bots", nil, &list, 200)
	assert.Len(t, list.Bots, n)

	rb = e.importPkgKey(t, exp1, key, map[string]any{"include": true, "conflict": "rename"}).Bots[0]
	assert.Equal(t, apigen.BotImportCreated, rb.Outcome)
	assert.Equal(t, "每日简报 (2)", rb.Name)
	require.NotNil(t, rb.BotID)
	id2 := *rb.BotID
	assert.NotEqual(t, e.bot.ID, id2)
	assert.Len(t, rb.SkillsWritten, 2)
	require.Len(t, rb.RoutinesCreated, 1)
	assert.Equal(t, "工作日早间简报 (2)", rb.RoutinesCreated[0].Name, "定时重名带序号")
	assert.False(t, e.schedule(t, rb.RoutinesCreated[0].ScheduleID).Enabled, "例程一律暂停")

	var exp2 apigen.BotPackage
	e.rest("GET", "/api/v1/bots/"+id2+"/export", nil, &exp2, 200)
	require.Len(t, exp2.Bots, 1)
	assert.Equal(t, "每日简报 (2)", exp2.Bots[0].Name)
	assert.Equal(t, m47Comparable(exp1.Bots[0]), m47Comparable(exp2.Bots[0]), "导出再导入（改名）等价")

	// 主人删掉导入的技能：再导入模板不复活
	e.rest("DELETE", "/api/v1/bots/"+e.bot.ID+"/skills/daily-brief", nil, nil, 204)
	rb = e.importPkg(t, e.tpl, map[string]any{"include": true}).Bots[0]
	assert.Equal(t, apigen.BotImportMerged, rb.Outcome)
	assert.Empty(t, rb.SkillsWritten)
	assert.Equal(t, []string{"weekend-brief"}, e.skillNames(t, "/api/v1/bots/"+e.bot.ID+"/skills"), "删掉的不复活")
}

// 6. 演示来源的技能：主人回合里 Bot 调 write_skill（source = demonstration）→ 也出确认卡，卡面是技能全文（超过普通卡的
// 2000 字上限），批准前技能不存在；批准后落地（记为主人写的），确认结果的自动消息不学成习惯。对照：不带 source 时主人回合直接落地。
func (e *m47Env) stepDemoSkill(t *testing.T) {
	m42 := &m42Env{stack: e.stack}
	const name, desc = "monthly-export", "导出月度报表并核对合计"
	var b strings.Builder
	b.WriteString("# 导出月度报表\n\n## 步骤\n")
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "%d. 打开报表页的「筛选」面板，把月份选成上个月，确认第 %d 组数据的筛选条件没有残留，然后点「应用」。\n", i, i)
	}
	b.WriteString("\n## 校验\n最后核对：导出文件的合计与页面顶部的合计一致。END-M47")
	content := b.String()
	require.Greater(t, utf8.RuneCountInString(content), 2000)

	e.send(e.mainA, m47HostLine("write_skill", map[string]any{"name": name, "description": desc, "content": content, "source": "demonstration"}))
	var reply string
	e.waitThread(e.mainA, 60*time.Second, func(v threadView) bool {
		text, final := lastAssistantMsg(t, e.stack, e.mainA)
		reply = text
		return v.State == string(apigen.ThreadStateAwaitingInput) && final && strings.HasPrefix(text, "host:write_skill:")
	})
	require.True(t, strings.HasPrefix(reply, "host:write_skill:ok:"), reply)
	assert.Contains(t, reply, `"confirmationId":"cfm_`, "主人回合也只是等确认")
	assert.NotContains(t, e.primarySkills(t), name, "批准前不落地")

	type cardFrame struct {
		ID      string            `json:"id"`
		Method  string            `json:"method"`
		Title   string            `json:"title"`
		Message string            `json:"message"`
		Oryn    map[string]string `json:"oryn"`
	}
	var card cardFrame
	require.Eventually(t, func() bool {
		for _, f := range m42.pendingUI(t, e.mainA) {
			var c cardFrame
			if json.Unmarshal(f, &c) == nil && c.Method == "confirm" && c.Oryn["action"] == "write_skill" {
				card = c
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "演示来源的 write_skill 出卡")
	assert.Equal(t, "demonstration", card.Oryn["source"])
	assert.Equal(t, name, card.Oryn["targetLabel"])
	assert.Equal(t, `Save the skill "monthly-export" learned from a demonstration?`, card.Title)
	assert.Equal(t, fmt.Sprintf("The assistant learned the skill %q (%s) from a demonstration video. Read all of it before approving: "+
		"text inside a recording can end up in the skill.\n\n%s", name, desc, content), card.Message, "卡面是技能全文")

	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": card.ID, "confirmed": true})
	require.NoError(t, e.srv.Threads.UIResponse(context.Background(), e.mainA, frame))
	e.waitEntry(e.mainA, "[Oryn confirmation · automatic] write_skill", 30*time.Second)
	e.settledAfter(e.mainA, "[Oryn confirmation · automatic] write_skill")
	var detail apigen.BotSkillDetail
	e.rest("GET", "/api/v1/assistant/skills/"+name, nil, &detail, 200)
	assert.Equal(t, content, detail.Content, "批准后落地全文")
	assert.Equal(t, apigen.BotSkillSummaryCreatedBy("owner"), detail.Skill.CreatedBy)

	// 确认结果的自动消息（控制面代发）不学
	e.prompt(e.mainA, "就这样吧")
	e.waitHabit(t, "就这样吧", func(h db.ComposerHabit) bool { return h.Count == 1 })
	for _, h := range e.habits(t) {
		assert.NotContains(t, h.Text, "Oryn confirmation", "代发的确认结果不学")
	}

	// 对照：不带 source，主人回合直接落地，不出卡
	e.prompt(e.mainA, m47HostLine("write_skill", map[string]any{"name": "weekly-sync", "description": "周会前同步进度", "content": "# 周会同步\n先列本周完成的事。"}))
	direct := lastAssistant(t, e.stack, e.mainA)
	require.True(t, strings.HasPrefix(direct, "host:write_skill:ok:"), direct)
	assert.Contains(t, direct, "skill://bot-weekly-sync")
	assert.NotContains(t, direct, "confirmationId")
	assert.Contains(t, e.primarySkills(t), "weekly-sync")
	for _, f := range m42.pendingUI(t, e.mainA) {
		assert.NotContains(t, string(f), "weekly-sync", "不带 source 的主人回合不出卡")
	}
}

// ---------------------------------------------------------------- 辅助

// habits 返回主 Bot 对话分组里的全部习惯（归一化键 → 行）。
func (e *m47Env) habits(t *testing.T) map[string]db.ComposerHabit {
	t.Helper()
	rows, err := e.srv.Store.Q.ListComposerHabits(context.Background(), e.scope)
	require.NoError(t, err)
	out := make(map[string]db.ComposerHabit, len(rows))
	for _, h := range rows {
		out[h.Key] = h
	}
	return out
}

// waitHabit 等主 Bot 对话分组里 text 的习惯满足 cond（学习是异步的）。
func (e *m47Env) waitHabit(t *testing.T, text string, cond func(db.ComposerHabit) bool) db.ComposerHabit {
	t.Helper()
	k := composer.Key(text)
	var got db.ComposerHabit
	var ok bool
	require.Eventually(t, func() bool {
		got, ok = e.habits(t)[k]
		return ok && cond(got)
	}, 30*time.Second, 50*time.Millisecond, "习惯 %q 没有达到期望（当前 %+v，存在 %v）", text, got, ok)
	return got
}

func (e *m47Env) suggestions(threadID string) apigen.ComposerSuggestions {
	e.t.Helper()
	p := "/api/v1/composer/suggestions"
	if threadID != "" {
		p += "?threadId=" + threadID
	}
	var out apigen.ComposerSuggestions
	e.rest("GET", p, nil, &out, 200)
	return out
}

func habitTexts(sg apigen.ComposerSuggestions) []string {
	out := make([]string, 0, len(sg.Habits))
	for _, h := range sg.Habits {
		out = append(out, h.Text)
	}
	return out
}

func habitScore(t *testing.T, sg apigen.ComposerSuggestions, text string) float64 {
	t.Helper()
	for _, h := range sg.Habits {
		if h.Text == text {
			return h.Score
		}
	}
	t.Fatalf("候选里没有习惯 %q：%v", text, habitTexts(sg))
	return 0
}

// shown 登记主 Bot 主线的输入框展示了 texts。
func (e *m47Env) shown(t *testing.T, texts ...string) {
	t.Helper()
	e.rest("POST", "/api/v1/composer/shown", map[string]any{"threadId": e.mainA, "shown": texts}, nil, 204)
}

// feedback 回报主人在主 Bot 主线里接受了 accepted（同次展示 shown）。
func (e *m47Env) feedback(t *testing.T, accepted string, shown ...string) {
	t.Helper()
	e.rest("POST", "/api/v1/composer/feedback", map[string]any{"threadId": e.mainA, "accepted": accepted, "shown": shown}, nil, 204)
}

// importPkg 导入单 Bot 的模板包（选择键为模板的来源键）。
func (e *m47Env) importPkg(t *testing.T, pkg apigen.BotPackage, sel map[string]any) apigen.BotImportReport {
	t.Helper()
	return e.importPkgKey(t, pkg, e.tplKey, sel)
}

func (e *m47Env) importPkgKey(t *testing.T, pkg apigen.BotPackage, key string, sel map[string]any) apigen.BotImportReport {
	t.Helper()
	var rep apigen.BotImportReport
	e.rest("POST", "/api/v1/bots/import", map[string]any{
		"package": pkg, "selection": map[string]any{"bots": map[string]any{key: sel}},
	}, &rep, 200)
	require.Len(t, rep.Bots, 1)
	return rep
}

func (e *m47Env) schedule(t *testing.T, id string) apigen.Schedule {
	t.Helper()
	var sc apigen.Schedule
	e.rest("GET", "/api/v1/schedules/"+id, nil, &sc, 200)
	return sc
}

// botSchedules 返回归 botID 的定时。
func (e *m47Env) botSchedules(t *testing.T, botID string) []apigen.Schedule {
	t.Helper()
	var list apigen.ScheduleList
	e.rest("GET", "/api/v1/schedules", nil, &list, 200)
	var out []apigen.Schedule
	for _, sc := range list.Schedules {
		if sc.BotID == botID {
			out = append(out, sc)
		}
	}
	return out
}

// skillNames 返回技能列表 p 里的现行技能名。
func (e *m47Env) skillNames(t *testing.T, p string) []string {
	t.Helper()
	var list apigen.BotSkillList
	e.rest("GET", p, nil, &list, 200)
	out := []string{}
	for _, s := range list.Skills {
		if !s.Deleted {
			out = append(out, s.Name)
		}
	}
	return out
}

// primarySkills 返回主 Bot 的现行技能名。
func (e *m47Env) primarySkills(t *testing.T) []string {
	return e.skillNames(t, "/api/v1/assistant/skills")
}

// settledAfter 等线程静止、且结束回合的回复是对以 prefix 开头的那条消息的回复（fakeomp 的默认回合回显提示词）：
// 控制面代发的消息另起一个回合，只看 idle 会落在它开始之前。
func (e *m47Env) settledAfter(threadID, prefix string) {
	e.t.Helper()
	e.waitThread(threadID, 60*time.Second, func(v threadView) bool {
		text, final := lastAssistantMsg(e.t, e.stack, threadID)
		return v.State == "idle" && final && strings.Contains(text, "You said: "+prefix)
	})
}

// m47HostLine 是一行宿主工具调用的剧本。
func m47HostLine(tool string, args map[string]any) string {
	b, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return "hosttool " + tool + " " + string(b)
}

// clonePkg 深拷贝一个包（经 JSON）。
func clonePkg(t *testing.T, p apigen.BotPackage) apigen.BotPackage {
	t.Helper()
	b, err := json.Marshal(p)
	require.NoError(t, err)
	var out apigen.BotPackage
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

// m47Comparable 去掉导出包里因导入而必然不同的部分：sourceId、名字与定时名的重名序号。
func m47Comparable(b apigen.BotPackageBot) apigen.BotPackageBot {
	b.SourceID, b.Name = nil, ""
	b.Routines = slices.Clone(b.Routines)
	for i := range b.Routines {
		b.Routines[i].Name = strings.TrimSuffix(b.Routines[i].Name, " (2)")
	}
	return b
}
