package coord

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// spaceScopeEnv 是两个项目、一个绑定 alpha 的 Space 与一个无项目的 Space，以及各种归属的线程。
type spaceScopeEnv struct {
	*env
	bound, free   apigen.Thread // 两个 Space 的协调对话
	boundSpace    apigen.Space
	in            db.Thread // 属于 bound，项目是 beta
	sibling       db.Thread // 项目 alpha，不在任何 Space
	elsewhere     db.Thread // 项目 alpha，在 free 里
	other, loose  db.Thread // 项目 beta / 无项目，都不在 Space
	runner        db.Thread // 项目 alpha，跑在 runner 上
	foreignRunner db.Thread // 项目 beta，跑在 runner 上
}

func newSpaceScopeEnv(t *testing.T) spaceScopeEnv {
	t.Helper()
	e := newEnv(t, true)
	alpha, beta := e.project("alpha"), e.project("beta")
	bound, free := e.space("Bound", alpha), e.space("Free", "")
	_, runnerOrb, err := e.orbs.AddRunner("laptop", []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}, nil)
	require.NoError(t, err)
	s := spaceScopeEnv{
		env: e, bound: e.spaceChat(bound), free: e.spaceChat(free), boundSpace: bound,
		in:            e.threadOn(e.newOrb(), "", beta, bound.ID),
		sibling:       e.threadOn(e.newOrb(), "", alpha, ""),
		elsewhere:     e.threadOn(e.newOrb(), "", alpha, free.ID),
		other:         e.threadOn(e.newOrb(), "", beta, ""),
		loose:         e.threadOn(e.newOrb(), "", "", ""),
		runner:        e.threadOn(runnerOrb, "", alpha, ""),
		foreignRunner: e.threadOn(runnerOrb, "", beta, ""),
	}
	for _, th := range []db.Thread{s.in, s.sibling, s.elsewhere, s.other, s.loose, s.runner, s.foreignRunner} {
		e.addMessages(th.ID, [2]string{"user", "secret-body-" + th.ID})
	}
	return s
}

// Space 协调者以线程为目标的每个入口都只认本 Space 与 Space 所属项目的线程；越界错误不带目标的标题与内容。
func TestSpaceScopeTargets(t *testing.T) {
	type scopeEnv = spaceScopeEnv
	bound := func(e scopeEnv) apigen.Thread { return e.bound }
	free := func(e scopeEnv) apigen.Thread { return e.free }
	const ok = ""
	for _, tc := range []struct {
		name   string
		chat   func(scopeEnv) apigen.Thread
		target func(scopeEnv) db.Thread
		want   string
	}{
		{"本 Space（别的项目）", bound, func(e scopeEnv) db.Thread { return e.in }, ok},
		{"同项目、不在 Space", bound, func(e scopeEnv) db.Thread { return e.sibling }, ok},
		{"同项目、在别的 Space", bound, func(e scopeEnv) db.Thread { return e.elsewhere }, ok},
		{"其他项目", bound, func(e scopeEnv) db.Thread { return e.other }, CodeForbidden},
		{"无项目", bound, func(e scopeEnv) db.Thread { return e.loose }, CodeForbidden},
		{"同项目的 runner", bound, func(e scopeEnv) db.Thread { return e.runner }, threads.CodeRunnerUnsupported},
		{"其他项目的 runner", bound, func(e scopeEnv) db.Thread { return e.foreignRunner }, CodeForbidden},
		{"无项目的 Space：本 Space", free, func(e scopeEnv) db.Thread { return e.elsewhere }, ok},
		{"无项目的 Space：无项目线程", free, func(e scopeEnv) db.Thread { return e.loose }, CodeForbidden},
		{"无项目的 Space：有项目线程", free, func(e scopeEnv) db.Thread { return e.sibling }, CodeForbidden},
	} {
		// 每例一套环境：set_schedule 有每对话限速，写入的定时与登记也不能串到别的用例
		t.Run(tc.name, func(t *testing.T) {
			e := newSpaceScopeEnv(t)
			chat, target := tc.chat(e), tc.target(e)
			id := target.ID
			check := func(entry, text string, isErr bool) {
				t.Helper()
				if tc.want == ok {
					assert.False(t, isErr, "%s: %s", entry, text)
					return
				}
				assert.True(t, isErr, entry)
				assert.Contains(t, text, tc.want+":", entry)
				assert.NotContains(t, text, target.Title, entry)
				assert.NotContains(t, text, "secret-body", entry)
			}
			call := func(entry, tool, args string) {
				t.Helper()
				r := e.call(chat, tool, args, true)
				check(entry, r.Text, r.IsError)
			}
			call("read_thread", ToolReadThread, `{"threadId":"`+id+`"}`)
			u := e.readURI(e.row(chat.ID), "thread://"+id)
			check("thread://", u.Content, u.IsError)
			call("read_thread_activity", ToolReadThreadActivity, `{"threadId":"`+id+`"}`)
			call("get_thread_status", ToolGetThreadStatus, `{"threadId":"`+id+`"}`)
			call("read_thread 续读", ToolReadThread, `{"threadId":"`+id+`","seq":1,"offset":0}`)
			u = e.readURI(e.row(chat.ID), "thread://"+id+"?seq=1")
			check("thread:// 续读", u.Content, u.IsError)
			call("set_schedule set", ToolSetSchedule, `{"action":"set","threadId":"`+id+`","kind":"every","every":"1h","prompt":"x"}`)
			call("set_schedule pause", ToolSetSchedule, `{"action":"pause","threadId":"`+id+`"}`)
			_, err := e.st.Q.GetScheduleByThread(e.ctx, id)
			assert.Equal(t, tc.want == ok, err == nil, "越界时没有写入定时")
			call("send_message", ToolSendMessage, `{"threadId":"`+id+`","message":"hi"}`)
			_, err = e.st.Q.GetThreadReport(e.ctx, id)
			assert.Equal(t, tc.want == ok, err == nil, "越界时没有投递")
			call("archive_thread", ToolArchiveThread, `{"threadId":"`+id+`"}`)
			assert.Equal(t, tc.want == ok, e.row(id).ArchivedAt != nil, "越界时没有归档")
		})
	}

	// 全局助手不受影响
	e := newSpaceScopeEnv(t)
	r := e.call(e.assistant(), ToolReadThread, `{"threadId":"`+e.other.ID+`"}`, true)
	assert.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, "secret-body-"+e.other.ID)
}

// list_threads 的 scope=all、thread:// 列表与 @ 候选都只含范围内的线程，候选逐条读得到。
func TestSpaceScopeLists(t *testing.T) {
	e := newSpaceScopeEnv(t)
	list := func(chat apigen.Thread, args string) []string {
		var got []string
		for _, it := range details(t, e.call(chat, ToolListThreads, args, true))["threads"].([]any) {
			got = append(got, it.(map[string]any)["id"].(string))
		}
		return got
	}
	assert.ElementsMatch(t, []string{e.in.ID}, list(e.bound, `{}`))
	r := e.call(e.bound, ToolListThreads, `{"scope":"all","detail":true}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, `"detail":{`)
	for _, out := range []db.Thread{e.other, e.loose, e.foreignRunner} {
		assert.NotContains(t, r.Text, out.ID, "detail 只对范围内的线程生效")
	}
	assert.ElementsMatch(t, []string{e.in.ID, e.sibling.ID, e.elsewhere.ID, e.runner.ID}, list(e.bound, `{"scope":"all"}`))
	assert.ElementsMatch(t, []string{e.in.ID}, list(e.bound, `{"scope":"all","project":"beta"}`), "别的项目里只有本 Space 的")
	assert.ElementsMatch(t, []string{e.elsewhere.ID}, list(e.free, `{"scope":"all"}`))
	assert.Len(t, list(e.assistant(), `{"scope":"all"}`), 7, "全局助手照旧列全部")

	for _, tc := range []struct {
		chat apigen.Thread
		want []string
	}{
		{e.bound, []string{e.in.ID, e.sibling.ID, e.elsewhere.ID}},
		{e.free, []string{e.elsewhere.ID}},
	} {
		got, err := e.c.MentionableThreads(e.ctx, tc.chat.ID, "")
		require.NoError(t, err)
		assert.ElementsMatch(t, tc.want, got)
		all := e.readURI(e.row(tc.chat.ID), "thread://")
		for _, id := range got {
			r := e.readURI(e.row(tc.chat.ID), "thread://"+id)
			assert.False(t, r.IsError, r.Content)
			assert.Contains(t, all.Content, id)
		}
		assert.NotContains(t, all.Content, e.other.ID)
	}
}

// 定时：scope=all 只列范围内的；按 scheduleId 停用、恢复、删除、修改范围外的定时一律 forbidden，且定时不变。
func TestSpaceScopeSchedules(t *testing.T) {
	e := newSpaceScopeEnv(t)
	asst := e.assistant()
	id := func(chat apigen.Thread, args string) string {
		return details(t, e.call(chat, ToolSetSchedule, args, true))["schedule"].(map[string]any)["id"].(string)
	}
	newThread := func(name, project string) string {
		return `{"action":"set","mode":"new_thread","name":"` + name + `","project":"` + project + `","kind":"cron","cron":"0 3 * * *","prompt":"p"}`
	}
	onThread := func(th string) string {
		return `{"action":"set","threadId":"` + th + `","kind":"every","every":"1h","prompt":"p"}`
	}
	own := id(e.bound, newThread("own", "beta"))
	self := id(e.bound, `{"action":"set","kind":"every","every":"1h","prompt":"p"}`)
	sameProject := id(asst, newThread("same", "alpha"))
	onSibling := id(asst, onThread(e.sibling.ID))
	foreign := id(asst, newThread("foreign", "beta"))
	onOther := id(asst, onThread(e.other.ID))

	var got []string
	for _, it := range details(t, e.call(e.bound, ToolListSchedules, `{"scope":"all"}`, true))["schedules"].([]any) {
		got = append(got, it.(map[string]any)["id"].(string))
	}
	assert.ElementsMatch(t, []string{own, self, sameProject, onSibling}, got)

	for _, sc := range []string{foreign, onOther} {
		before, err := e.sched.Get(e.ctx, sc)
		require.NoError(t, err)
		for _, args := range []string{
			`{"action":"pause","scheduleId":"` + sc + `"}`,
			`{"action":"resume","scheduleId":"` + sc + `"}`,
			`{"action":"delete","scheduleId":"` + sc + `"}`,
			`{"action":"set","scheduleId":"` + sc + `","mode":"new_thread","name":"taken","kind":"cron","cron":"0 4 * * *","prompt":"q"}`,
		} {
			r := e.call(e.bound, ToolSetSchedule, args, true)
			assert.Equal(t, CodeForbidden, errCodeOf(t, r), args)
			assert.NotContains(t, r.Text, `foreign`)
		}
		after, err := e.sched.Get(e.ctx, sc)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	}
	e.clk.Add(10 * time.Minute) // 避开 set_schedule 的每对话限速
	for _, sc := range []string{own, sameProject, onSibling} {
		details(t, e.call(e.bound, ToolSetSchedule, `{"action":"delete","scheduleId":"`+sc+`"}`, true))
		_, err := e.sched.Get(e.ctx, sc)
		assert.Equal(t, schedule.CodeScheduleNotFound, errCode(err))
	}
}

// get_stats 的 thread：只接受本 Space 的线程与本对话。
func TestSpaceScopeStats(t *testing.T) {
	e := newSpaceScopeEnv(t)
	stats := func(id string) threads.HostToolResult {
		return e.call(e.bound, ToolGetStats, `{"groupBy":"thread","thread":"`+id+`"}`, true)
	}
	details(t, stats(e.in.ID))
	details(t, stats(e.bound.ID))
	assert.Equal(t, CodeForbidden, errCodeOf(t, stats(e.other.ID)))
	assert.Equal(t, CodeForbidden, errCodeOf(t, stats(e.free.ID)))
	assert.Equal(t, CodeInvalid, errCodeOf(t, stats(e.sibling.ID)))
}

// 在别的项目建的线程写入本 Space，所以建完仍能访问；主人把它移出 Space 之后就不能了。
func TestSpaceScopeCreatedElsewhere(t *testing.T) {
	e := newSpaceScopeEnv(t)
	id := details(t, e.call(e.bound, ToolCreateThread, `{"prompt":"x","project":"beta"}`, true))["threadId"].(string)
	assert.Equal(t, e.boundSpace.ID, deref(e.row(id).SpaceID))
	r := e.call(e.bound, ToolReadThread, `{"threadId":"`+id+`"}`, true)
	require.False(t, r.IsError, r.Text)
	_, err := e.th.Patch(e.ctx, id, apigen.ThreadPatch{SpaceID: new("")})
	require.NoError(t, err)
	require.Nil(t, e.row(id).SpaceID)
	assert.Equal(t, CodeForbidden, errCodeOf(t, e.call(e.bound, ToolReadThread, `{"threadId":"`+id+`"}`, true)))
}
