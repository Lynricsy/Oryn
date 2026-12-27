package coord

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func abortArgs(id, reason string) string {
	b, _ := json.Marshal(map[string]string{"threadId": id, "reason": reason})
	return string(b)
}

// abortWhenRunning 等目标回合真的跑起来后中止；回合还没开始时的拒绝不占限额。
func (e *env) abortWhenRunning(chat apigen.Thread, id, reason string) map[string]any {
	e.t.Helper()
	var r threads.HostToolResult
	require.Eventually(e.t, func() bool {
		r = e.call(chat, ToolAbortThread, abortArgs(id, reason), true)
		return !r.IsError && r.Details.(map[string]any)["stopped"] == true
	}, 20*time.Second, 20*time.Millisecond, "最后一次：%s", &r)
	return details(e.t, r)
}

func (e *env) idle(id string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool { return e.row(id).State == threads.StateIdle }, 20*time.Second, 20*time.Millisecond)
}

// begun 等正文含 text 的输入进转录：回合真的开始了。working 在 prompt 应答时就置上，那时 agent 还会忽略 abort。
func (e *env) begun(id, text string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		var n int
		require.NoError(e.t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM entries WHERE thread_id = ? AND type = 'message' AND instr(payload, ?) > 0`, id, text).Scan(&n))
		return n > 0
	}, 20*time.Second, 20*time.Millisecond)
}

// reportOf 等目标线程的下一条终态回报，返回包裹里的 JSON。
func (e *env) reportOf(id string) reportBody {
	e.t.Helper()
	for {
		select {
		case text := <-e.texts:
			if !strings.HasPrefix(text, "[Oryn thread report · automatic] "+id+" ") {
				continue
			}
			line := strings.Split(text, "\n")[2]
			var b reportBody
			require.NoError(e.t, json.Unmarshal([]byte(line), &b), text)
			return b
		case <-time.After(20 * time.Second):
			e.t.Fatal("没有等到回报")
		}
	}
}

// 端到端（真起 fakeomp）：中止自己派出的线程，记录进转录、回报写明是自己中止的、排队的消息照常执行、之后还能继续；
// 每对话每小时 5 次，写审计。
func TestSpaceAbortThread(t *testing.T) {
	e := newEnv(t, false)
	e.c.SetReadSecrets(fakeReadSecrets{}, fakeReadSecrets{})
	chat := e.spaceChat(e.space("Alpha", ""))
	never := "probe waitfile " + filepath.Join(t.TempDir(), "never")
	args, _ := json.Marshal(map[string]string{"prompt": never})
	id := details(t, e.call(chat, ToolCreateThread, string(args), true))["threadId"].(string)

	res := e.abortWhenRunning(chat, id, "重复空转\n**第二行** "+fakeVaultSecret)
	assert.Equal(t, id, res["threadId"])
	b := e.reportOf(id)
	assert.Equal(t, threads.TurnAborted, b.Outcome)
	assert.Equal(t, "you", b.StoppedBy)
	const reason = "重复空转 **第二行** [REDACTED:API_TOKEN]"
	require.Eventually(t, func() bool {
		rows, err := e.st.DB.QueryContext(e.ctx, `SELECT payload FROM entries WHERE thread_id = ? AND type = 'custom_message'`, id)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var p string
			require.NoError(t, rows.Scan(&p))
			if strings.Contains(p, "oryn-coordinator-stop") {
				assert.Contains(t, p, "Space「Alpha」的协调者中止了本回合")
				assert.Contains(t, p, reason)
				assert.NotContains(t, p, fakeVaultSecret)
				return true
			}
		}
		return false
	}, 20*time.Second, 20*time.Millisecond, "转录里要有主人看得到的记录")
	e.idle(id)
	assert.Nil(t, e.row(id).ArchivedAt)
	act := e.actions()[0]
	assert.Equal(t, ToolAbortThread, act.Action)
	assert.Equal(t, threads.KindSpace, act.ActorKind)
	assert.True(t, act.Ok)
	assert.Equal(t, reason, act.Summary)
	assert.Equal(t, id, deref(act.TargetThreadID))

	// 空闲时是明确的结果，不是错误，也不占限额
	for range 6 {
		m := details(t, e.call(chat, ToolAbortThread, abortArgs(id, "r"), true))
		assert.Equal(t, false, m["stopped"])
	}

	send := func(msg string) {
		t.Helper()
		m, _ := json.Marshal(map[string]any{"threadId": id, "message": msg, "steer": false})
		details(t, e.call(chat, ToolSendMessage, string(m), true))
	}
	// 排队的消息不受影响：第一条被中止后第二条照常执行并完成
	send(never)
	require.Eventually(t, func() bool { return e.row(id).State == threads.StateWorking }, 20*time.Second, 20*time.Millisecond)
	send("after the stop")
	e.abortWhenRunning(chat, id, "r")
	assert.Equal(t, threads.TurnCompleted, e.reportOf(id).Outcome)
	e.idle(id)

	for range 3 {
		send(never)
		e.abortWhenRunning(chat, id, "r")
		assert.Equal(t, "you", e.reportOf(id).StoppedBy)
		e.idle(id)
	}
	send(never)
	require.Eventually(t, func() bool {
		return strings.HasPrefix(e.call(chat, ToolAbortThread, abortArgs(id, "r"), true).Text, CodeRateLimited+":")
	}, 20*time.Second, 20*time.Millisecond, "第 6 次限速")
	assert.Equal(t, threads.StateWorking, e.row(id).State)
	e.clk.Add(time.Hour)
	e.abortWhenRunning(chat, id, "r")
}

// 主人自己开的回合拒绝中止；主人自己停的，回报写明是主人。
func TestSpaceAbortOwnerTurn(t *testing.T) {
	e := newEnv(t, false)
	chat := e.spaceChat(e.space("Alpha", ""))
	id := details(t, e.call(chat, ToolCreateThread, `{"prompt":"hi"}`, true))["threadId"].(string)
	assert.Empty(t, e.reportOf(id).StoppedBy)
	e.idle(id)
	never := "probe waitfile " + filepath.Join(t.TempDir(), "never")
	const ownerMark, sentMark = "owner-turn-mark", "sent-turn-mark"
	owner := func(frame map[string]string) {
		b, _ := json.Marshal(frame)
		require.NoError(t, e.th.Command(e.ctx, id, b, func(json.RawMessage) {}))
	}
	stop := func() {
		t.Helper()
		// 输入进了转录，控制面未必已经对上是哪个回合：在那之前取不到标识（agent_unavailable），停不了
		var turn *apigen.RunningTurn
		var err error
		require.Eventually(t, func() bool {
			turn, err = e.th.RunningTurn(e.ctx, id)
			return err == nil && turn != nil
		}, 20*time.Second, 5*time.Millisecond, "最后一次：%v", &err)
		owner(map[string]string{"type": "abort", "orynTurn": turn.ID})
	}
	owner(map[string]string{"type": "prompt", "message": ownerMark + "\n" + never})
	r := e.call(chat, ToolAbortThread, abortArgs(id, "r"), true)
	assert.True(t, strings.HasPrefix(r.Text, threads.CodeOwnerTurn+":"), r.Text)
	assert.Equal(t, threads.StateWorking, e.row(id).State)
	e.begun(id, ownerMark)
	stop()
	e.idle(id)

	m, _ := json.Marshal(map[string]string{"threadId": id, "message": sentMark + "\n" + never})
	details(t, e.call(chat, ToolSendMessage, string(m), true))
	e.begun(id, sentMark)
	stop()
	b := e.reportOf(id)
	assert.Equal(t, threads.TurnAborted, b.Outcome)
	assert.Equal(t, "owner", b.StoppedBy)
}

// 只认自己用 create_thread 派出、仍在本 Space 的非 runner 线程；拒绝的文案只有调用方给的 id。
func TestSpaceAbortOnlyOwnThreads(t *testing.T) {
	e := newEnv(t, true)
	prj := e.project("alpha")
	sp := e.space("Alpha", prj)
	chat := e.spaceChat(sp)
	other := e.spaceChat(e.space("Beta", prj))
	mk := func(p threads.CreateParams) string {
		t.Helper()
		p.Prompt, p.Title = "w", "SECRET-TITLE"
		w, err := e.th.Create(e.ctx, p)
		require.NoError(t, err)
		return w.ID
	}
	own := mk(threads.CreateParams{SpaceID: sp.ID, ProjectID: prj, ParentThreadID: chat.ID})
	moved := mk(threads.CreateParams{ProjectID: prj, ParentThreadID: chat.ID})
	runner := mk(threads.CreateParams{SpaceID: sp.ID, ParentThreadID: chat.ID})
	e.exec(t, `UPDATE threads SET cwd = '/home/me' WHERE id = '`+runner+`'`)

	details(t, e.call(chat, ToolAbortThread, abortArgs(own, "r"), true))
	for name, tc := range map[string]struct{ id, code string }{
		"主人在本 Space 建的":       {mk(threads.CreateParams{SpaceID: sp.ID}), CodeForbidden},
		"同项目、不在本 Space":       {mk(threads.CreateParams{ProjectID: prj}), CodeForbidden},
		"别的协调者派到同项目的":         {mk(threads.CreateParams{ProjectID: prj, SpaceID: *other.SpaceID, ParentThreadID: other.ID}), CodeForbidden},
		"别的协调者派出、移进本 Space 的": {mk(threads.CreateParams{SpaceID: sp.ID, ParentThreadID: other.ID}), CodeForbidden},
		"自己派出、已移出 Space":      {moved, CodeForbidden},
		"范围外":                 {mk(threads.CreateParams{}), CodeForbidden},
		"不存在":                 {"T-none", CodeForbidden},
		"runner":              {runner, threads.CodeRunnerUnsupported},
	} {
		r := e.call(chat, ToolAbortThread, abortArgs(tc.id, "r"), true)
		assert.True(t, r.IsError && strings.HasPrefix(r.Text, tc.code+":"), "%s: %s", name, r.Text)
		assert.NotContains(t, r.Text, "SECRET-TITLE", name)
		assert.NotContains(t, r.Text, "Beta", name)
	}
	assert.True(t, strings.HasPrefix(e.call(chat, ToolAbortThread, abortArgs(own, " "), true).Text, CodeInvalid+":"))
	assert.True(t, strings.HasPrefix(e.call(chat, ToolSetThreadModel, `{"threadId":"`+own+`","model":"a/b"}`, true).Text, "unknown_tool:"), "换模型没有开放")
}

func TestStoppedBy(t *testing.T) {
	ev := func(kind, conv string) threads.TurnEvent {
		return threads.TurnEvent{Status: threads.TurnAborted, Stop: threads.Stopper{Kind: kind, Conversation: conv}}
	}
	assert.Equal(t, "you", stoppedBy(ev(threads.StoppedByCoordinator, "T-c"), "T-c"))
	assert.Equal(t, "coordinator", stoppedBy(ev(threads.StoppedByCoordinator, "T-c"), "T-d"))
	assert.Equal(t, "system", stoppedBy(ev(threads.StoppedBySystem, ""), "T-c"))
	assert.Equal(t, "unknown", stoppedBy(ev("", ""), "T-c"))
	assert.Empty(t, stoppedBy(threads.TurnEvent{Status: threads.TurnCompleted}, "T-c"))
}

// 正文因密钥解不开而扣下时，是谁中止的仍要说。
func TestStoppedBySurvivesWithheldReport(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("Alpha", ""))
	id := details(t, e.call(chat, ToolCreateThread, `{"prompt":"w"}`, true))["threadId"].(string)
	e.c.SetReadSecrets(fakeReadSecrets{err: secrets.ErrUnreadable}, fakeReadSecrets{})
	e.c.deliverReport(e.ctx, db.ThreadReport{ThreadID: id, ReportTo: chat.ID, Gen: "rep_x_0000"}, threads.StateIdle,
		reportBody{Outcome: threads.TurnAborted, Reply: "body", StoppedBy: "owner"}, true)
	b := e.reportOf(id)
	assert.Equal(t, "owner", b.StoppedBy)
	assert.Empty(t, b.Reply)
}

// parent_thread_id 只有 create_thread 会写成协调对话 id：分叉与 orb 内 thread.create 的父线程必须是工作线程，它们建出的
// 线程不算协调者派出的。
func TestSpaceAbortParentOrigins(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	own := details(t, e.call(chat, ToolCreateThread, `{"prompt":"w"}`, true))["threadId"].(string)

	child, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "w", SpaceID: sp.ID, ParentThreadID: own})
	require.NoError(t, err)
	r := e.call(chat, ToolAbortThread, abortArgs(child.ID, "r"), true)
	assert.True(t, r.IsError && strings.HasPrefix(r.Text, CodeForbidden+":"), "它派出的线程自己再开或分叉出的：%s", r.Text)

	entry := "e1"
	_, err = e.th.Fork(e.ctx, chat.ID, &entry, "share")
	assert.Equal(t, threads.CodeCoordinatorRestricted, errCode(err), "协调对话不能分叉")
	row := e.row(chat.ID)
	_, err = e.c.onThreadCreate(e.ctx, *row.OrbID, json.RawMessage(`{"threadId":"`+chat.ID+`","prompt":"w"}`))
	require.Error(t, err, "协调对话不能经 orb 建线程")
	n, err := e.st.Q.CountOpenChildren(e.ctx, chat.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// 删掉 Space 再建同名的：新协调对话是另一个 id，旧对话派出的线程移进来也不能中止。
func TestSpaceAbortAfterRebuild(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	old := details(t, e.call(e.spaceChat(sp), ToolCreateThread, `{"prompt":"w"}`, true))["threadId"].(string)
	require.NoError(t, e.c.DeleteSpace(e.ctx, sp.ID))
	again := e.space("Alpha", "")
	_, err := e.th.Patch(e.ctx, old, apigen.ThreadPatch{SpaceID: new(again.ID)})
	require.NoError(t, err)
	r := e.call(e.spaceChat(again), ToolAbortThread, abortArgs(old, "r"), true)
	assert.True(t, r.IsError && strings.HasPrefix(r.Text, CodeForbidden+":"), r.Text)
}

// 中止来源与续读标记、丢弃说明、扣下正文的状态回报、范围通知叠加：前三种都说是谁中止的，范围外的一个字都不说。
func TestStoppedByWithOtherReportFields(t *testing.T) {
	d := departures()[0]
	e, sp, chat, target := leaveEnv(t, d.inSpace)
	send := func(dropped int64) string {
		t.Helper()
		sc := &reportScript{steps: []string{"ack"}}
		e.c.autoDeliver = reads(e.c, sc.deliver)
		if dropped > 0 {
			e.c.reportDropped(e.ctx, chat.ID, dropped)
		}
		gen := e.askThread(chat, target.ID)
		e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: gen, Status: threads.TurnAborted, HasText: true,
			Text: "REPLY " + strings.Repeat("长", maxReportRunes), Stop: threads.Stopper{Kind: threads.StoppedByOwner}})
		e.waitReport(target.ID)
		require.Len(t, sc.sentTexts(), 1)
		return sc.sentTexts()[0]
	}
	body := func(text string) (b reportBody) {
		t.Helper()
		require.NoError(t, json.Unmarshal([]byte(strings.Split(text, "\n")[2]), &b), text)
		return b
	}
	b := body(send(2))
	assert.Equal(t, "owner", b.StoppedBy)
	assert.Contains(t, b.Continue, "read_thread")
	assert.Contains(t, b.Notice, "2 条回报")

	bad := &fakeReadSecrets{err: secrets.ErrUnreadable}
	e.c.SetReadSecrets(bad, bad)
	b = body(send(1))
	assert.Equal(t, "owner", b.StoppedBy)
	assert.Contains(t, b.Notice, "1 条回报")
	assert.Empty(t, b.Reply+b.Continue+b.Title)

	d.leave(e, sp, target.ID)
	sc := &reportScript{steps: []string{"ack"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	require.NoError(t, e.st.Q.UpsertThreadReport(e.ctx, db.UpsertThreadReportParams{
		ThreadID: target.ID, ReportTo: chat.ID, RequestedAt: e.c.nowMs(), Gen: "rep_out_0000"}))
	e.c.TurnEnded(threads.TurnEvent{ThreadID: target.ID, Tag: "rep_out_0000", Status: threads.TurnAborted, Stop: threads.Stopper{Kind: threads.StoppedByOwner}})
	e.waitReport(target.ID)
	require.Len(t, sc.sentTexts(), 1)
	assertScopeNotice(t, sc.sentTexts()[0], target, "stoppedBy", "aborted", "owner\"")
}
