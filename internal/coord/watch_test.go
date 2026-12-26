package coord

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M55：认出「我在盯 / 有变化告诉你」，排除定语、否定与询问。
func TestClaimsWatch(t *testing.T) {
	yes := []string{
		"暂时没货，我帮你盯着，补货了告诉你。", "我会盯着这个价格。", "我继续盯，有变化第一时间告诉你。", "一有消息就通知你。",
		"有货了我马上提醒你。", "帮你留意一下这个版本的发布。", "我先盯一下，晚点再说。", "不过我会盯着，有货了告诉你。",
		"没关系，我替你关注着。", "I'll keep an eye on it until Friday.", "I will let you know as soon as it ships.",
		"I'm monitoring the release page.", "我在盯这个价格。", "我会盯这个商品。",
	}
	no := []string{
		"你让我盯着的那个商品补货了，最低档只剩 1 台。", "我留意到价格降了 200 元。", "要我帮你盯着吗？", "我没法帮你盯这个页面，它需要登录。",
		"这个我不再盯了，你已经买到了。", "我不会一直盯着它。", "你不用盯了，我已经查到结果。", "需要我继续跟进吗？", "已经停止跟进这个话题。",
		"补货了：最低档有 3 台。", "Do you want me to keep an eye on it?", "I can't monitor that page because it needs a login.",
		"I won't keep watching it.", "Here is the summary you asked for.",
	}
	for _, s := range yes {
		assert.True(t, claimsWatch(s), s)
	}
	for _, s := range no {
		assert.False(t, claimsWatch(s), s)
	}
}

// M55：说「我在盯」必须带 watch，且定时是本对话上启用、挂在未关闭事项上的提醒；不满足时消息不落库、不推送。
func TestTellOwnerWatch(t *testing.T) {
	d := newDeliveryEnv(t)
	count := func() int {
		rows, err := d.st.Q.ListMainMessagesSince(d.ctx, db.ListMainMessagesSinceParams{ThreadID: d.main.ID})
		require.NoError(t, err)
		return len(rows)
	}
	claim := `"text":"暂时没货，我帮你盯着，补货了告诉你。"`
	errText(t, d.tell(`{`+claim+`}`, true, ""), CodeWatchRequired)

	sched := func(args string) string {
		t.Helper()
		m := resultMap(t, d.call(d.main, ToolSetSchedule, `{"action":"set","kind":"every","every":"3h","prompt":"看库存",`+args+`}`, true))
		return m["schedule"].(map[string]any)["id"].(string)
	}
	resultMap(t, d.call(d.main, ToolItemAdd, `{"icon":"nf-md-bug","title":"盯显卡"}`, true))
	resultMap(t, d.call(d.main, ToolItemAdd, `{"icon":"nf-md-bug","title":"旧事"}`, true))
	unlinked := sched(`"name":"没挂事项"`)
	paused := sched(`"name":"暂停的","item":1`)
	_, err := d.c.sched.SetEnabled(d.ctx, paused, false)
	require.NoError(t, err)
	closed := sched(`"name":"挂在关闭事项","item":2`)
	resultMap(t, d.call(d.main, ToolItemUpdate, `{"number":2,"status":"canceled","reason":"不需要了","force":true}`, true))
	work := d.work("x")
	other, err := d.c.sched.PutForThread(d.ctx, work.ID, schedule.Input{Kind: schedule.KindEvery, Every: "1h", Prompt: "p"}, "user")
	require.NoError(t, err)

	for _, id := range []string{"sch_missing", other.ID, paused, unlinked, closed} {
		errText(t, d.tell(`{`+claim+`,"watch":{"scheduleId":"`+id+`"}}`, true, ""), CodeWatchNotReady)
	}
	assert.Zero(t, count(), "被拒的消息不落库")
	assert.Empty(t, d.pushed)

	ends := d.clk.Now().Add(48 * time.Hour).UnixMilli()
	good := sched(`"name":"盯守","item":1,"endsAt":` + jsonInt(ends))
	r := d.tell(`{`+claim+`,"watch":{"scheduleId":"`+good+`"}}`, true, "")
	require.False(t, r.IsError, r.Text)
	w := r.Details.(map[string]any)["watch"].(*watchInfo)
	assert.Equal(t, watchInfo{ScheduleID: good, Name: "盯守", EndsAt: &ends}, *w)
	assert.Equal(t, 1, count())

	// 同一工具调用重放：盯守已暂停也照首次的结果回答，不重新核验、不再写入
	_, err = d.c.sched.SetEnabled(d.ctx, good, false)
	require.NoError(t, err)
	again := d.c.HostToolCall(d.ctx, threads.HostToolCall{ThreadID: d.main.ID, Kind: threads.KindAssistant, CallID: "h",
		ToolCallID: "tc-" + strconv.Itoa(d.seq), Name: ToolTellOwner, Args: json.RawMessage(`{` + claim + `,"watch":{"scheduleId":"` + good + `"}}`), OwnerTurn: true})
	require.False(t, again.IsError, again.Text)
	assert.Equal(t, r.Details.(map[string]any)["messageId"], again.Details.(map[string]any)["messageId"])
	assert.Equal(t, 1, count())
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// M55：basis 规范化（#12 → 12，网页标题压成一行并截断，同一引用只留第一条）；一条研究发现的 10 个来源加关联线程放得下；超过 12 条、非法 kind、非 http(s) 的 url →
// invalid_request，不落库。
func TestTellOwnerBasis(t *testing.T) {
	d := newDeliveryEnv(t)
	r := d.tell(`{"text":"有冲突","basis":[{"kind":"thread","ref":"T-abc"},{"kind":"item","ref":"#12"},{"kind":"schedule","ref":"sch_01ABC"},`+
		`{"kind":"finding","ref":"rsr_01XYZ"},{"kind":"url","ref":"https://example.com/a","title":" 海盘兽\n 打法 "},`+
		`{"kind":"url","ref":"https://example.com/a","title":"重复"},{"kind":"url","ref":"https://example.com/b","title":"`+strings.Repeat("长", basisTitleMax+50)+`"}]}`, false, "")
	require.False(t, r.IsError, r.Text)
	got := r.Details.(map[string]any)["basis"].([]basisRef)
	require.Len(t, got, 6)
	assert.Equal(t, []basisRef{{Kind: "thread", Ref: "T-abc"}, {Kind: "item", Ref: "12"}, {Kind: "schedule", Ref: "sch_01ABC"},
		{Kind: "finding", Ref: "rsr_01XYZ"}, {Kind: "url", Ref: "https://example.com/a", Title: "海盘兽 打法"}}, got[:5])
	assert.Equal(t, strings.Repeat("长", basisTitleMax), got[5].Title)
	full := `{"text":"更正","basis":[`
	for i := range 10 {
		full += `{"kind":"url","ref":"https://example.com/p` + strconv.Itoa(i) + `"},`
	}
	r = d.tell(full+`{"kind":"thread","ref":"T-abc"}]}`, false, "")
	require.False(t, r.IsError, r.Text)
	assert.Len(t, r.Details.(map[string]any)["basis"], 11)
	tooMany := `{"text":"x","basis":[` + strings.TrimSuffix(strings.Repeat(`{"kind":"item","ref":"1"},`, basisMax+1), ",") + `]}`
	for _, args := range []string{tooMany, `{"text":"x","basis":[{"kind":"pr","ref":"a/b#1"}]}`, `{"text":"x","basis":[{"kind":"url","ref":"ftp://example.com"}]}`} {
		errText(t, d.tell(args, false, ""), CodeInvalid)
	}
	rows, err := d.st.Q.ListMainMessagesSince(d.ctx, db.ListMainMessagesSinceParams{ThreadID: d.main.ID})
	require.NoError(t, err)
	assert.Len(t, rows, 2)
}
