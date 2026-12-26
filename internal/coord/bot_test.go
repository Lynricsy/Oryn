package coord

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func withBots(e *env) *bots.Service {
	b := bots.New(bots.Config{Now: e.c.cfg.Now}, e.st)
	e.c.SetBots(b)
	return b
}

func (e *env) primary() db.Bot {
	e.t.Helper()
	b, err := e.st.Q.GetPrimaryBot(e.ctx)
	require.NoError(e.t, err)
	return b
}

func resultMap(t *testing.T, r threads.HostToolResult) map[string]any {
	t.Helper()
	require.False(t, r.IsError, r.Text)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.Text), &m))
	return m
}

// 主人回合：update_profile 只改给出的字段并直接生效，写审计；头像两字段互斥替换；校验错误带原错误码。
func TestUpdateProfileOwnerTurn(t *testing.T) {
	e := newEnv(t, true)
	withBots(e)
	a := e.assistant()

	r := e.call(a, ToolUpdateProfile, `{"name":" 酒狐 ","duties":" 巡检服务器。 ","persona":"说话简短。","avatarIcon":"🦊"}`, true)
	m := resultMap(t, r)
	assert.Equal(t, []any{"name", "duties", "persona", "avatar"}, m["changed"])
	b := e.primary()
	assert.Equal(t, "酒狐", deref(b.Name))
	assert.Equal(t, "巡检服务器。", b.Duties)
	assert.Equal(t, "说话简短。", b.Persona)
	assert.Equal(t, "🦊", deref(b.AvatarIcon))

	png := "data:image/png;base64,iVBORw0KGgo="
	resultMap(t, e.call(a, ToolUpdateProfile, `{"title":"工程搭档","avatarImage":"`+png+`"}`, true))
	b = e.primary()
	assert.Equal(t, "酒狐", deref(b.Name), "没给的字段不变")
	assert.Equal(t, "巡检服务器。", b.Duties, "没给的字段不变")
	assert.Equal(t, "工程搭档", deref(b.Title))
	assert.Nil(t, b.AvatarIcon, "换成图片后图标清除")
	assert.Equal(t, png, deref(b.AvatarImage))

	resultMap(t, e.call(a, ToolUpdateProfile, `{"avatarCharacter":"owl"}`, true))
	b = e.primary()
	assert.Equal(t, "owl", deref(b.AvatarCharacter))
	assert.NotEqual(t, png, deref(b.AvatarImage), "图片换成角色的静态小头像")
	resultMap(t, e.call(a, ToolUpdateProfile, `{"title":"搭档"}`, true))
	assert.Equal(t, "owl", deref(e.primary().AvatarCharacter), "没给的字段不变")
	resultMap(t, e.call(a, ToolUpdateProfile, `{"title":"工程搭档","avatarImage":"`+png+`"}`, true))
	b = e.primary()
	assert.Nil(t, b.AvatarCharacter, "换成图片后角色清除")

	resultMap(t, e.call(a, ToolUpdateProfile, `{"title":""}`, true))
	assert.Nil(t, e.primary().Title, "空串清除")

	for args, code := range map[string]string{
		`{}`: CodeInvalid,
		`{"name":"` + strings.Repeat("名", 41) + `"}`:       CodeInvalid,
		`{"persona":"` + strings.Repeat("字", 30001) + `"}`: "too_large",
		`{"duties":"` + strings.Repeat("字", 30001) + `"}`:  "too_large",
		`{"avatarIcon":"robot"}`:                           CodeInvalid,
	} {
		r := e.call(a, ToolUpdateProfile, args, true)
		require.True(t, r.IsError)
		assert.True(t, strings.HasPrefix(r.Text, code+":"), r.Text)
	}
	acts := e.actions()
	require.NotEmpty(t, acts)
	assert.Equal(t, ToolUpdateProfile, acts[0].Action)
	assert.Equal(t, "owner", acts[0].Origin)
}

// 自管理工具只给全局助手；受限的一段不放行。
func TestBotToolsScope(t *testing.T) {
	e := newEnv(t, true)
	withBots(e)
	sp := e.space("s", "")
	spChat := e.spaceChat(sp)
	r := e.call(spChat, ToolSetEffort, `{"level":"low"}`, true)
	require.True(t, r.IsError)
	assert.Contains(t, r.Text, "unknown_tool")
	self := []string{ToolUpdateProfile, ToolSetEffort, ToolWriteSkill, ToolCreateBot, ToolArchiveBot}
	for _, d := range ToolDefs(ToolSet{InSpace: true}) {
		assert.NotContains(t, self, frameName(d), "Space 协调者没有自管理工具")
	}
	for _, name := range self {
		assert.False(t, restrictedMainTools[name], "受限的一段不放行 %s", name)
	}
	// M44：建 Bot 可能已生效（verify），归档重做无害（redo）；两者都在 self 组
	assert.Equal(t, intentVerify, toolIntentClass[ToolCreateBot])
	assert.Equal(t, intentRedo, toolIntentClass[ToolArchiveBot])
	for _, g := range toolGroups {
		if g.name == "self" {
			assert.True(t, g.has(ToolCreateBot))
			assert.True(t, g.has(ToolArchiveBot))
		}
	}
}

// write_skill：版本递增、只留 20 版、删除写墓碑；现行技能以 skills/bot-<name>/SKILL.md 下发。
func TestWriteSkillVersions(t *testing.T) {
	e := newEnv(t, true)
	bs := withBots(e)
	a := e.assistant()

	m := resultMap(t, e.call(a, ToolWriteSkill, `{"name":"weekly-report","description":"Use when writing the weekly report.","content":"# Weekly\n\nList shipped work first."}`, true))
	assert.EqualValues(t, 1, m["version"])
	assert.Equal(t, "skill://bot-weekly-report", m["skill"])
	files, err := bs.SkillFiles(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string][]byte{"skills/bot-weekly-report/SKILL.md": []byte(
		"---\nname: \"bot-weekly-report\"\ndescription: \"Use when writing the weekly report.\"\n---\n\n# Weekly\n\nList shipped work first.")}, files)

	for i := range bots.KeepSkillVersions + 2 {
		resultMap(t, e.call(a, ToolWriteSkill, `{"name":"weekly-report","description":"d","content":"v`+string(rune('a'+i))+`"}`, true))
	}
	vs, err := bs.SkillVersions(e.ctx, "bot_primary", "weekly-report")
	require.NoError(t, err)
	require.Len(t, vs, bots.KeepSkillVersions)
	assert.EqualValues(t, bots.KeepSkillVersions+3, vs[0].Version)
	assert.Equal(t, bots.ByBot, vs[0].CreatedBy)

	for args, code := range map[string]string{
		`{"name":"Bad Name","description":"d","content":"c"}`:                              CodeInvalid,
		`{"name":"x","description":"","content":"c"}`:                                      CodeInvalid,
		`{"name":"x","description":"a\nb","content":"c"}`:                                  CodeInvalid,
		`{"name":"x","description":"d","content":"   "}`:                                   CodeInvalid,
		`{"name":"nope","delete":true}`:                                                    CodeNotFound,
		`{"name":"x","description":"d","content":"` + strings.Repeat("a", 64<<10+1) + `"}`: "too_large",
	} {
		r := e.call(a, ToolWriteSkill, args, true)
		require.True(t, r.IsError, args)
		assert.True(t, strings.HasPrefix(r.Text, code+":"), r.Text)
	}

	resultMap(t, e.call(a, ToolWriteSkill, `{"name":"weekly-report","delete":true}`, true))
	files, err = bs.SkillFiles(e.ctx)
	require.NoError(t, err)
	assert.Empty(t, files, "删除后不再下发")
	vs, err = bs.SkillVersions(e.ctx, "bot_primary", "weekly-report")
	require.NoError(t, err)
	assert.Empty(t, vs[0].Content, "墓碑版")
	assert.Len(t, vs, bots.KeepSkillVersions)
	r := e.call(a, ToolWriteSkill, `{"name":"weekly-report","delete":true}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeNotFound+":"), "已删除的再删 → not_found")
}

// 自动回合：改身份与技能出确认卡（批准后才生效，写入者记为主人）；思考档位直接生效。
func TestBotSelfToolsConfirmInAutoTurn(t *testing.T) {
	ce := newConfirmEnv(t)
	withBots(ce.env)
	asst := ce.assistant()

	r := ce.call(asst, ToolUpdateProfile, `{"name":"小狐","persona":"更俏皮一点。","avatarCharacter":"owl"}`, false)
	m := resultMap(t, r)
	assert.Equal(t, "awaiting_owner", m["status"])
	assert.Nil(t, ce.primary().Name, "批准之前不改")
	profileCard := m["confirmationId"].(string)

	r = ce.call(asst, ToolWriteSkill, `{"name":"tone","description":"Use for casual replies.","content":"Be playful."}`, false)
	skillCard := resultMap(t, r)["confirmationId"].(string)
	skills, err := ce.st.Q.ListCurrentBotSkills(ce.ctx, "bot_primary")
	require.NoError(t, err)
	assert.Empty(t, skills, "批准之前不写")

	var f map[string]any
	require.Eventually(t, func() bool { return len(pending(t, ce.th, asst.ID)) == 2 }, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, json.Unmarshal(pending(t, ce.th, asst.ID)[0], &f))
	oryn := f["oryn"].(map[string]any)
	assert.Equal(t, ToolUpdateProfile, oryn["action"])
	assert.Equal(t, "name, persona, avatar", oryn["targetLabel"])
	// 卡面：对象是 Bot 的名字（主 Bot 还没有名字时取新名字），逐项列出改动；字段名不进显示文字
	assert.Equal(t, map[string]any{"kind": cardUpdateProfile, "object": "小狐", "reason": reasonUnattended,
		"facts": []any{map[string]any{"key": "name", "value": "— → 小狐"}, map[string]any{"key": "persona", "value": "更俏皮一点。"},
			map[string]any{"key": "avatar", "value": "owl", "code": "owl"}}}, oryn["card"])
	assert.Contains(t, f["message"], "更俏皮一点。")

	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(profileCard, true)))
	assert.Equal(t, "[Oryn confirmation · automatic] update_profile bot_primary: approved and done.\nSubject: \"小狐\"\n\n"+nextEpisodeNote, ce.result())
	assert.Equal(t, "小狐", deref(ce.primary().Name))
	assert.Equal(t, "更俏皮一点。", ce.primary().Persona)
	assert.Equal(t, "owl", deref(ce.primary().AvatarCharacter))

	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(skillCard, true)))
	ce.result()
	skills, err = ce.st.Q.ListCurrentBotSkills(ce.ctx, "bot_primary")
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, bots.ByOwner, skills[0].CreatedBy)

	resultMap(t, ce.call(asst, ToolSetEffort, `{"level":"low"}`, false))
	assert.Equal(t, "low", deref(ce.primary().Effort), "思考档位在自动回合直接生效")
}

// write_skill 带 source = demonstration（M47 C）：主人回合也出卡，卡面是技能全文（超过缺省的 2000 字）；拒绝不写，
// 批准后写入（写入者记为主人）；非法 source、删除带 source → invalid。
func TestWriteSkillDemonstrationConfirms(t *testing.T) {
	ce := newConfirmEnv(t)
	withBots(ce.env)
	asst := ce.assistant()
	content := "# Export invoices\n\n" + strings.Repeat("Click the Export button in the top bar. ", 100) + "THE-END"
	args, err := json.Marshal(map[string]any{"name": "export-invoices", "description": "Use to export invoices.", "content": content, "source": "demonstration"})
	require.NoError(t, err)
	listSkills := func() []db.BotSkill {
		t.Helper()
		skills, err := ce.st.Q.ListCurrentBotSkills(ce.ctx, "bot_primary")
		require.NoError(t, err)
		return skills
	}

	m := resultMap(t, ce.call(asst, ToolWriteSkill, string(args), true))
	assert.Equal(t, "awaiting_owner", m["status"], "主人回合也出卡")
	rejected := m["confirmationId"].(string)
	assert.Empty(t, listSkills(), "批准之前不写")
	var f map[string]any
	require.Eventually(t, func() bool { return len(pending(t, ce.th, asst.ID)) == 1 }, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, json.Unmarshal(pending(t, ce.th, asst.ID)[0], &f))
	assert.Equal(t, map[string]any{"action": ToolWriteSkill, "targetLabel": "export-invoices", "source": "demonstration",
		"card": map[string]any{"kind": cardWriteSkill, "object": "export-invoices", "reason": reasonDemonstration,
			"facts": []any{map[string]any{"key": "description", "value": "Use to export invoices."}}, "params": content}}, f["oryn"])
	msg, _ := f["message"].(string)
	assert.Greater(t, utf8.RuneCountInString(msg), confirmSummaryMax)
	assert.True(t, strings.HasSuffix(msg, content), "卡面是技能全文")

	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(rejected, false)))
	assert.Contains(t, ce.result(), "rejected by the owner.")
	assert.Empty(t, listSkills(), "拒绝不写")

	approved := resultMap(t, ce.call(asst, ToolWriteSkill, string(args), false))["confirmationId"].(string)
	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(approved, true)))
	assert.Contains(t, ce.result(), "approved and done.")
	skills := listSkills()
	require.Len(t, skills, 1)
	assert.Equal(t, "export-invoices", skills[0].Name)
	assert.Equal(t, content, skills[0].Content)
	assert.Equal(t, bots.ByOwner, skills[0].CreatedBy)

	for _, bad := range []string{
		`{"name":"x","description":"d","content":"c","source":"video"}`,
		`{"name":"export-invoices","delete":true,"source":"demonstration"}`,
	} {
		r := ce.call(asst, ToolWriteSkill, bad, true)
		require.True(t, r.IsError, bad)
		assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)
	}
	assert.Len(t, listSkills(), 1, "非法 source 不写也不删")
}

// set_effort 在线切主线档位；default 回到设置；主人改设置里的档位清掉覆盖（D5）。新主线按覆盖起步。
func TestSetEffort(t *testing.T) {
	e := newEnv(t, false)
	withBots(e)
	e.c.SetAgentConfig(fakeHome{"config.yml": []byte("defaultThinkingLevel: medium\n")}, nil)
	conv := e.assistant()
	mainTh, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	mainThinking := func(want string) {
		t.Helper()
		require.Eventually(t, func() bool {
			m, err := e.th.Get(e.ctx, mainTh.ID)
			return err == nil && m.ThinkingLevel != nil && *m.ThinkingLevel == want
		}, 10*time.Second, 20*time.Millisecond, "主线思考档位应为 %s", want)
	}

	r := e.call(conv, ToolSetEffort, `{"level":"turbo"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"))

	resultMap(t, e.call(conv, ToolSetEffort, `{"level":"low"}`, true))
	assert.Equal(t, "low", deref(e.primary().Effort))
	mainThinking("low")

	resultMap(t, e.call(conv, ToolSetEffort, `{"level":"default"}`, true))
	assert.Nil(t, e.primary().Effort)
	mainThinking("medium")

	resultMap(t, e.call(conv, ToolSetEffort, `{"level":"xhigh"}`, true))
	mainThinking("xhigh")
	high := "high"
	_, err = e.c.PutSettings(e.ctx, apigen.AssistantSettings{WebAccess: true, DisabledMcpServers: []string{}, ThinkingLevel: &high})
	require.NoError(t, err)
	assert.Nil(t, e.primary().Effort, "主人改设置清掉 Bot 的覆盖")
	mainThinking("high")

	got, err := e.th.Get(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.NotEqual(t, "xhigh", deref(got.ThinkingLevel), "普通助手对话不受 set_effort 影响")
}

// 助手不能经 oryn 绕过 update_profile / write_skill 改自己。
func TestBotIdentityNativeBypassDenied(t *testing.T) {
	e := newEnv(t, true)
	withBots(e)
	a := e.assistant()
	r := e.call(a, ToolOryn, `{"op":"putAssistantIdentity","args":{"name":"x"}}`, true)
	require.True(t, r.IsError)
	assert.Contains(t, r.Text, "use update_profile instead")
	r = e.call(a, ToolOryn, `{"op":"deleteBotSkill","args":{"name":"x"}}`, true)
	require.True(t, r.IsError)
	assert.Contains(t, r.Text, "use write_skill with delete instead")
}
