package coord

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/health"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

const sleepCard = `{"kind":"sleep","title":"昨晚的睡眠","date":"2026-12-21","sleep":{"minutes":430,"start":"23:40","end":"07:05","deep":70,"rem":95,"core":265,"awake":15}}`

func enableHealth(t *testing.T, e *env) {
	t.Helper()
	require.NoError(t, e.st.Q.CreateOwner(e.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := e.c.health.SetConsent(e.ctx, true)
	require.NoError(t, err)
}

// 健康工具只在主人同意后出现在按需目录里；受限的一段没有；撤回后，还没重启的 agent 再调用也被拒。
func TestHealthToolsFollowConsent(t *testing.T) {
	e := newEnv(t, true)
	conv := e.assistant()
	listed := func() bool {
		p, err := e.c.AgentProfile(e.ctx, conv.ID)
		require.NoError(t, err)
		return strings.Contains(p.SystemPrompt, "- health (get_health_data, health_card): ")
	}
	assert.False(t, listed(), "没有同意时目录里没有 health 组")
	res := e.call(conv, ToolGetHealthData, `{}`, true)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, health.CodeConsentRequired)

	enableHealth(t, e)
	assert.True(t, listed())
	res = e.call(conv, ToolLoadTools, `{"groups":["health"]}`, true)
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "Never treat missing as zero")

	row, err := e.st.Q.GetThread(e.ctx, conv.ID)
	require.NoError(t, err)
	assert.True(t, e.c.assistantToolSet(e.ctx, row, false).Health)
	assert.False(t, e.c.assistantToolSet(e.ctx, row, true).Health, "处理外部内容的受限回合读不到健康数据")

	_, err = e.c.health.SetConsent(e.ctx, false)
	require.NoError(t, err)
	assert.False(t, listed())
	for _, c := range [][2]string{{ToolGetHealthData, `{}`}, {ToolHealthCard, sleepCard}} {
		res = e.call(conv, c[0], c[1], true)
		assert.True(t, res.IsError, c[0])
		assert.Contains(t, res.Text, health.CodeConsentRequired, c[0])
	}
}

func TestHealthRestrictedTurn(t *testing.T) {
	e := newEnv(t, true)
	enableHealth(t, e)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	res := e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, CallID: "h", ToolCallID: "t",
		Name: ToolGetHealthData, Args: json.RawMessage(`{}`), Variant: research.VariantMainRestricted})
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, CodeNotAvailable)
}

func TestGetHealthData(t *testing.T) {
	e := newEnv(t, true)
	enableHealth(t, e)
	conv := e.assistant()
	require.NoError(t, e.c.health.Upload(e.ctx, "dev_a", apigen.HealthDaysUpload{
		Timezone: "Asia/Shanghai", From: "2026-12-20", To: "2026-12-21",
		Items: []apigen.HealthDayItem{{Date: "2026-12-20", Metric: "steps", Value: 8123}},
	}))
	res := e.call(conv, ToolGetHealthData, `{"from":"2026-12-20","to":"2026-12-21","metrics":["steps","weight"]}`, true)
	require.False(t, res.IsError, res.Text)
	var rep health.Report
	require.NoError(t, json.Unmarshal([]byte(res.Text), &rep))
	require.Len(t, rep.Series, 1, "没有数据的指标不出现，更不写成 0")
	assert.Equal(t, []health.Day{{Date: "2026-12-20", Value: 8123}}, rep.Series[0].Days)
	assert.NotEmpty(t, rep.LastSync)

	res = e.call(conv, ToolGetHealthData, `{"from":"2026-01-01","to":"2026-12-21"}`, true)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, CodeInvalid)
}

// 旁支对话里只渲染；主线上卡片自己就是一条消息，同一次调用重放只记一条。
func TestHealthCardDelivery(t *testing.T) {
	e := newEnv(t, true)
	enableHealth(t, e)
	conv := e.assistant()
	res := e.call(conv, ToolHealthCard, sleepCard, true)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, viewTextRendered, res.Text)
	assert.NotContains(t, res.Details.(map[string]any), "messageId")

	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	for range 2 {
		res = e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, CallID: "h", ToolCallID: "hc-1",
			Name: ToolHealthCard, Args: json.RawMessage(sleepCard), OwnerTurn: true})
		require.False(t, res.IsError, res.Text)
		assert.Equal(t, viewTextDeliveredMain, res.Text)
	}
	var texts []string
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT text FROM main_messages WHERE tool_call_id = 'hc-1'`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		texts = append(texts, s)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"昨晚的睡眠"}, texts)
}

func TestHealthCardCheck(t *testing.T) {
	card := func(kind, section string) string { return fmt.Sprintf(`{"kind":%q,"title":"t",%s}`, kind, section) }
	for name, c := range map[string]struct {
		args string
		ok   bool
	}{
		"睡眠":       {sleepCard, true},
		"活动":       {card("activity", `"activity":{"items":[{"metric":"steps","value":0,"goal":8000}]}`), true},
		"趋势":       {card("trend", `"trend":{"metric":"weight","points":[{"date":"2026-12-01","value":62},{"date":"2026-12-09","value":61.5}]}`), true},
		"运动":       {card("workout", `"workout":{"type":"running","minutes":32,"distanceKm":5.1}`), true},
		"没有标题":     {`{"kind":"workout","title":" ","workout":{"type":"running","minutes":32}}`, false},
		"段与种类不符":   {card("sleep", `"workout":{"type":"running","minutes":32}`), false},
		"多给一段":     {card("workout", `"workout":{"type":"running","minutes":32},"sleep":{"minutes":400}`), false},
		"阶段之和超过总长": {card("sleep", `"sleep":{"minutes":300,"deep":200,"core":200}`), false},
		"时刻格式":     {card("sleep", `"sleep":{"minutes":300,"start":"25:00"}`), false},
		"指标重复":     {card("activity", `"activity":{"items":[{"metric":"steps","value":1},{"metric":"steps","value":2}]}`), false},
		"活动卡不收心率":  {card("activity", `"activity":{"items":[{"metric":"heartRate","value":60}]}`), false},
		"只有一个点":    {card("trend", `"trend":{"metric":"steps","points":[{"date":"2026-12-01","value":1}]}`), false},
		"日期乱序":     {card("trend", `"trend":{"metric":"steps","points":[{"date":"2026-12-02","value":1},{"date":"2026-12-01","value":1}]}`), false},
		"血氧超过 100": {card("trend", `"trend":{"metric":"oxygenSaturation","points":[{"date":"2026-12-01","value":97},{"date":"2026-12-02","value":970}]}`), false},
	} {
		var v healthCard
		require.NoError(t, json.Unmarshal([]byte(c.args), &v), name)
		if err := v.check(); c.ok {
			assert.NoError(t, err, name)
		} else {
			assert.Error(t, err, name)
		}
	}
}
