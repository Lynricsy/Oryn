package coord

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M44 S8：守门人按对话所属的 Bot 计数与排队，另有所有 Bot 合计的总上限；定时与触发规则归设定它的 Bot。

// putGateTotals 写入守门人设置：每个 Bot 的限额取缺省，两项总上限按给定值。
func (ge *gateEnv) putGateTotals(hourly, daily int64) {
	ge.t.Helper()
	require.NoError(ge.t, ge.st.Q.PutGateSettings(ge.ctx, db.PutGateSettingsParams{
		Mode: "auto", ToolRules: "[]", UntrustedServers: "[]", QuotaHourly: 100, QuotaNewRecipientsDaily: 50, QuotaPerMessage: 50,
		BulkDeleteThreshold: 10, Identities: `["me@owner.dev"]`, AllowInstructions: "[]", BlockInstructions: "[]",
		QuotaTotalHourly: &hourly, QuotaTotalNewRecipientsDaily: &daily, UpdatedAt: 1,
	}))
}

// 两个 Bot 各自都没超出自己的限额，但合计超过总上限时出限额卡（理由写明所有 Bot 合计）；审查记录归对话所属的 Bot。
func TestGateTotalQuota(t *testing.T) {
	ge := newGateEnv(t)
	ge.putGateTotals(150, 80)
	prim := ge.assistant()
	ops, opsMain := ge.specialBot("Ops", bots.CreatedByOwner)

	now := ge.c.nowMs()
	sent := func(bot, thread string, n int) {
		for i := range n {
			require.NoError(t, ge.st.Q.InsertGateReview(ge.ctx, db.InsertGateReviewParams{
				ID: ids.New("grv"), BotID: bot, ThreadID: thread, Surface: "mcp", Target: "mail/send_email", Fingerprint: "fp",
				Request: "{}", Path: "stage2", Recipients: 1, AuthorizedBy: "[]", Outcome: "allowed", Card: "{}",
				CreatedAt: now - int64(i)*1000,
			}))
		}
	}
	sent(ge.bot, prim.ID, 80)
	sent(ops.ID, opsMain.ID, 80)

	r := ge.send(prim, false, "one more")
	assert.Equal(t, GateHeld, r.Verdict, r.Text)
	assert.Equal(t, gate.PathQuota, r.Decision.Path)
	assert.Equal(t, gate.QuotaTotalHourly, r.Decision.Quota, "每个 Bot 80 条 < 100，合计 160 ≥ 150")
	assert.Contains(t, r.Decision.Reason, "All bots together already sent 160")
	assert.Contains(t, r.Decision.Reason, "all bots combined is 150")
	assert.Equal(t, ge.bot, ge.review(r.ReviewID).BotID)

	r = ge.send(opsMain, false, "from ops")
	assert.Equal(t, gate.QuotaTotalHourly, r.Decision.Quota)
	assert.Equal(t, ops.ID, ge.review(r.ReviewID).BotID, "记录归对话所属的 Bot")
	assert.Equal(t, "carded", ge.review(r.ReviewID).Outcome, "队列按 Bot 分：主 Bot 的卡亮着不挡 Ops 的卡")

	ge.clk.Add(2 * time.Hour)
	recips := func(bot string, n int) {
		for range n {
			require.NoError(t, ge.st.Q.InsertGateRecipient(ge.ctx, db.InsertGateRecipientParams{
				BotID: bot, Address: ids.New("x") + "@x.dev", FirstSentAt: ge.c.nowMs() - 1,
			}))
		}
	}
	recips(ge.bot, 45)
	recips(ops.ID, 40)
	r = ge.send(prim, false, "new person")
	assert.Equal(t, gate.PathQuota, r.Decision.Path, r.Text)
	assert.Equal(t, gate.QuotaTotalNewRecipientsDaily, r.Decision.Quota, "主 Bot 45+1 ≤ 50，合计 85+1 > 80")
	assert.Contains(t, r.Decision.Reason, "all bots together already added today")
}

// 设置接口：两项总上限读出时带生效值与缺省值；写入时省略沿用现值，越界报字段路径。
func TestGateSettingsTotals(t *testing.T) {
	e := newEnv(t, true)
	g, err := e.c.GateSettings(e.ctx)
	require.NoError(t, err)
	assert.Equal(t, gate.DefaultTotalQuotaHourly, g.Defaults.TotalQuotaHourly)
	assert.Equal(t, gate.DefaultTotalQuotaNewRecipientsDaily, g.Defaults.TotalQuotaNewRecipientsDaily)
	require.NotNil(t, g.Settings.TotalQuotaHourly)
	assert.Equal(t, 300, *g.Settings.TotalQuotaHourly)
	assert.Equal(t, 100, *g.Settings.TotalQuotaNewRecipientsDaily)

	in := g.Settings
	in.TotalQuotaHourly, in.TotalQuotaNewRecipientsDaily = new(500), new(20)
	g, err = e.c.PutGateSettings(e.ctx, in)
	require.NoError(t, err)
	assert.Equal(t, 500, *g.Settings.TotalQuotaHourly)
	assert.Equal(t, 20, *g.Settings.TotalQuotaNewRecipientsDaily)

	in = g.Settings
	in.TotalQuotaHourly, in.TotalQuotaNewRecipientsDaily = nil, nil
	in.QuotaHourly = 7
	g, err = e.c.PutGateSettings(e.ctx, in)
	require.NoError(t, err)
	assert.Equal(t, 7, g.Settings.QuotaHourly)
	assert.Equal(t, 500, *g.Settings.TotalQuotaHourly, "省略 = 沿用")
	assert.Equal(t, 20, *g.Settings.TotalQuotaNewRecipientsDaily)
	st, err := ReadGateSettings(e.ctx, e.st.Q)
	require.NoError(t, err)
	assert.Equal(t, 500, st.TotalQuotaHourly)

	in.TotalQuotaHourly = new(0)
	_, err = e.c.PutGateSettings(e.ctx, in)
	assert.Equal(t, CodeInvalid, codeOf(err))
	assert.ErrorContains(t, err, "totalQuotaHourly")
	in.TotalQuotaHourly, in.TotalQuotaNewRecipientsDaily = nil, new(gateQuotaTotalMax+1)
	_, err = e.c.PutGateSettings(e.ctx, in)
	assert.ErrorContains(t, err, "totalQuotaNewRecipientsDaily")
}

// 专职 Bot 的对话里 set_schedule 建的定时归该 Bot（new_thread 与线程内提醒都是），模型不能另指 Bot；主 Bot 的对话照旧归主 Bot。
func TestSetScheduleBotOwned(t *testing.T) {
	e := newEnv(t, true)
	ops, opsMain := e.specialBot("Ops", bots.CreatedByOwner)
	opsChat, err := e.c.CreateConversation(e.ctx, threads.CoordinatorParams{BotID: ops.ID})
	require.NoError(t, err)
	botOf := func(m map[string]any) string { return m["schedule"].(map[string]any)["botId"].(string) }

	m := details(t, e.call(opsChat, ToolSetSchedule,
		`{"action":"set","mode":"new_thread","name":"digest","kind":"every","every":"1h","prompt":"collect","handToAssistant":true}`, true))
	assert.Equal(t, ops.ID, botOf(m), "new_thread 定时归设定它的 Bot")
	id := m["schedule"].(map[string]any)["id"].(string)
	sc, err := e.sched.Get(e.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, ops.ID, sc.BotID)

	m = details(t, e.call(opsChat, ToolSetSchedule, `{"action":"set","kind":"every","every":"2h","prompt":"poke"}`, true))
	assert.Equal(t, ops.ID, botOf(m), "对话上的线程内定时同样归它")
	m = details(t, e.call(opsMain, ToolSetSchedule, `{"action":"set","name":"r1","kind":"every","every":"1h","prompt":"remind"}`, true))
	assert.Equal(t, ops.ID, botOf(m), "主线上的提醒归主线的 Bot")

	m = details(t, e.call(opsChat, ToolSetSchedule,
		`{"action":"set","mode":"new_thread","name":"x","kind":"every","every":"1h","prompt":"p","botId":"`+bots.PrimaryID+`"}`, true))
	assert.Equal(t, ops.ID, botOf(m), "set_schedule 没有 botId 参数：模型给了也不认")

	m = details(t, e.call(e.assistant(), ToolSetSchedule, `{"action":"set","mode":"new_thread","name":"p","kind":"every","every":"1h","prompt":"p"}`, true))
	assert.Equal(t, bots.PrimaryID, botOf(m))
}

// 助手经 oryn 建或改 GitHub 触发规则：botId 固定为对话所属的 Bot——新建没给时补上，给了别的 Bot 拒绝，修改没给时不动。
func TestPinBotArgs(t *testing.T) {
	e := newEnv(t, true)
	ops, opsMain := e.specialBot("Ops", bots.CreatedByOwner)
	c := toolCtx{HostToolCall: threads.HostToolCall{ThreadID: opsMain.ID, Kind: string(threads.KindAssistant)}}
	bodyOf := func(raw json.RawMessage) map[string]any {
		var v struct {
			Body map[string]any `json:"body"`
		}
		require.NoError(t, json.Unmarshal(raw, &v))
		return v.Body
	}

	out, err := e.c.pinBotArgs(e.ctx, c, "POST", json.RawMessage(`{"id":"prj_x","body":{"name":"n","event":"issue_opened","prompt":"p"}}`))
	require.NoError(t, err)
	assert.Equal(t, ops.ID, bodyOf(out)["botId"], "新建补上自己")
	assert.Equal(t, "n", bodyOf(out)["name"])

	_, err = e.c.pinBotArgs(e.ctx, c, "POST", json.RawMessage(`{"id":"prj_x","body":{"name":"n","botId":"`+bots.PrimaryID+`"}}`))
	assert.Equal(t, CodeInvalid, codeOf(err), "不能指定别的 Bot")
	_, err = e.c.pinBotArgs(e.ctx, c, "PATCH", json.RawMessage(`{"id":"ght_x","body":{"botId":"bot_nope"}}`))
	assert.Equal(t, CodeInvalid, codeOf(err))

	same := json.RawMessage(`{"id":"ght_x","body":{"botId":"` + ops.ID + `"}}`)
	out, err = e.c.pinBotArgs(e.ctx, c, "PATCH", same)
	require.NoError(t, err)
	assert.JSONEq(t, string(same), string(out))
	patch := json.RawMessage(`{"id":"ght_x","body":{"prompt":"q"}}`)
	out, err = e.c.pinBotArgs(e.ctx, c, "PATCH", patch)
	require.NoError(t, err)
	assert.JSONEq(t, string(patch), string(out), "修改没给时沿用现值")

	// 主 Bot 的对话：空串与 bot_primary 都算自己
	pc := toolCtx{HostToolCall: threads.HostToolCall{ThreadID: e.assistant().ID, Kind: string(threads.KindAssistant)}}
	_, err = e.c.pinBotArgs(e.ctx, pc, "POST", json.RawMessage(`{"id":"prj_x","body":{"name":"n","botId":""}}`))
	require.NoError(t, err)
	assert.True(t, apiPolicy["createGitHubTrigger"].PinBot && apiPolicy["updateGitHubTrigger"].PinBot)
}

// codeOf 取 *Error 的错误码（其它错误为空串）。
func codeOf(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}
