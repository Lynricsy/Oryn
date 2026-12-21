package coord

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// deliveryEnv 起主线并收集推送；tell 以给定的回合身份调 tell_owner。
type deliveryEnv struct {
	*env
	main   apigen.Thread
	pushed []string
	seq    int
}

func newDeliveryEnv(t *testing.T) *deliveryEnv {
	t.Helper()
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	d := &deliveryEnv{env: e, main: main}
	e.c.SetMainPush(func(_ context.Context, _, text string) { d.pushed = append(d.pushed, text) })
	return d
}

func (d *deliveryEnv) tell(args string, owner bool, tag string) threads.HostToolResult {
	d.t.Helper()
	d.seq++
	return d.c.HostToolCall(d.ctx, threads.HostToolCall{ThreadID: d.main.ID, Kind: threads.KindAssistant, CallID: "h",
		ToolCallID: "tc-" + strconv.Itoa(d.seq), Name: ToolTellOwner, Args: json.RawMessage(args), OwnerTurn: owner, TurnTag: tag})
}

// delivery 返回结果里的 delivery 对象。
func delivery(t *testing.T, r threads.HostToolResult) map[string]any {
	t.Helper()
	require.False(t, r.IsError, r.Text)
	return r.Details.(map[string]any)["delivery"].(map[string]any)
}

// row 返回一条主线消息的档位、份额与推送时刻。
func (d *deliveryEnv) msgRow(r threads.HostToolResult) db.MainMessage {
	d.t.Helper()
	id := r.Details.(map[string]any)["messageId"].(string)
	var m db.MainMessage
	rows, err := d.st.Q.ListMainMessagesSince(d.ctx, db.ListMainMessagesSinceParams{ThreadID: d.main.ID})
	require.NoError(d.t, err)
	for _, x := range rows {
		if x.ID == id {
			m = x
		}
	}
	require.Equal(d.t, id, m.ID)
	return m
}

// scheduleRun 在主线上建一条线程内定时（selfInit 为真时是助手自行设定）并插一行运行，返回运行 id（作回合标签）。
func (d *deliveryEnv) scheduleRun(name string, selfInit bool) string {
	d.t.Helper()
	sc, err := d.c.sched.Put(d.ctx, "", schedule.Input{Name: name, Kind: schedule.KindEvery, Every: "3h", Prompt: "看库存",
		Mode: schedule.ModeThread, ThreadID: d.main.ID, SelfInitiated: &selfInit}, "agent")
	require.NoError(d.t, err)
	run := "srn_" + name
	require.NoError(d.t, d.st.Q.InsertScheduleRun(d.ctx, db.InsertScheduleRunParams{ID: run, ScheduleID: sc.ID, ThreadID: &d.main.ID,
		Trigger: "schedule", ScheduledFor: 1, StartedAt: 1, Status: "running"}))
	return run
}

// M55：主动消息按 24 小时配额推送；超出的仍写进主线、标未读，只是不推送；紧急消息先用紧急份额；拨过 24 小时后恢复。
func TestProactiveQuota(t *testing.T) {
	d := newDeliveryEnv(t)
	d.exec(t, `INSERT INTO proactive_settings (id, normal_daily, urgent_daily, followup_daily, updated_at) VALUES (1, 1, 1, 1, 0)`)
	run := d.scheduleRun("盯库存", true)

	r := d.tell(`{"text":"补货了"}`, false, run)
	dl := delivery(t, r)
	assert.Equal(t, classProactive, dl["class"])
	assert.Equal(t, true, dl["pushed"])
	assert.Equal(t, "schedule", dl["trigger"].(*speechTrigger).Kind)
	assert.Equal(t, "盯库存", dl["trigger"].(*speechTrigger).Name)
	assert.Equal(t, bucketNormal, deref(d.msgRow(r).Bucket))
	require.Len(t, d.pushed, 1)

	d.th.Focus(d.ctx, "conn-1", d.main.ID) // 主人看过一眼：清未读
	d.th.Focus(d.ctx, "conn-1", "")
	d.clk.Add(time.Minute) // 之后写入的消息晚于「看到」的时刻
	r = d.tell(`{"text":"又降价了"}`, false, run)
	dl = delivery(t, r)
	assert.Equal(t, false, dl["pushed"])
	assert.Equal(t, pushQuota, dl["reason"])
	m := d.msgRow(r)
	assert.Equal(t, classProactive, m.Class)
	assert.Nil(t, m.Bucket)
	assert.Nil(t, m.PushedAt)
	assert.Len(t, d.pushed, 1, "超出配额不推送")
	th, err := d.st.Q.GetThread(d.ctx, d.main.ID)
	require.NoError(t, err)
	assert.True(t, th.Unread, "消息仍写进主线并标未读")

	// 同一工具调用重放：照首次落库的结果（主动、因配额未推送），不重新判定
	again := d.c.HostToolCall(d.ctx, threads.HostToolCall{ThreadID: d.main.ID, Kind: threads.KindAssistant, CallID: "h",
		ToolCallID: "tc-" + strconv.Itoa(d.seq), Name: ToolTellOwner, Args: json.RawMessage(`{"text":"又降价了"}`), OwnerTurn: true})
	dl = delivery(t, again)
	assert.Equal(t, classProactive, dl["class"])
	assert.Equal(t, pushQuota, dl["reason"])
	assert.Len(t, d.pushed, 1)

	r = d.tell(`{"text":"今天截止","urgent":true}`, false, run)
	dl = delivery(t, r)
	assert.Equal(t, true, dl["pushed"])
	assert.Equal(t, true, dl["urgent"])
	assert.Equal(t, bucketUrgent, deref(d.msgRow(r).Bucket))

	r = d.tell(`{"text":"还是今天截止","urgent":true}`, false, run)
	assert.Equal(t, pushQuota, delivery(t, r)["reason"])
	assert.Len(t, d.pushed, 2)

	d.clk.Add(24*time.Hour + time.Minute)
	r = d.tell(`{"text":"新的一天"}`, false, run)
	assert.Equal(t, true, delivery(t, r)["pushed"])
	assert.Len(t, d.pushed, 3)
}

// M55：约定的结果（主人要求的提醒、主人回合、认不出来源的自动回合）不受配额限制，也不占配额。
func TestAgreedNeverLimited(t *testing.T) {
	d := newDeliveryEnv(t)
	d.exec(t, `INSERT INTO proactive_settings (id, normal_daily, urgent_daily, followup_daily, updated_at) VALUES (1, 0, 0, 0, 0)`)
	run := d.scheduleRun("主人要的", false)
	var rs []threads.HostToolResult
	for range 3 {
		rs = append(rs, d.tell(`{"text":"定时的结果","urgent":true}`, false, run))
	}
	for range 3 {
		rs = append(rs, d.tell(`{"text":"回答主人"}`, true, ""))
	}
	rs = append(rs, d.tell(`{"text":"不知从哪来的回合"}`, false, ""))
	// 主人手动「立即运行」助手自行设定的提醒：这一次是主人要的
	manual := d.scheduleRun("自己盯的", true)
	d.exec(t, `UPDATE schedule_runs SET trigger = 'manual' WHERE id = ?`, manual)
	rs = append(rs, d.tell(`{"text":"手动跑的结果"}`, false, manual))
	for i, r := range rs {
		dl := delivery(t, r)
		assert.Equal(t, classAgreed, dl["class"], i)
		assert.Equal(t, true, dl["pushed"], i)
		assert.NotContains(t, dl, "urgent", "约定的消息忽略 urgent")
		assert.Nil(t, d.msgRow(r).Bucket, i)
	}
	assert.Equal(t, "schedule", delivery(t, rs[0])["trigger"].(*speechTrigger).Kind)
	assert.Equal(t, "owner", delivery(t, rs[3])["trigger"].(*speechTrigger).Kind)
	assert.NotContains(t, delivery(t, rs[6]), "trigger")
	assert.Len(t, d.pushed, 8)
}

// M55：主人正在看主线时不推送，消息记为已看，不占配额。
func TestFocusedMarksSeen(t *testing.T) {
	d := newDeliveryEnv(t)
	run := d.scheduleRun("盯库存", true)
	d.th.Focus(d.ctx, "conn-1", d.main.ID)
	r := d.tell(`{"text":"补货了"}`, false, run)
	dl := delivery(t, r)
	assert.Equal(t, false, dl["pushed"])
	assert.Equal(t, pushFocused, dl["reason"])
	m := d.msgRow(r)
	require.NotNil(t, m.SeenAt)
	assert.Equal(t, m.CreatedAt, *m.SeenAt)
	assert.Nil(t, m.Bucket)
	assert.Empty(t, d.pushed)
}

// 焦点可能留在后台或冻结的页面上；只有确实在看的连接能抑制推送。
func TestTellOwnerPresence(t *testing.T) {
	d := newDeliveryEnv(t)
	p := &d.th.Presence
	p.Focus("web", d.main.ID)
	p.Report("web", true, "web", d.clk.Now())
	d.clk.Add(time.Minute)
	p.Focus("phone", d.main.ID)
	p.Report("phone", true, "mobile", d.clk.Now())
	watched := d.tell(`{"text":"手机在看"}`, true, "")
	require.Equal(t, pushFocused, delivery(t, watched)["reason"])
	assert.NotNil(t, d.msgRow(watched).SeenAt)

	p.Report("phone", false, "mobile", d.clk.Now())
	away := d.tell(`{"text":"页面失活"}`, true, "")
	assert.Equal(t, true, delivery(t, away)["pushed"])
	assert.Nil(t, d.msgRow(away).SeenAt)
	assert.Equal(t, []string{"页面失活"}, d.pushed)
}

// M55：主人打开主线（Seen）后，此前没看过的主线消息记为已看。
func TestMainMessagesSeen(t *testing.T) {
	d := newDeliveryEnv(t)
	d.tell(`{"text":"一"}`, true, "")
	d.tell(`{"text":"二"}`, true, "")
	unseen := func() int64 {
		c, err := d.st.Q.CountUnseenMainMessages(d.ctx, d.main.ID)
		require.NoError(t, err)
		return c.N
	}
	require.EqualValues(t, 2, unseen())
	d.c.Seen(d.main.ID)
	require.Eventually(t, func() bool { return unseen() == 0 }, 5*time.Second, 10*time.Millisecond)
}
