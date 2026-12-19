package coord

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M55：没有设置行时是缺省值，用量全 0。
func TestProactiveSettingsDefaults(t *testing.T) {
	e := newEnv(t, true)
	env, err := e.c.ProactiveSettings(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 4, UrgentDaily: 3, FollowupDaily: 1}, env.Settings)
	assert.Equal(t, apigen.ProactiveUsage{}, env.Usage)
}

// M55：越界与超长被拒；改两次文字留一版（主人改的、文字是第一次写的）。
func TestPutProactiveSettings(t *testing.T) {
	e := newEnv(t, true)
	for _, in := range []apigen.ProactiveSettings{
		{NormalDaily: 51}, {NormalDaily: -1}, {UrgentDaily: 51}, {FollowupDaily: 11},
		{Preferences: strings.Repeat("字", 1501)},
	} {
		_, err := e.c.PutProactiveSettings(e.ctx, in)
		assert.Equal(t, CodeInvalid, errCode(err), "%+v", in)
	}
	want := apigen.ProactiveSettings{NormalDaily: 2, UrgentDaily: 1, FollowupDaily: 0, Preferences: "只提跟钱有关的事"}
	env, err := e.c.PutProactiveSettings(e.ctx, want)
	require.NoError(t, err)
	assert.Equal(t, want, env.Settings)
	want.Preferences = "什么都别主动提"
	_, err = e.c.PutProactiveSettings(e.ctx, want)
	require.NoError(t, err)
	got, err := e.c.ProactiveSettings(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, want, got.Settings)
	vs, err := e.c.ProactivePrefsVersions(e.ctx)
	require.NoError(t, err)
	require.Len(t, vs.Items, 1)
	assert.Equal(t, apigen.ProactivePrefsByOwner, vs.Items[0].By)
	assert.Equal(t, "只提跟钱有关的事", vs.Items[0].Text)
}

// M55：update_proactive_prefs 只在主人亲发的回合里可用，版本记为 bot 并带 Bot 与对话；数字不变。
func TestUpdateProactivePrefsTool(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.c.PutProactiveSettings(e.ctx, apigen.ProactiveSettings{NormalDaily: 2, UrgentDaily: 1, FollowupDaily: 1, Preferences: "旧的"})
	require.NoError(t, err)
	n := 0
	call := func(owner bool, tag, variant string) threads.HostToolResult {
		n++
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, ToolCallID: "u" + strconv.Itoa(n),
			Name: ToolUpdateProactivePrefs, Args: json.RawMessage(`{"text":"少提价格"}`), OwnerTurn: owner, TurnTag: tag, Variant: variant})
	}
	errText(t, call(false, "", ""), CodeNotAvailable)
	errText(t, call(true, "srn_x", ""), CodeNotAvailable)
	errText(t, call(true, "", research.VariantMainRestricted), CodeNotAvailable)

	m := resultMap(t, call(true, "", ""))
	assert.EqualValues(t, 4, m["characters"])
	got, err := e.c.ProactiveSettings(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, apigen.ProactiveSettings{NormalDaily: 2, UrgentDaily: 1, FollowupDaily: 1, Preferences: "少提价格"}, got.Settings)
	vs, err := e.c.ProactivePrefsVersions(e.ctx)
	require.NoError(t, err)
	require.Len(t, vs.Items, 1)
	assert.Equal(t, apigen.ProactivePrefsByBot, vs.Items[0].By)
	assert.Equal(t, "旧的", vs.Items[0].Text)
	assert.NotEmpty(t, deref(vs.Items[0].BotID))
	assert.Equal(t, main.ID, deref(vs.Items[0].ThreadID))
	assert.Equal(t, intentRedo, toolIntentClass[ToolUpdateProactivePrefs])
}

// M55：主线近况带「主动偏好」节、推送配额用量与未看提示。
func TestMainBriefProactive(t *testing.T) {
	d := newDeliveryEnv(t)
	_, err := d.c.PutProactiveSettings(d.ctx, apigen.ProactiveSettings{NormalDaily: 4, UrgentDaily: 3, FollowupDaily: 1, Preferences: "只提跟钱有关的事"})
	require.NoError(t, err)
	run := d.scheduleRun("盯库存", true)
	require.Equal(t, true, delivery(t, d.tell(`{"text":"补货了"}`, false, run))["pushed"])
	d.tell(`{"text":"第二条"}`, true, "")
	prof, err := d.c.AgentProfile(d.ctx, d.main.ID)
	require.NoError(t, err)
	assert.Contains(t, prof.SystemPrompt, "### 主动偏好\n\n只提跟钱有关的事")
	assert.Contains(t, prof.SystemPrompt, "普通 1/4，紧急 0/3")
	assert.Contains(t, prof.SystemPrompt, "主人还没看过你最近的 2 条消息")
}
