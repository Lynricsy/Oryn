package coord

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// departure 是线程离开 Space 协调者范围的一种方式。
type departure struct {
	name          string
	inSpace       bool // 线程原先在 Space 里（否则只是同项目）
	leave, goBack func(e *env, sp apigen.Space, id string)
}

func departures() []departure {
	move := func(to func(apigen.Space) string) func(*env, apigen.Space, string) {
		return func(e *env, sp apigen.Space, id string) {
			_, err := e.th.Patch(e.ctx, id, apigen.ThreadPatch{SpaceID: new(to(sp))})
			require.NoError(e.t, err)
		}
	}
	project := func(name string) func(*env, apigen.Space, string) {
		return func(e *env, sp apigen.Space, _ string) {
			id := ""
			if name != "" {
				p, err := e.st.Q.GetProjectByName(e.ctx, name)
				require.NoError(e.t, err)
				id = p.ID
			}
			_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: &id})
			require.NoError(e.t, err)
		}
	}
	return []departure{
		{"移出 Space", true, move(func(apigen.Space) string { return "" }), move(func(sp apigen.Space) string { return sp.ID })},
		{"Space 换项目", false, project("beta"), project("alpha")},
		{"Space 不再绑定项目", false, project(""), project("alpha")},
	}
}

// leaveEnv 是绑定 alpha 的 Space 与一条即将离开的线程：inSpace 时它属于 beta、在 Space 里，否则属于 alpha、不在 Space。
func leaveEnv(t *testing.T, inSpace bool) (e *env, sp apigen.Space, chat apigen.Thread, target db.Thread) {
	t.Helper()
	e = newEnv(t, true)
	alpha, beta := e.project("alpha"), e.project("beta")
	sp = e.space("s", alpha)
	if inSpace {
		target = e.threadOn(e.newOrb(), "", beta, sp.ID)
	} else {
		target = e.threadOn(e.newOrb(), "", alpha, "")
	}
	return e, sp, e.spaceChat(sp), target
}

func (e *env) askThread(chat apigen.Thread, id string) string {
	e.t.Helper()
	details(e.t, e.call(chat, ToolSendMessage, `{"threadId":"`+id+`","message":"go"}`, true))
	return e.report(id).Gen
}

func (e *env) endTurn(id, gen, text string) {
	e.t.Helper()
	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: gen, Status: threads.TurnCompleted, Text: text, HasText: true})
	e.waitReport(id)
}

func assertScopeNotice(t *testing.T, text string, target db.Thread, secret ...string) {
	t.Helper()
	assert.True(t, strings.HasPrefix(text, "[Oryn thread report · automatic] "+target.ID+" is now out_of_scope"), text)
	assert.Contains(t, text, "no longer within the scope you can access")
	assert.Contains(t, text, `"title":""`)
	for _, s := range append(secret, target.Title, `"reply"`, "completed", "idle") {
		assert.NotContains(t, text, s)
	}
}

// 线程离开范围后，登记过的回报不带任何内容、只通知一次；回到范围内之后恢复正常，不补送；再次离开再说一次。
func TestReportOutsideScope(t *testing.T) {
	for _, d := range departures() {
		t.Run(d.name, func(t *testing.T) {
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			sc := &reportScript{steps: []string{"ack"}}
			e.c.autoDeliver = reads(e.c, sc.deliver)
			consumed := func() {
				t.Helper()
				require.Eventually(t, func() bool { return !e.hasReport(target.ID) }, 5*time.Second, 10*time.Millisecond)
			}

			gen := e.askThread(chat, target.ID)
			d.leave(e, sp, target.ID)
			e.endTurn(target.ID, gen, "REPLY-ONE")
			consumed()
			require.Len(t, sc.sentTexts(), 1)
			assertScopeNotice(t, sc.sentTexts()[0], target, "REPLY-ONE")

			// 同一次离开里的第二份回报：不再通知，登记照样消费
			require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{
				ThreadID: target.ID, ReportTo: chat.ID, RequestedAt: e.c.nowMs(), Gen: "rep_two_0000"}))
			e.endTurn(target.ID, "rep_two_0000", "REPLY-TWO")
			consumed()
			assert.Len(t, sc.sentTexts(), 1)

			d.goBack(e, sp, target.ID)
			assert.Len(t, sc.sentTexts(), 1, "回到范围内不补送")
			e.endTurn(target.ID, e.askThread(chat, target.ID), "REPLY-THREE")
			consumed()
			require.Len(t, sc.sentTexts(), 2)
			assert.Contains(t, sc.sentTexts()[1], `"reply":"REPLY-THREE"`)
			assert.NotContains(t, sc.sentTexts()[1], "REPLY-ONE")

			gen = e.askThread(chat, target.ID)
			d.leave(e, sp, target.ID)
			e.endTurn(target.ID, gen, "REPLY-FOUR")
			consumed()
			require.Len(t, sc.sentTexts(), 3)
			assertScopeNotice(t, sc.sentTexts()[2], target, "REPLY-FOUR")
		})
	}
}

// 派发的消息还排着时控制面重启：派发它的 Space 已不管这个线程的不再投递，别的照常。
func TestMayResumeOutsideScope(t *testing.T) {
	for _, d := range departures() {
		t.Run(d.name, func(t *testing.T) {
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			gen := e.askThread(chat, target.ID)
			assert.True(t, e.c.MayResume(e.ctx, target.ID, "", gen))
			d.leave(e, sp, target.ID)
			assert.False(t, e.c.MayResume(e.ctx, target.ID, "", gen))
			assert.True(t, e.c.MayResume(e.ctx, target.ID, "", "wdg_other"), "不是这次派发的")
			d.goBack(e, sp, target.ID)
			assert.True(t, e.c.MayResume(e.ctx, target.ID, "", gen))
		})
	}
}

// 等输入的回报不消费登记：只通知一次，提问内容不带出；登记留着，回到范围内后的终态回报照常送达。
func TestQuestionOutsideScope(t *testing.T) {
	d := departures()[0]
	e, sp, chat, target := leaveEnv(t, d.inSpace)
	sc := &reportScript{steps: []string{"ack"}}
	e.c.autoDeliver = func(ctx context.Context, id string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
		if ack == nil {
			ack = func(error) {}
		}
		return sc.deliver(ctx, id, m, ack)
	}
	gen := e.askThread(chat, target.ID)
	d.leave(e, sp, target.ID)
	for range 2 {
		e.c.repMu.Lock()
		e.c.deliverReport(e.ctx, e.report(target.ID), threads.StateAwaitingInput, reportBody{Outcome: outcomeNeedsInput, Question: "QUESTION-TEXT"}, false)
		e.c.repMu.Unlock()
	}
	require.Len(t, sc.sentTexts(), 1)
	assertScopeNotice(t, sc.sentTexts()[0], target, "QUESTION-TEXT", "needs_input")
	require.Equal(t, gen, e.report(target.ID).Gen)
	d.goBack(e, sp, target.ID)
	e.endTurn(target.ID, gen, "REPLY-TEXT")
	require.Len(t, sc.sentTexts(), 2)
	assert.Contains(t, sc.sentTexts()[1], "REPLY-TEXT")
}

// 通知没有送成（同步失败、应答报错）时退避重投，不会因为「已经说过」而丢掉。
func TestScopeNoticeRetried(t *testing.T) {
	d := departures()[0]
	e, sp, chat, target := leaveEnv(t, d.inSpace)
	sc := &reportScript{steps: []string{"sync_fail", "ack_fail", "ack"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	gen := e.askThread(chat, target.ID)
	d.leave(e, sp, target.ID)
	e.endTurn(target.ID, gen, "REPLY-TEXT")
	for n := 2; n <= 3; n++ {
		require.Eventually(t, func() bool { return e.hasReport(target.ID) && e.report(target.ID).NextAt != nil }, 5*time.Second, 10*time.Millisecond)
		e.clk.Add(reportBackoffMax)
		e.c.retryReports(e.ctx)
		require.Len(t, sc.sentTexts(), n)
	}
	require.Eventually(t, func() bool { return !e.hasReport(target.ID) }, 5*time.Second, 10*time.Millisecond)
	for _, text := range sc.sentTexts() {
		assertScopeNotice(t, text, target, "REPLY-TEXT")
	}
}

// 范围外且密钥解不开（或暂时读不到）：先判断范围，只说不在范围内，不提密钥，也不因为读不到密钥而退避。
func TestReportOutsideScopeWithUnreadableSecret(t *testing.T) {
	for name, readErr := range map[string]error{
		"解不开":   fmt.Errorf("解密 KEY-NAME: %w", secrets.ErrUnreadable),
		"暂时读不到": fmt.Errorf("db busy"),
	} {
		t.Run(name, func(t *testing.T) {
			d := departures()[0]
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			sc := &reportScript{steps: []string{"ack"}}
			e.c.autoDeliver = reads(e.c, sc.deliver)
			src := &fakeReadSecrets{err: readErr}
			e.c.SetReadSecrets(src, src)
			gen := e.askThread(chat, target.ID)
			d.leave(e, sp, target.ID)
			e.endTurn(target.ID, gen, "REPLY-TEXT")
			require.Eventually(t, func() bool { return !e.hasReport(target.ID) }, 5*time.Second, 10*time.Millisecond)
			require.Len(t, sc.sentTexts(), 1)
			assertScopeNotice(t, sc.sentTexts()[0], target, "REPLY-TEXT", "KEY-NAME", "secret")
		})
	}
}

// 回话窗口内离开范围：消息不送达，回话的线程知道没有送到，协调者只被告知一次；回到范围内后恢复。
func TestReplyOutsideScope(t *testing.T) {
	for _, d := range departures() {
		t.Run(d.name, func(t *testing.T) {
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			send := func(msg string) error {
				_, err := e.c.onThreadSend(e.ctx, *target.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: target.ID, Target: chat.ID, Message: msg}))
				return err
			}
			e.askThread(chat, target.ID)
			e.sent()
			d.leave(e, sp, target.ID)
			for range 2 {
				err := send("REPLY-TEXT")
				assert.Equal(t, CodeForbidden, ctlCode(t, err))
				assert.ErrorContains(t, err, "not delivered")
			}
			texts := e.sent()
			require.Len(t, texts, 1)
			assertScopeNotice(t, texts[0], target, "REPLY-TEXT")

			d.goBack(e, sp, target.ID)
			require.NoError(t, send("BACK-TEXT"))
			texts = e.sent()
			require.Len(t, texts, 1)
			assert.Contains(t, texts[0], "BACK-TEXT")
		})
	}
}

// 协调者设在线程上的定时随线程离开范围而暂停；主人与助手设的不动。协调者仍能停掉、删除自己的，但看不到内容。
func TestSchedulesOutsideScope(t *testing.T) {
	set := func(id string) string {
		return `{"action":"set","threadId":"` + id + `","name":"SCHED-NAME","kind":"every","every":"1h","prompt":"SCHED-PROMPT"}`
	}
	reason := func(e *env, id string) string {
		sc, err := e.sched.GetByThread(e.ctx, id)
		require.NoError(e.t, err)
		if sc.Enabled {
			assert.Nil(e.t, sc.PausedReason)
			return ""
		}
		assert.Nil(e.t, sc.NextRunAt)
		return string(*sc.PausedReason)
	}
	for _, d := range departures() {
		t.Run(d.name, func(t *testing.T) {
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			details(t, e.call(chat, ToolSetSchedule, set(target.ID), true))
			details(t, e.call(chat, ToolSetSchedule, `{"action":"set","name":"self","kind":"every","every":"1h","prompt":"p"}`, true))
			d.leave(e, sp, target.ID)
			assert.Equal(t, "out_of_scope", reason(e, target.ID))
			assert.Empty(t, reason(e, chat.ID), "对话自己的定时照旧")

			id, err := e.sched.GetByThread(e.ctx, target.ID)
			require.NoError(t, err)
			for _, args := range []string{
				`{"action":"resume","threadId":"` + target.ID + `"}`,
				`{"action":"resume","scheduleId":"` + id.ID + `"}`,
				set(target.ID),
			} {
				r := e.call(chat, ToolSetSchedule, args, true)
				assert.Equal(t, CodeForbidden, errCodeOf(t, r), args)
				assert.NotContains(t, r.Text, "SCHED-")
			}

			// 回到范围内不自动恢复，协调者可以自己恢复
			d.goBack(e, sp, target.ID)
			assert.Equal(t, "out_of_scope", reason(e, target.ID))
			details(t, e.call(chat, ToolSetSchedule, `{"action":"resume","threadId":"`+target.ID+`"}`, true))
			assert.Empty(t, reason(e, target.ID))

			// 主人在范围外恢复：归主人，之后不再自动暂停，协调者也管不到了
			d.leave(e, sp, target.ID)
			_, err = e.sched.SetEnabled(e.ctx, id.ID, true)
			require.NoError(t, err)
			e.sched.ScopeChanged(e.ctx)
			assert.Empty(t, reason(e, target.ID))
			e.clk.Add(10 * time.Minute) // 避开 set_schedule 的限速
			assert.Equal(t, CodeForbidden, errCodeOf(t, e.call(chat, ToolSetSchedule, `{"action":"delete","scheduleId":"`+id.ID+`"}`, true)))
		})
	}

	for _, by := range []string{"scheduleId", "threadId"} {
		t.Run("协调者停掉自己的："+by, func(t *testing.T) {
			d := departures()[0]
			e, sp, chat, target := leaveEnv(t, d.inSpace)
			details(t, e.call(chat, ToolSetSchedule, set(target.ID), true))
			own, err := e.sched.GetByThread(e.ctx, target.ID)
			require.NoError(t, err)
			ref := map[string]string{"scheduleId": own.ID, "threadId": target.ID}[by]
			d.leave(e, sp, target.ID)
			for _, action := range []string{"pause", "delete"} {
				r := e.call(chat, ToolSetSchedule, `{"action":"`+action+`","`+by+`":"`+ref+`"}`, true)
				require.False(t, r.IsError, r.Text)
				assert.Contains(t, r.Text, own.ID)
				assert.NotContains(t, r.Text+string(raw(r.Details)), "SCHED-")
			}
			_, err = e.sched.Get(e.ctx, own.ID)
			assert.Equal(t, schedule.CodeScheduleNotFound, errCode(err))
		})
	}

	t.Run("别人设的不动", func(t *testing.T) {
		d := departures()[0]
		e, sp, chat, target := leaveEnv(t, d.inSpace)
		byOwner := schedule.Input{Kind: "every", Every: "1h", Prompt: "p"}
		_, err := e.sched.PutForThread(e.ctx, target.ID, byOwner, "user")
		require.NoError(t, err)
		d.leave(e, sp, target.ID)
		assert.Empty(t, reason(e, target.ID))
		assert.Equal(t, CodeForbidden, errCodeOf(t, e.call(chat, ToolSetSchedule, `{"action":"pause","threadId":"`+target.ID+`"}`, true)))

		// 协调者设的，被主人改写后算主人的
		d.goBack(e, sp, target.ID)
		details(t, e.call(chat, ToolSetSchedule, set(target.ID), true))
		_, err = e.sched.PutForThread(e.ctx, target.ID, byOwner, "user")
		require.NoError(t, err)
		d.leave(e, sp, target.ID)
		assert.Empty(t, reason(e, target.ID))

		// 助手改写后算助手的
		d.goBack(e, sp, target.ID)
		details(t, e.call(chat, ToolSetSchedule, set(target.ID), true))
		details(t, e.call(e.assistant(), ToolSetSchedule, set(target.ID), true))
		d.leave(e, sp, target.ID)
		assert.Empty(t, reason(e, target.ID))
	})

	// 项目删除后没有单独通知到定时服务时，到期触发之前也会查一次
	t.Run("项目删除、触发前重查", func(t *testing.T) {
		e, _, chat, target := leaveEnv(t, false)
		details(t, e.call(chat, ToolSetSchedule, set(target.ID), true))
		_, err := e.st.Q.DeleteProject(e.ctx, *target.ProjectID)
		require.NoError(t, err)
		e.clk.Add(2 * time.Hour)
		e.sched.Tick(e.ctx)
		assert.Equal(t, "out_of_scope", reason(e, target.ID))
		sc, err := e.sched.GetByThread(e.ctx, target.ID)
		require.NoError(t, err)
		runs, err := e.sched.Runs(e.ctx, sc.ID, 10)
		require.NoError(t, err)
		assert.Empty(t, runs)
	})
}

// 对 Space 协调者，不存在的 id、别的协调对话与范围外的线程、定时回答完全相同，分不出有没有这个 id。
func TestSpaceScopeErrorsAreUniform(t *testing.T) {
	e := newSpaceScopeEnv(t)
	outside := details(t, e.call(e.assistant(), ToolSetSchedule, `{"action":"set","threadId":"`+e.other.ID+`","kind":"every","every":"1h","prompt":"p"}`, true))["schedule"].(map[string]any)["id"].(string)
	for _, chat := range []apigen.Thread{e.bound, e.free} {
		probe := func(id string) map[string]string {
			out := map[string]string{"thread://": e.readURI(e.row(chat.ID), "thread://"+id).Content}
			for tool, args := range map[string]string{
				ToolReadThread:    `{"threadId":"` + id + `"}`,
				ToolSendMessage:   `{"threadId":"` + id + `","message":"x"}`,
				ToolArchiveThread: `{"threadId":"` + id + `"}`,
				ToolSetSchedule:   `{"action":"pause","threadId":"` + id + `"}`,
				ToolGetStats:      `{"thread":"` + id + `"}`,
			} {
				r := e.call(chat, tool, args, true)
				require.True(t, r.IsError, tool)
				out[tool] = r.Text
			}
			for k, v := range out {
				assert.Contains(t, v, "does not exist or is outside this Space", k)
				out[k] = strings.ReplaceAll(v, id, "<id>")
			}
			return out
		}
		missing := probe("T-missing")
		for _, id := range []string{e.other.ID, e.foreignRunner.ID, e.assistant().ID} {
			assert.Equal(t, missing, probe(id))
		}
		pause := func(id string) string {
			r := e.call(chat, ToolSetSchedule, `{"action":"pause","scheduleId":"`+id+`"}`, true)
			assert.True(t, r.IsError)
			return strings.ReplaceAll(r.Text, id, "<id>")
		}
		assert.Equal(t, pause("sch_missing"), pause(outside))
	}
}

// 归属变了但仍在范围内：范围是「本 Space 或所属项目」，只剩其中一条也算。定时不暂停，回报与回话照常带内容、不说已离开。
func TestStillWithinScope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(e *env, sp apigen.Space, id string)
	}{
		{"移出 Space，仍属于所属项目", func(e *env, _ apigen.Space, id string) {
			_, err := e.th.Patch(e.ctx, id, apigen.ThreadPatch{SpaceID: new("")})
			require.NoError(e.t, err)
			require.Nil(e.t, e.row(id).SpaceID)
		}},
		{"Space 换项目，线程仍在本 Space", func(e *env, sp apigen.Space, _ string) {
			p, err := e.st.Q.GetProjectByName(e.ctx, "beta")
			require.NoError(e.t, err)
			_, err = e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: &p.ID})
			require.NoError(e.t, err)
		}},
		{"Space 解除绑定，线程仍在本 Space", func(e *env, sp apigen.Space, _ string) {
			_, err := e.c.UpdateSpace(e.ctx, sp.ID, apigen.SpacePatch{ProjectID: new("")})
			require.NoError(e.t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, true)
			alpha := e.project("alpha")
			e.project("beta")
			sp := e.space("s", alpha)
			chat := e.spaceChat(sp)
			target := e.threadOn(e.newOrb(), "", alpha, sp.ID) // 既在 Space 里，也属于所属项目
			details(t, e.call(chat, ToolSetSchedule, `{"action":"set","threadId":"`+target.ID+`","kind":"every","every":"1h","prompt":"p"}`, true))
			gen := e.askThread(chat, target.ID)
			e.sent()

			tc.change(e, sp, target.ID)

			e.sched.Tick(e.ctx) // 触发之前的重查同样不暂停
			sc, err := e.sched.GetByThread(e.ctx, target.ID)
			require.NoError(t, err)
			assert.True(t, sc.Enabled, "定时不该暂停")
			assert.Nil(t, sc.PausedReason)

			_, err = e.c.onThreadSend(e.ctx, *target.OrbID, raw(apigen.LinkCtlThreadSendParams{ThreadID: target.ID, Target: chat.ID, Message: "REPLY-TEXT"}))
			assert.NoError(t, err)
			e.endTurn(target.ID, gen, "FINAL-TEXT")
			texts := strings.Join(e.sent(), "\n")
			assert.Contains(t, texts, "REPLY-TEXT", "回话照常送达")
			assert.Contains(t, texts, "FINAL-TEXT", "回报照常送达")
			assert.NotContains(t, texts, outcomeOutOfScope)
		})
	}
}
