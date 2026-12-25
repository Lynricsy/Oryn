package coord

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// autoSends 是排队表里还没有结论的自动消息：发起方 → 它们的帧。
func (e *env) autoSends() map[string][]string {
	e.t.Helper()
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT frame FROM thread_sends WHERE frame IS NOT NULL AND json_extract(frame, '$.orynAuto.source') IS NOT NULL ORDER BY created_at, seq`)
	require.NoError(e.t, err)
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var f string
		require.NoError(e.t, rows.Scan(&f))
		_, src, _ := strings.Cut(f, `"source":"`)
		src, _, _ = strings.Cut(src, `"`)
		out[src] = append(out[src], f)
	}
	return out
}

// reboot 是同一个库上新起的协调服务：旧的那份内存状态都不在了。
func (e *env) reboot() *Service {
	e.clk.Add(time.Hour)
	return New(Config{Now: e.clk.Now}, e.st, e.th, nil, hostStub{}, e.sched)
}

func (e *env) copies(threadID string) (out []string) {
	e.t.Helper()
	d, err := e.th.GetComposerDraft(e.ctx, threadID)
	require.NoError(e.t, err)
	for _, c := range d.Conflicts {
		require.True(e.t, c.Auto())
		out = append(out, c.Text)
	}
	return out
}

// 四类发起方：没写给 agent 的，重启后由发起方再投；写出、还没有结论的不再投；交还（那一行没了）之后恰好再投一次；销账之后不再投，
// 销的只是自己那几条。
func TestAutoSourcesOneOwner(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	target := e.work("w")
	e.finish(a, target.ID, "all green")
	chat := e.spaceChat(e.space("Alpha", ""))
	q := e.ask(chat, yesNo)
	require.NoError(t, e.c.AnswerQuestion(e.ctx, chat.ID, q, []int{0}, ""))
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	_, _, err = e.c.items.Comment(e.ctx, it.ID, "docs", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	_, _, err = e.c.items.Comment(e.ctx, it.ID, "tests", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	e.c.flushItemMail(e.ctx)
	e.c.PostToMain(e.ctx, schedule.HandOff{Kind: "schedule", SourceID: "sch_1", SourceName: "nightly", ThreadID: target.ID, Outcome: "completed", Text: "r1"})
	e.c.flushInbox(e.ctx)

	counts := func() map[string]int {
		out := map[string]int{}
		for k, v := range e.autoSends() {
			out[k] = len(v)
		}
		return out
	}
	want := map[string]int{sourceReport: 1, sourceQuestion: 1, sourceItem: 2, sourceInbox: 1}
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, counts()) }, 10*time.Second, 5*time.Millisecond, "%v", counts())
	retry := func() {
		c := e.reboot()
		c.retryReports(e.ctx)
		c.questionTick(e.ctx)
		c.flushItemMail(e.ctx)
		c.flushInbox(e.ctx)
	}

	e.exec(e.t, `UPDATE thread_sends SET state = 'written' WHERE frame IS NOT NULL`)
	retry()
	assert.Equal(t, want, counts(), "写出之后归排队表管")
	first := e.autoSends()
	e.exec(e.t, `DELETE FROM thread_sends`)
	retry()
	assert.Equal(t, want, counts(), "交还之后各再投一次")

	ids := func(frame string) []string {
		_, s, _ := strings.Cut(frame, `"ids":["`)
		s, _, _ = strings.Cut(s, `"]`)
		return strings.Split(s, `","`)
	}
	sources := e.c.autoSources()
	for name, frames := range first {
		for i, f := range frames {
			require.NoError(t, e.st.Tx(e.ctx, func(q *db.Queries) error {
				owed, err := sources[name].Owed(e.ctx, q, ids(f))
				require.NoError(t, err)
				assert.True(t, owed, name)
				require.NoError(t, sources[name].Settle(e.ctx, q, ids(f)))
				owed, err = sources[name].Owed(e.ctx, q, ids(f))
				require.NoError(t, err)
				assert.False(t, owed, name)
				for _, other := range frames[i+1:] {
					owed, err = sources[name].Owed(e.ctx, q, ids(other))
					require.NoError(t, err)
					assert.True(t, owed, "只销自己那几条")
				}
				return nil
			}))
		}
	}
	e.exec(e.t, `DELETE FROM thread_sends`)
	retry()
	assert.Empty(t, counts(), "销账之后不再投")
}

// 第一份回报在途（已写给 agent）时，同一条线程又被派活：它的登记没了，不能交还；迟到的应答只销自己的账；第二份照常送到。
func TestReportReplacedInFlight(t *testing.T) {
	for name, same := range map[string]bool{"别的派发方": false, "同一派发方": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			a := e.assistant()
			sp := e.space("Alpha", "")
			target := e.workIn(sp, "w")
			gen := e.finish(a, target.ID, "first")
			require.Len(t, e.autoSends()[sourceReport], 1)
			e.exec(e.t, `UPDATE thread_sends SET state = 'written' WHERE frame IS NOT NULL`)
			b := a
			if !same {
				b = e.spaceChat(sp)
			}
			gen2 := e.finish(b, target.ID, "second")
			assert.Empty(t, e.copies(a.ID), "在途的由排队表给结论，这里不另留")
			src := e.c.autoSources()[sourceReport]
			require.NoError(t, e.st.Tx(e.ctx, func(q *db.Queries) error {
				owed, err := src.Owed(e.ctx, q, []string{gen})
				require.NoError(t, err)
				assert.False(t, owed, "登记已被换掉：不能交还")
				return src.Settle(e.ctx, q, []string{gen})
			}))
			assert.Equal(t, gen2, e.report(target.ID).Gen, "迟到的应答不销后来那份")
			assert.Len(t, e.autoSends()[sourceReport], 2)
		})
	}
}

// 不会再投的回报留在回报对象的输入框上方，带着当时的正文：投递失败到上限、等重投时登记被换掉、重启前投出还没重投时被换掉、
// 回报对象已归档。
func TestLostReportKept(t *testing.T) {
	down := func(e *env) {
		e.c.autoDeliver = (&reportScript{steps: []string{"sync_fail"}}).deliver
	}
	for name, run := range map[string]func(e *env, id, conv string){
		"失败到上限": func(e *env, id, _ string) {
			for range reportMaxAttempts {
				e.clk.Add(reportBackoffMax)
				e.c.retryReports(e.ctx)
			}
		},
		"等重投时被换掉": func(e *env, id, _ string) {
			e.c.autoDeliver = nil
			details(e.t, e.call(e.assistant(), ToolSendMessage, `{"threadId":"`+id+`","message":"another"}`, true))
		},
		"对象归档": func(e *env, id, conv string) {
			e.exec(e.t, `UPDATE threads SET archived_at = 1 WHERE id = ?`, conv)
			e.clk.Add(reportBackoffMax)
			e.c.retryReports(e.ctx)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			down(e)
			conv := e.assistant()
			target := e.work("w")
			gen := e.finish(conv, target.ID, "all green")
			run(e, target.ID, conv.ID)
			got := e.copies(conv.ID)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], gen)
			assert.Contains(t, got[0], "all green")
			if e.hasReport(target.ID) {
				assert.NotEqual(t, gen, e.report(target.ID).Gen)
			}
			e.clk.Add(time.Hour)
			e.reboot().retryReports(e.ctx)
			assert.Len(t, e.copies(conv.ID), 1, "只留一份")
		})
	}
}

// 事项通知投递失败到上限：留给主人，不再只写日志。
func TestLostItemMailKept(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
	e.c.autoDeliver = (&itemMailSink{fail: 100}).deliver
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	_, evs, err := e.c.items.Comment(e.ctx, it.ID, "docs please", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	for range reportMaxAttempts {
		e.c.flushItemMail(e.ctx)
		e.clk.Add(reportBackoffMax)
	}
	assert.Equal(t, "sent", e.itemMail(evs[0].Action))
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	got := e.copies(main.ID)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "docs please")
}

// 没有确认处理的受限、主动收件不留副本，标在来源的运行记录上；只有受限的要通知主人。
func TestInboxUnconfirmedNoted(t *testing.T) {
	e := newEnv(t, true)
	e.exec(e.t, `INSERT INTO research_runs (id, pipeline, status, started_at) VALUES ('rsr_1', 'web', 'completed', 1), ('rsr_2', 'mcp', 'completed', 1)`)
	e.c.PostFinding(e.ctx, restrictedFinding("T1"))
	open := restrictedFinding("T2")
	open.RunID, open.Restricted, open.Proactive = "rsr_2", false, true
	e.c.PostFinding(e.ctx, open)
	rows, err := e.st.Q.ListPendingAssistantInbox(e.ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		require.NoError(t, e.st.Tx(e.ctx, func(q *db.Queries) error {
			notify, err := e.c.inboxUnconfirmed(e.ctx, q, []string{r.ID, "inb_gone"})
			assert.Equal(t, r.Restricted == 1, notify)
			return err
		}))
		run, err := e.st.Q.GetResearchRun(e.ctx, r.SourceID)
		require.NoError(t, err)
		require.NotNil(t, run.Error)
		assert.Equal(t, unconfirmedNote, *run.Error)
	}
}
