package coord

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	tt "github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

func newQuotaReports(t *testing.T) *recoveredTurns {
	t.Helper()
	e := newEnvWithRecovery(t, true, quota.New(quota.Config{}))
	s := &recoveredTurns{twoSpaces: &twoSpaces{env: e, w: e.row(e.workRow()), chatA: e.assistant(), chatB: e.assistant(),
		in: &inboxes{fail: map[string]bool{}, hold: map[string]bool{}, got: map[string][]string{}}}}
	// 由用例逐批驱动事件，和重启后的补扫共用同一套库与收信记录。
	s.c = s.restart()
	return s
}

func TestReportQuotaWait(t *testing.T) {
	for _, end := range []string{"completed", "stopped"} {
		t.Run(end, func(t *testing.T) {
			s := newQuotaReports(t)
			id, a, b := s.w.ID, ids.New("rep"), ids.New("rep")
			first, second := tt.User(s.wrote(s.chatA, a, "go")), tt.Steer(s.wrote(s.chatB, b, "also"))
			s.c.setArmed(a, 0, "")
			s.c.setArmed(b, 0, "")
			before, err := s.st.Q.ListThreadReports(s.ctx, id)
			require.NoError(t, err)
			require.Len(t, before, 2)
			failed := tt.Reply("", "error", "PRIVATE ERROR")
			require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), first, second, failed))
			at := s.c.nowMs() + time.Hour.Milliseconds()
			s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
				VALUES (?,'r','s.jsonl',?,'PRIVATE PROVIDER','PRIVATE MODEL','waiting','quota',?,?,?)`, id, failed["id"], s.c.nowMs(), at, at)
			check := func() {
				t.Helper()
				after, err := s.st.Q.ListThreadReports(s.ctx, id)
				require.NoError(t, err)
				require.Equal(t, before, after, "等待不能改动任何一份派发登记")
				for _, r := range before {
					require.Empty(t, s.in.texts(r.ReportTo), "只留记录，不投递")
					rows, err := s.c.Actions(s.ctx, r.ReportTo, 10)
					require.NoError(t, err)
					require.Len(t, rows, 1)
					require.Equal(t, id, *rows[0].ActorThreadID)
					require.Equal(t, r.ReportTo, *rows[0].TargetThreadID)
					require.Contains(t, rows[0].Summary, "等额度")
					require.Contains(t, rows[0].Summary, "03:00 UTC")
					require.Contains(t, rows[0].Summary, "不用重派")
					require.NotContains(t, rows[0].Summary, "PRIVATE")
				}
			}
			for _, r := range before {
				s.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: r.Gen, Status: threads.TurnError, Error: "PRIVATE ERROR", HasText: true})
			}
			s.happens(threads.StateError)
			check()
			s.c = s.restart()
			s.rested(id)
			s.c.retryReports(s.ctx)
			s.c.settleRestedReports(s.ctx)
			check()
			// retry 退叶去掉了失败条目，这时既不能算成功，也不能当作没有结束记录。
			s.exec(t, `UPDATE thread_recoveries SET phase='resuming',sent_at=?,attempt=1 WHERE thread_id=?`, at, id)
			require.NoError(t, s.st.Q.SetThreadLeaf(s.ctx, db.SetThreadLeafParams{ID: id, LeafEntryID: new(second["id"].(string))}))
			s.happens(threads.StateIdle)
			s.rested(id)
			s.c.settleRestedReports(s.ctx)
			check()
			if end == "completed" {
				require.NoError(t, tt.Append(s.ctx, s.st, id, at, tt.Reply("FINAL", "stop", ""), tt.User("unrelated"), tt.Reply("PRIVATE OWNER", "stop", "")))
				require.NoError(t, s.st.Q.ForgetThreadRecovery(s.ctx, id))
			} else {
				s.exec(t, `UPDATE thread_recoveries SET phase='stopped',reason='timeout',due_at=NULL WHERE thread_id=?`, id)
			}
			s.c.settleRestedReports(s.ctx)
			for _, chat := range []struct{ id, gen string }{{s.chatA.ID, a}, {s.chatB.ID, b}} {
				got := s.in.texts(chat.id)
				require.Len(t, got, 1)
				require.Contains(t, got[0], "("+chat.gen+")")
				require.NotContains(t, got[0], "PRIVATE")
				if end == "completed" {
					assertFinal(t, got, "FINAL")
				} else {
					require.Contains(t, got[0], `"outcome":"error"`)
				}
			}
			s.consumed(s.chatA)
			s.consumed(s.chatB)
			s.happens(threads.StateError)
			s.c.retryReports(s.ctx)
			require.False(t, s.hasReport(id))
			require.Empty(t, s.in.texts(s.chatA.ID))
			require.Empty(t, s.in.texts(s.chatB.ID))
		})
	}
}

// 协调者和 Bot 都已记下「不用重派」。即使错过主人操作的事件，重启后也要逐份说清原因。
func TestReportQuotaOwnerEndsWait(t *testing.T) {
	testReportQuotaOwnerEndsWait(t, false)
}

// 还在核实额度时没有恢复时间，也没有进展记录；重启后仍须认出被主人停止的派发。
func TestReportQuotaOwnerEndsChecking(t *testing.T) {
	testReportQuotaOwnerEndsWait(t, true)
}

func testReportQuotaOwnerEndsWait(t *testing.T, checking bool) {
	for _, tc := range []struct{ reason, want string }{
		{"owner_stopped", "主人停止了等待"},
		{"owner_took_over", "主人已接手"},
		{"disabled", "主人关闭了自动接续"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			s := newQuotaReports(t)
			sp := s.space("dispatcher", "")
			s.chatA = s.spaceChat(sp)
			id, a, b := s.w.ID, ids.New("rep"), ids.New("rep")
			s.exec(t, `UPDATE threads SET space_id=? WHERE id=?`, sp.ID, id)
			first, second := tt.User(s.wrote(s.chatA, a, "go")), tt.Steer(s.wrote(s.chatB, b, "also"))
			failed := tt.Reply("", "error", "PRIVATE")
			require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), first, second, failed))
			at := s.c.nowMs() + time.Hour.Milliseconds()
			if checking {
				s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
					VALUES (?,'r','s.jsonl',?,'PRIVATE','m','checking','quota_unknown',?,?)`, id, failed["id"], s.c.nowMs(), at)
				s.happens(threads.StateError)
				require.Empty(t, s.actions())
			} else {
				s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
					VALUES (?,'r','s.jsonl',?,'PRIVATE','m','waiting','quota',?,?,?)`, id, failed["id"], s.c.nowMs(), at, at)
				s.happens(threads.StateError)
				require.Len(t, s.actions(), 2)
			}
			switch tc.reason {
			case "owner_stopped":
				n, err := s.st.Q.StopWaitingRecovery(s.ctx, db.StopWaitingRecoveryParams{ThreadID: id, ID: "r", Revision: 1})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			case "owner_took_over":
				n, err := s.st.Q.MarkRecoveryHistory(s.ctx, db.MarkRecoveryHistoryParams{ThreadID: id, Reason: tc.reason})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				// 失败条目已不在活动分支，原派发没有结束记录，不能拿主人的回复来报。
				require.NoError(t, s.st.Q.SetThreadLeaf(s.ctx, db.SetThreadLeafParams{ID: id, LeafEntryID: new(second["id"].(string))}))
				require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User("owner"), tt.Reply("PRIVATE OWNER", "stop", "")))
			case "disabled":
				_, err := s.st.Q.DisablePendingRecoveries(s.ctx)
				require.NoError(t, err)
				require.NoError(t, s.th.ConfigureRecovery(s.ctx, quota.New(quota.Config{})))
				require.False(t, s.th.AutomaticRecovery())
			}

			s.in.set(s.in.fail, s.chatB.ID, true)
			s.c = s.restart()
			s.rested(id)
			s.c.settleRestedReports(s.ctx)
			s.consumed(s.chatA)
			s.deferred(s.chatB)
			retry := s.in.texts(s.chatB.ID)
			s.in.set(s.in.fail, s.chatB.ID, false)
			s.clk.Add(reportBackoffMax)
			s.c = s.restart()
			s.c.retryReports(s.ctx)
			s.c.RecoveryChanged(id)
			s.c.processReports(s.ctx)
			for _, chat := range []struct{ id, gen string }{{s.chatA.ID, a}, {s.chatB.ID, b}} {
				got := s.in.texts(chat.id)
				require.Len(t, got, 1)
				require.Contains(t, got[0], "("+chat.gen+")")
				require.Contains(t, got[0], `"outcome":"aborted"`)
				require.Contains(t, got[0], `"stoppedBy":"owner"`)
				require.NotContains(t, got[0], `"error":`)
				require.Contains(t, got[0], `"notice":"`+tc.want)
				require.Contains(t, got[0], "不要重派")
				require.NotContains(t, got[0], "PRIVATE")
				if chat.gen == b {
					require.Equal(t, retry, got)
				}
			}
			s.consumed(s.chatB)
			s.c = s.restart()
			s.c.settleRestedReports(s.ctx)
			s.c.retryReports(s.ctx)
			require.False(t, s.hasReport(id))
			require.Empty(t, s.in.texts(s.chatA.ID))
			require.Empty(t, s.in.texts(s.chatB.ID))
		})
	}
}

// 新派发与旧卡同毫秒、同线程、同收件方，只有派发代号不同。
func TestReportQuotaHistoryNotForReplacement(t *testing.T) {
	s := newQuotaReports(t)
	id := s.w.ID
	s.wrote(s.chatA, ids.New("rep"), "old")
	at := s.c.nowMs() + time.Hour.Milliseconds()
	s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
		VALUES (?,'r','s.jsonl','old','lab','m','waiting','quota',?,?,?)`, id, s.c.nowMs(), at, at)
	s.happens(threads.StateError)
	require.Len(t, s.actions(), 1)
	s.exec(t, `UPDATE thread_recoveries SET phase='stopped',reason='owner_stopped',due_at=NULL,resume_at=NULL WHERE thread_id=?`, id)
	gen := ids.New("rep")
	s.happens(threads.StateError, tt.User(s.wrote(s.chatA, gen, "new")), tt.Reply("", "error", "new failure"))
	got := s.one(s.chatA)
	require.Contains(t, got, "("+gen+")")
	require.Contains(t, got, `"outcome":"error"`)
	require.Contains(t, got, "new failure")
	require.NotContains(t, got, "stoppedBy")
}

func TestReportQuotaCheckingStopNeedsExactFailure(t *testing.T) {
	for _, tc := range []string{"replacement", "different file", "different turn", "untagged"} {
		t.Run(tc, func(t *testing.T) {
			s := newQuotaReports(t)
			id, gen := s.w.ID, ids.New("rep")
			file := "s.jsonl"
			user := tt.User(s.wrote(s.chatA, gen, "same"))
			failed := tt.Reply("", "error", "same failure")
			require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), user, failed))
			switch tc {
			case "replacement":
				// 同一毫秒内同一收件方换代，连派发正文和错误都相同。
				gen = ids.New("rep")
				require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User(s.wrote(s.chatA, gen, "same")), tt.Reply("", "error", "same failure")))
			case "different file":
				file = "other.jsonl"
			case "different turn":
				failed = tt.Reply("", "error", "same failure")
				require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User("owner"), failed))
			case "untagged":
				s.exec(t, `DELETE FROM tagged_inputs WHERE thread_id=? AND tag=?`, id, gen)
			}
			s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since)
				VALUES (?,'r',?,?,'lab','m','stopped','owner_stopped',?)`, id, file, failed["id"], s.c.nowMs())
			s.happens(threads.StateError)
			got := s.one(s.chatA)
			require.Contains(t, got, "("+gen+")")
			require.Contains(t, got, `"outcome":"error"`)
			require.Contains(t, got, "same failure")
			require.NotContains(t, got, "stoppedBy")
		})
	}
}

// 退回修改期间主人结束等待，不能误报最初的成功，也不能因还在等主人定而扣下。
func TestReportQuotaOwnerEndsReviewFix(t *testing.T) {
	s := newQuotaReports(t)
	id, gen := s.w.ID, ids.New("rep")
	s.c.SetReviews(&fakeReviews{hold: true})
	require.NoError(t, s.st.Q.SaveThreadReview(s.ctx, db.SaveThreadReviewParams{ThreadID: id, Enabled: true, State: "asking", Role: "owl", Works: "[]", Allowed: 2, Backs: 1}))
	failed := tt.Reply("", "error", "PRIVATE")
	require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User(s.wrote(s.chatA, gen, "task")), tt.Reply("original", "stop", ""), tt.User("fix"), failed))
	at := s.c.nowMs() + time.Hour.Milliseconds()
	s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
		VALUES (?,'r','s.jsonl',?,'lab','m','waiting','quota',?,?,?)`, id, failed["id"], s.c.nowMs(), at, at)
	s.happens(threads.StateError)
	s.exec(t, `UPDATE thread_recoveries SET phase='stopped',reason='owner_stopped',due_at=NULL,resume_at=NULL WHERE thread_id=?`, id)
	s.c.RecoveryChanged(id)
	s.c.processReports(s.ctx)
	got := s.in.texts(s.chatA.ID)
	require.Len(t, got, 1)
	require.Contains(t, got[0], `"outcome":"aborted"`)
	require.Contains(t, got[0], `"result":"unfinished"`)
	require.NotContains(t, got[0], "original")
	s.consumed(s.chatA)
}

func TestReportQuotaWaitNotForQueuedSend(t *testing.T) {
	testReportQuotaNotForQueuedSend(t, false)
}

func TestReportQuotaCheckingNotForQueuedSend(t *testing.T) {
	testReportQuotaNotForQueuedSend(t, true)
}

func testReportQuotaNotForQueuedSend(t *testing.T, checking bool) {
	s := newQuotaReports(t)
	id, gen := s.w.ID, ids.New("rep")
	first := s.wrote(s.chatA, ids.New("rep"), "first")
	require.NoError(t, s.st.Q.UpsertThreadReport(s.ctx, db.UpsertThreadReportParams{ThreadID: id, ReportTo: s.chatB.ID, RequestedAt: s.c.nowMs(), Gen: gen}))
	require.NoError(t, s.st.Q.InsertThreadSend(s.ctx, db.InsertThreadSendParams{ThreadID: id, Key: "snd_b", State: "queued", Frame: []byte(`{"type":"prompt"}`),
		Attachments: "[]", Tag: gen, Peer: s.chatB.ID, CreatedAt: s.c.nowMs()}))
	at := s.c.nowMs() + time.Hour.Milliseconds()
	if checking {
		failed := tt.Reply("", "error", "PRIVATE")
		require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User(first), failed))
		s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
			VALUES (?,'r','s.jsonl',?,'lab','m','checking','quota_unknown',?,?)`, id, failed["id"], s.c.nowMs(), at)
		s.happens(threads.StateError)
		require.Empty(t, s.actions())
	} else {
		s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
			VALUES (?,'r','s.jsonl','first','lab','m','waiting','quota',?,?,?)`, id, s.c.nowMs(), at, at)
		s.happens(threads.StateError)
		rows := s.actions()
		require.Len(t, rows, 1)
		require.Equal(t, s.chatA.ID, *rows[0].TargetThreadID)
	}
	s.exec(t, `UPDATE thread_recoveries SET phase='stopped',reason='owner_stopped',due_at=NULL,resume_at=NULL WHERE thread_id=?`, id)
	s.c.RecoveryChanged(id)
	s.c.processReports(s.ctx)
	require.Contains(t, s.one(s.chatA), `"stoppedBy":"owner"`)
	require.Empty(t, s.in.texts(s.chatB.ID))
	_, ok := s.reportTo(id, s.chatB.ID)
	require.True(t, ok)
}

// 关着且没有历史卡时与原逻辑一样直接交付带标签的失败帧，不等条目、也不改写原因。
func TestReportQuotaOffWithoutCard(t *testing.T) {
	s := newQuotaReports(t)
	require.NoError(t, s.th.ConfigureRecovery(s.ctx, quota.New(quota.Config{})))
	require.False(t, s.th.RecoveryEnabled())
	gen := ids.New("rep")
	s.wrote(s.chatA, gen, "go")
	s.c.setArmed(gen, 0, "")
	s.c.TurnEnded(threads.TurnEvent{ThreadID: s.w.ID, Tag: gen, Status: threads.TurnError, HasText: true, Error: "quota exceeded"})
	s.c.processReports(s.ctx)
	got := s.one(s.chatA)
	require.Contains(t, got, "is now error ("+gen+")")
	require.Contains(t, got, `"outcome":"error","error":"quota exceeded"`)
	require.Empty(t, s.actions())
}

// prompt_result 先到，登记和失败条目随后才落库；清除登记后即使没有状态变化也应重查，查完再报。
func TestReportQuotaLateEntriesAndReview(t *testing.T) {
	s := newQuotaReports(t)
	id, gen := s.w.ID, ids.New("rep")
	user := tt.User(s.wrote(s.chatA, gen, "go"))
	s.c.setArmed(gen, 0, "")
	require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), user))
	early := threads.TurnEvent{ThreadID: id, Tag: gen, Status: threads.TurnError, Error: "PRIVATE", HasText: true}
	s.c.TurnEnded(early)
	s.c.processReports(s.ctx)
	require.Empty(t, s.in.texts(s.chatA.ID), "失败条目尚未到达")
	at := s.c.nowMs() + time.Hour.Milliseconds()
	failed := tt.Reply("", "error", "PRIVATE")
	require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs()+1, failed))
	s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
		VALUES (?,'r','s.jsonl',?,'lab','m','checking','quota_unknown',?,?)`, id, failed["id"], s.c.nowMs(), at)
	s.c.EntriesAppended(id)
	s.c.processReports(s.ctx)
	require.Empty(t, s.in.texts(s.chatA.ID))
	require.Empty(t, s.actions(), "还未核实，不报时间")

	s.exec(t, `UPDATE thread_recoveries SET phase='waiting',resume_at=?,reason='quota' WHERE thread_id=?`, at, id)
	for range 2 {
		s.c.RecoveryChanged(id)
		s.c.processReports(s.ctx)
	}
	require.Len(t, s.actions(), 1)
	require.Empty(t, s.in.texts(s.chatA.ID))
	s.c.SetReviews(&fakeReviews{hold: true})
	require.NoError(t, s.st.Q.SaveThreadReview(s.ctx, db.SaveThreadReviewParams{ThreadID: id, Enabled: true, State: "checking", Role: "owl", Works: "[]", Allowed: 2}))
	s.entry(id, user["id"].(string), "assistant", "FINAL", "stop", "", at)
	require.NoError(t, s.st.Q.ForgetThreadRecovery(s.ctx, id))
	s.c.RecoveryChanged(id)
	s.c.TurnEnded(early)
	s.c.processReports(s.ctx)
	require.Empty(t, s.in.texts(s.chatA.ID), "旧失败帧不能抢在换人查前回报")
	s.exec(t, `UPDATE thread_reviews SET state='passed' WHERE thread_id=?`, id)
	s.c.ReviewMoved(id, "")
	s.c.processReports(s.ctx)
	got := s.one(s.chatA)
	require.Contains(t, got, `"reply":"FINAL"`)
	require.Contains(t, got, `"result":"passed"`)
	require.NotContains(t, got, "PRIVATE")
}

// 恢复失败时，原回合已经退叶。回报本身投递失败后也不能把这次停止改报成「结果未确认」。
func TestReportQuotaStoppedRedelivery(t *testing.T) {
	s := newQuotaReports(t)
	id, gen := s.w.ID, ids.New("rep")
	require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), tt.User(s.wrote(s.chatA, gen, "go"))))
	s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,attempt)
		VALUES (?,'r','s.jsonl','failed','lab','m','stopped','attempt_limit',?,3)`, id, s.c.nowMs())
	// 消费队列时早先的等待已经变成停止，没有第二个带原标签的 TurnEnded。
	s.c.setArmed(gen, 0, "")
	s.in.set(s.in.fail, s.chatA.ID, true)
	s.c.RecoveryChanged(id)
	s.c.processReports(s.ctx)
	first := s.in.texts(s.chatA.ID)
	require.Len(t, first, 1)
	require.Contains(t, first[0], `"outcome":"error"`)
	s.deferred(s.chatA)
	s.in.set(s.in.fail, s.chatA.ID, false)
	s.clk.Add(reportBackoffMax)
	s.c.retryReports(s.ctx)
	s.consumed(s.chatA)
	require.Equal(t, first, s.in.texts(s.chatA.ID))
}

func TestReportQuotaRestartOnlyRecordsInScope(t *testing.T) {
	s := newQuotaReports(t)
	id := s.w.ID
	other := s.spaceChat(s.space("other", ""))
	s.wrote(s.chatA, ids.New("rep"), "go")
	s.wrote(other, ids.New("rep"), "go")
	at := s.c.nowMs() + time.Hour.Milliseconds()
	s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at,resume_at)
		VALUES (?,'r','s.jsonl','failed','lab','m','waiting','quota',?,?,?)`, id, s.c.nowMs(), at, at)
	s.rested(id)
	// 进程停在登记之后、处理事件之前；即使多次重启也只补一份进展，范围外不记、不投。
	for range 2 {
		s.c = s.restart()
		s.c.settleRestedReports(s.ctx)
	}
	rows := s.actions()
	require.Len(t, rows, 1)
	require.Equal(t, s.chatA.ID, *rows[0].TargetThreadID)
	require.Empty(t, s.in.texts(s.chatA.ID))
	require.Empty(t, s.in.texts(other.ID))
	regs, err := s.st.Q.ListThreadReports(s.ctx, id)
	require.NoError(t, err)
	require.Len(t, regs, 2)
}

// 换人查已进入等主人定时，恢复失败仍和普通失败一样回报，不能在重启后永久扣着。
func TestReportQuotaStoppedReview(t *testing.T) {
	for _, backs := range []int64{0, 1} {
		s := newQuotaReports(t)
		id, gen := s.w.ID, ids.New("rep")
		steps := []tt.Step{tt.User(s.wrote(s.chatA, gen, "go"))}
		if backs > 0 {
			steps = append(steps, tt.Reply("original", "stop", ""), tt.User("fix"))
		}
		steps = append(steps, tt.Reply("", "error", "PRIVATE"))
		require.NoError(t, tt.Append(s.ctx, s.st, id, s.c.nowMs(), steps...))
		s.exec(t, `INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,attempt)
			VALUES (?,'r','s.jsonl',?,'lab','m','stopped','attempt_limit',?,3)`, id, steps[len(steps)-1]["id"], s.c.nowMs())
		s.c.SetReviews(&fakeReviews{})
		require.NoError(t, s.st.Q.SaveThreadReview(s.ctx, db.SaveThreadReviewParams{ThreadID: id, Enabled: true, State: "asking", Role: "owl", Works: "[]", Allowed: 2, Backs: backs}))
		s.rested(id)
		s.c.settleRestedReports(s.ctx)
		got := s.in.texts(s.chatA.ID)
		require.Len(t, got, 1)
		require.Contains(t, got[0], `"outcome":"error"`)
		require.NotContains(t, got[0], "PRIVATE")
		if backs > 0 {
			require.Contains(t, got[0], `"result":"unfinished"`)
		}
		s.consumed(s.chatA)
	}
}
