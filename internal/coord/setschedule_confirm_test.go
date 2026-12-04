package coord

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/schedule"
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
	assert.True(t, strings.HasPrefix(ce.result(), "[Oryn confirmation · automatic] set_schedule "+asst.ID+": approved and done.\n\nSchedule sch_"))
	assert.Equal(t, []string{"nightly"}, schedules())

	details(t, ce.call(asst, ToolSetSchedule, `{"action":"pause"}`, false))
	resultMap(t, ce.call(asst, ToolSetSchedule, `{"action":"set","name":"daily","kind":"every","every":"2h","prompt":"p"}`, true))
	assert.ElementsMatch(t, []string{"daily"}, schedules(), "主人回合直接生效（线程内定时至多一条，替换）")
}
