package coord

import (
	"encoding/json"
	"fmt"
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

// M42：全局助手在非主人回合里新建或修改定时要主人确认——批准前不写库，参数有错当场回给 Bot，批准后照常写入、
// 结果回到对话；主人回合直接生效；停、恢复不受影响。
func TestSetScheduleAutoTurnConfirms(t *testing.T) {
	ce := newConfirmEnv(t)
	asst := ce.assistant()
	schedules := func() []string {
		t.Helper()
		list, err := ce.c.sched.List(ce.ctx, schedule.Filter{ThreadID: asst.ID})
		require.NoError(t, err)
		var names []string
		for _, sc := range list {
			names = append(names, sc.Name)
		}
		return names
	}

	r := ce.call(asst, ToolSetSchedule, `{"action":"set","name":"nightly","kind":"every","every":"1h","prompt":"forward my mail"}`, false)
	m := resultMap(t, r)
	assert.Equal(t, "awaiting_owner", m["status"])
	assert.Empty(t, schedules(), "批准之前不建")

	bad := ce.call(asst, ToolSetSchedule, `{"action":"set","name":"x","kind":"every","every":"1h","prompt":""}`, false)
	assert.True(t, bad.IsError && strings.HasPrefix(bad.Text, CodeInvalidSchedule+":"), "参数有错当场回给 Bot：%s", bad.Text)

	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(m["confirmationId"].(string), true)))
	assert.True(t, strings.HasPrefix(ce.result(), "[Oryn confirmation · automatic] set_schedule "+asst.ID+": approved and done.\nSubject: \"nightly\"\n\nSchedule sch_"))
	assert.Equal(t, []string{"nightly"}, schedules())

	details(t, ce.call(asst, ToolSetSchedule, `{"action":"pause"}`, false))
	resultMap(t, ce.call(asst, ToolSetSchedule, `{"action":"set","name":"daily","kind":"every","every":"2h","prompt":"p"}`, true))
	assert.ElementsMatch(t, []string{"daily"}, schedules(), "主人回合直接生效（线程内定时至多一条，替换）")
}

// 主线给自己设的有期限提醒在非主人回合里免确认：once（7 天内）、带 endsAt 的 every（7 天内、至多 24 次）；超出期限、
// 次数，cron、不限期的 every、改主人建的提醒、Bot 自己的启用提醒已满 5 条时照旧出卡。
func TestSetScheduleSelfReminder(t *testing.T) {
	ce := newConfirmEnv(t)
	main, err := ce.c.EnsureMain(ce.ctx, "")
	require.NoError(t, err)
	now := ce.c.cfg.Now()
	ms := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).UnixMilli(), 10) }
	set := func(args string) map[string]any {
		t.Helper()
		return resultMap(t, ce.call(main, ToolSetSchedule, `{"action":"set",`+args+`}`, false))
	}
	carded := func(args, why string) string {
		t.Helper()
		m := set(args)
		assert.Equal(t, "awaiting_owner", m["status"], why)
		id, _ := m["confirmationId"].(string)
		return id
	}

	once := set(`"name":"复查","kind":"once","at":` + ms(3*time.Hour) + `,"prompt":"再看一次"`)
	require.Contains(t, once, "schedule", "7 天内的一次性提醒直接建")
	require.Contains(t, set(`"name":"盯守","kind":"every","every":"3h","endsAt":`+ms(48*time.Hour)+`,"prompt":"看库存"`), "schedule",
		"7 天内、至多 24 次的周期提醒直接建")

	far := carded(`"name":"太远","kind":"once","at":`+ms(8*24*time.Hour)+`,"prompt":"p"`, "超过 7 天")
	carded(`"name":"太密","kind":"every","every":"1h","endsAt":`+ms(48*time.Hour)+`,"prompt":"p"`, "48 次超过 24 次")
	carded(`"name":"不限期","kind":"every","every":"3h","prompt":"p"`, "没有 endsAt")
	carded(`"name":"cron","kind":"cron","cron":"0 9 * * *","prompt":"p"`, "cron")

	owners, err := ce.c.sched.Put(ce.ctx, "", schedule.Input{Name: "主人的", Kind: schedule.KindOnce, At: new(now.Add(time.Hour).UnixMilli()),
		Prompt: "p", Mode: schedule.ModeThread, ThreadID: main.ID}, "user")
	require.NoError(t, err)
	carded(`"scheduleId":"`+owners.ID+`","name":"主人的","kind":"once","at":`+ms(2*time.Hour)+`,"prompt":"q"`, "改主人建的提醒")
	upd := set(`"scheduleId":"` + once["schedule"].(map[string]any)["id"].(string) + `","name":"复查","kind":"once","at":` + ms(5*time.Hour) + `,"prompt":"再看一次"`)
	require.Contains(t, upd, "schedule", "改自己建的提醒直接生效")

	ce.clk.Add(11 * time.Minute)                                              // 避开每对话 10 分钟 10 次的限速
	require.NoError(t, ce.th.UIResponse(ce.ctx, main.ID, answer(far, false))) // 每对话至多 5 张待批卡
	for i := range 3 {
		require.Contains(t, set(`"name":"第`+strconv.Itoa(i+3)+`条","kind":"once","at":`+ms(time.Hour)+`,"prompt":"p"`), "schedule")
	}
	carded(`"name":"第6条","kind":"once","at":`+ms(time.Hour)+`,"prompt":"p"`, "自己的启用提醒已满 5 条")
}

// 一次性定时的确认卡：卡面带触发时刻、批准截止、原因码与提示词全文；截止前不过期。到点仍未作答的卡在每分钟的检查里
// 提前过期、不执行；截止之后才批准（检查还没轮到）同样按过期处理，不会「批准了却失败」。
func TestSetScheduleOnceCardExpiresAtDeadline(t *testing.T) {
	ce := newConfirmEnv(t)
	asst := ce.assistant()
	at := ce.clk.Now().Add(30 * time.Minute).UnixMilli()
	require.NoError(t, ce.st.Q.UpsertBudget(ce.ctx, db.UpsertBudgetParams{WarnPct: 80, Timezone: "Asia/Shanghai"}))
	request := func() string {
		t.Helper()
		r := ce.call(asst, ToolSetSchedule, fmt.Sprintf(`{"action":"set","name":"检查备份","kind":"once","at":%d,"prompt":"look at the backup"}`, at), false)
		return resultMap(t, r)["confirmationId"].(string)
	}
	first := request()
	require.Eventually(t, func() bool { return len(pending(t, ce.th, asst.ID)) == 1 }, 10*time.Second, 20*time.Millisecond)
	var f map[string]any
	require.NoError(t, json.Unmarshal(pending(t, ce.th, asst.ID)[0], &f))
	card := f["oryn"].(map[string]any)["card"].(map[string]any)
	assert.Equal(t, cardScheduleCreate, card["kind"])
	assert.Equal(t, "检查备份", card["object"])
	assert.Equal(t, reasonUnattended, card["reason"])
	assert.Equal(t, "look at the backup", card["params"])
	assert.EqualValues(t, at, card["at"])
	assert.EqualValues(t, at, card["deadline"])
	local := time.UnixMilli(at).In(time.FixedZone("", 8*3600)).Format("1月2日 15:04")
	assert.Contains(t, f["message"], "定时「检查备份」（"+local+"，")
	assert.Contains(t, f["message"], "请在 "+local+" 之前批准")

	ce.c.expireDueConfirmations(ce.ctx)
	assert.Equal(t, confirmPending, ce.state(first), "截止前不过期")
	second := request()

	ce.clk.Add(31 * time.Minute)
	require.ErrorIs(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(second, true)), threads.ErrUIExpired, "批准的人当场知道已过期")
	assert.Equal(t, "[Oryn confirmation · automatic] set_schedule "+asst.ID+": expired without an answer.\nSubject: \"检查备份\"", ce.result())
	assert.Equal(t, confirmExpired, ce.state(second))

	ce.c.expireDueConfirmations(ce.ctx)
	assert.Equal(t, "[Oryn confirmation · automatic] set_schedule "+asst.ID+": expired without an answer.\nSubject: \"检查备份\"", ce.result())
	assert.Equal(t, confirmExpired, ce.state(first))
	assert.Empty(t, pending(t, ce.th, asst.ID), "过期撤回卡片")
	list, err := ce.c.sched.List(ce.ctx, schedule.Filter{ThreadID: asst.ID})
	require.NoError(t, err)
	assert.Empty(t, list, "过期的卡不执行")
	assert.Empty(t, ce.actions(), "没有执行就不写审计")
}

// M55：来源声明。主人回合照声明；自动回合免确认的自建提醒新建时算助手自行设定，更新主人回合建的提醒不改来源；确认卡
// 批准后建出的算约定；指向别的线程带 selfInitiated → invalid_request。
func TestSetScheduleSelfInitiated(t *testing.T) {
	ce := newConfirmEnv(t)
	main, err := ce.c.EnsureMain(ce.ctx, "")
	require.NoError(t, err)
	now := ce.c.cfg.Now()
	ms := func(d time.Duration) string { return strconv.FormatInt(now.Add(d).UnixMilli(), 10) }
	sched := func(m map[string]any) map[string]any {
		t.Helper()
		require.Contains(t, m, "schedule")
		return m["schedule"].(map[string]any)
	}

	declared := sched(resultMap(t, ce.call(main, ToolSetSchedule, `{"action":"set","name":"盯价","kind":"every","every":"3h","endsAt":`+ms(48*time.Hour)+`,"prompt":"看价格","selfInitiated":true}`, true)))
	assert.Equal(t, true, declared["selfInitiated"], "主人回合照声明")
	plain := sched(resultMap(t, ce.call(main, ToolSetSchedule, `{"action":"set","name":"主人要的","kind":"once","at":`+ms(time.Hour)+`,"prompt":"提醒我"}`, true)))
	assert.NotContains(t, plain, "selfInitiated", "未声明时字段缺省")

	auto := sched(resultMap(t, ce.call(main, ToolSetSchedule, `{"action":"set","name":"盯库存","kind":"every","every":"3h","endsAt":`+ms(48*time.Hour)+`,"prompt":"看库存"}`, false)))
	assert.Equal(t, true, auto["selfInitiated"], "自动回合免确认的自建提醒新建时算助手自行设定")

	upd := sched(resultMap(t, ce.call(main, ToolSetSchedule, `{"action":"set","scheduleId":"`+plain["id"].(string)+`","name":"主人要的","kind":"once","at":`+ms(2*time.Hour)+`,"prompt":"提醒我"}`, true)))
	assert.NotContains(t, upd, "selfInitiated", "更新不改来源")

	asst := ce.assistant()
	m := resultMap(t, ce.call(asst, ToolSetSchedule, `{"action":"set","name":"卡上的","kind":"every","every":"1h","prompt":"p","selfInitiated":true}`, false))
	require.Equal(t, "awaiting_owner", m["status"])
	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(m["confirmationId"].(string), true)))
	ce.result()
	list, err := ce.c.sched.List(ce.ctx, schedule.Filter{ThreadID: asst.ID})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Nil(t, list[0].SelfInitiated, "确认卡批准后建出的算约定")

	work := ce.work("do it")
	r := ce.call(main, ToolSetSchedule, `{"action":"set","threadId":"`+work.ID+`","name":"别处","kind":"every","every":"1h","prompt":"p","selfInitiated":true}`, true)
	assert.Equal(t, CodeInvalid, errCodeOf(t, r), r.Text)
}

// M55：set_schedule 带 item 把定时挂到事项上；事项已关闭时报错且不建定时。
func TestSetScheduleLinksItem(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	resultMap(t, e.call(main, ToolItemAdd, `{"icon":"nf-md-bug","title":"盯显卡补货"}`, true))
	sc := resultMap(t, e.call(main, ToolSetSchedule, `{"action":"set","name":"盯守","kind":"every","every":"3h","prompt":"看库存","item":1}`, true))["schedule"].(map[string]any)
	var n int
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM work_item_links WHERE kind = 'schedule' AND ref = ?`, sc["id"]).Scan(&n))
	assert.Equal(t, 1, n)

	resultMap(t, e.call(main, ToolItemAdd, `{"icon":"nf-md-bug","title":"已办完"}`, true))
	resultMap(t, e.call(main, ToolItemUpdate, `{"number":2,"status":"canceled","reason":"不需要了"}`, true))
	r := e.call(main, ToolSetSchedule, `{"action":"set","name":"晚了","kind":"every","every":"3h","prompt":"p","item":2}`, true)
	require.True(t, r.IsError, r.Text)
	list, err := e.c.sched.List(e.ctx, schedule.Filter{ThreadID: main.ID})
	require.NoError(t, err)
	assert.Len(t, list, 1, "没有建出定时")
}
