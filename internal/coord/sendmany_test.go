package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// manyArgs 拼出 send_message 的参数；每项是「线程 id」或「线程 id|补充」。
func manyArgs(message string, targets ...string) string {
	a := map[string]any{"message": message}
	var list []map[string]string
	for _, t := range targets {
		id, note, _ := strings.Cut(t, "|")
		m := map[string]string{"threadId": id}
		if note != "" {
			m["note"] = note
		}
		list = append(list, m)
	}
	a["threads"] = list
	b, _ := json.Marshal(a)
	return string(b)
}

// manyResults 解出各条的状态（按结果的顺序）与错误说明；全都没发出去时结果在错误码那一行之后。
func manyResults(t *testing.T, r threads.HostToolResult) (order []string, status, reason map[string]string) {
	t.Helper()
	text := r.Text
	if r.IsError {
		_, text, _ = strings.Cut(text, "\n")
	}
	var v struct{ Results []sendResult }
	require.NoError(t, json.Unmarshal([]byte(text), &v), r.Text)
	status, reason = map[string]string{}, map[string]string{}
	for _, x := range v.Results {
		order = append(order, x.ThreadID)
		status[x.ThreadID], reason[x.ThreadID] = x.Status, x.Error
	}
	require.Len(t, status, len(order), "每条线程恰好一个结果")
	return order, status, reason
}

// got 是 threadID 从协调对话 conv 收到的正文（去掉来源头行），按先后。
func (e *env) got(threadID, conv string) []string {
	e.t.Helper()
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT frame FROM thread_sends WHERE thread_id = ? AND peer = ? ORDER BY seq`, threadID, conv)
	require.NoError(e.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var frame []byte
		require.NoError(e.t, rows.Scan(&frame))
		var f struct{ Message string }
		require.NoError(e.t, json.Unmarshal(frame, &f))
		_, body, _ := strings.Cut(f.Message, "\n")
		out = append(out, body)
	}
	require.NoError(e.t, rows.Err())
	return out
}

func sendAudits(acts []db.CoordAction) map[string]string {
	out := map[string]string{}
	for _, a := range slices.Backward(acts) {
		if a.Action == string(apigen.ActionSendMessage) {
			out[deref(a.TargetThreadID)] = "ok"
			if !a.Ok {
				out[deref(a.TargetThreadID)] = deref(a.Error)
			}
		}
	}
	return out
}

// 一批里混着范围内外、不存在、Runner、已归档与重复的线程：各得各的结果，没发出去的不影响别的；补充只给写了它的那条；
// 回报登记与操作记录逐条和单发一样。
func TestSendManyMixed(t *testing.T) {
	e := newSpaceScopeEnv(t)
	require.NoError(t, e.th.Archive(e.ctx, e.elsewhere.ID))
	r := e.call(e.bound, ToolSendMessage, manyArgs("please rebase",
		e.in.ID, e.other.ID, "T-missing", e.sibling.ID+"|then fix the lint", e.runner.ID, e.elsewhere.ID, e.in.ID, e.free.ID, e.bound.ID), true)
	require.False(t, r.IsError, r.Text)
	order, status, reason := manyResults(t, r)
	assert.Equal(t, []string{e.in.ID, e.other.ID, "T-missing", e.sibling.ID, e.runner.ID, e.elsewhere.ID, e.free.ID, e.bound.ID}, order, "重复的只算一条")
	want := map[string]string{
		e.in.ID: sendStatusWaiting, e.sibling.ID: sendStatusWaiting, // 环境还没起来
		e.other.ID: CodeForbidden, "T-missing": CodeForbidden, e.free.ID: CodeForbidden,
		e.runner.ID: threads.CodeRunnerUnsupported, e.elsewhere.ID: codeArchived, e.bound.ID: CodeInvalidTarget,
	}
	assert.Equal(t, want, status)
	assert.Equal(t, strings.ReplaceAll(reason["T-missing"], "T-missing", e.other.ID), reason[e.other.ID], "分不出是越界还是不存在")

	assert.Equal(t, []string{"please rebase"}, e.got(e.in.ID, e.bound.ID))
	assert.Equal(t, []string{"please rebase\n\nthen fix the lint"}, e.got(e.sibling.ID, e.bound.ID))
	audits := sendAudits(e.actions())
	for id, st := range want {
		sent := st == sendStatusWaiting
		if !sent {
			assert.Empty(t, e.got(id, e.bound.ID), id)
			assert.Equal(t, st, audits[id], "操作记录 "+id)
		} else {
			assert.Equal(t, "ok", audits[id])
		}
		_, armed := e.reportTo(id, e.bound.ID)
		assert.Equal(t, sent, armed, "回报登记 "+id)
	}
	assert.Len(t, audits, len(want))
}

// 批量与单发对同一条线程的放行判断逐一相同（Space 协调者与全局助手）；助手查不到的是 not_found。
func TestSendManySameScopeAsSingle(t *testing.T) {
	for _, who := range []string{"bound", "free", "assistant"} {
		t.Run(who, func(t *testing.T) {
			e := newSpaceScopeEnv(t)
			asst2 := e.assistant()
			chat := map[string]apigen.Thread{"bound": e.bound, "free": e.free}[who]
			if who == "assistant" {
				chat = e.assistant()
			}
			ids := []string{e.in.ID, e.sibling.ID, e.elsewhere.ID, e.other.ID, e.loose.ID, e.runner.ID, e.foreignRunner.ID,
				e.bound.ID, e.free.ID, asst2.ID, chat.ID, "T-missing"}
			_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, manyArgs("many", ids...), true))
			for _, id := range ids {
				single := e.call(chat, ToolSendMessage, `{"threadId":"`+id+`","message":"one"}`, true)
				if single.IsError {
					assert.Equal(t, errCodeOf(t, single), status[id], id)
				} else {
					assert.Contains(t, []string{sendStatusSent, sendStatusWaiting}, status[id], id)
				}
			}
			if who == "assistant" {
				assert.Equal(t, CodeNotFound, status["T-missing"])
				assert.Equal(t, sendStatusWaiting, status[e.bound.ID], "Space 的协调对话还没起来")
			}
		})
	}
}

// 重试整批：已经收到的不再发、不占额度、不改回报登记，上次没成的补发；补充不同就是另一条消息；过了时限再发同样的话是有意的。
func TestSendManyRetry(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a, b, c := e.workIn(sp, "a").ID, e.workIn(sp, "b").ID, e.workIn(sp, "c").ID
	require.NoError(t, e.th.Archive(e.ctx, c))
	args := manyArgs("run the checks", a, b+"|skip e2e", c)
	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, args, true))
	require.Equal(t, codeArchived, status[c])
	gen := e.report(a).Gen

	no := false
	_, err := e.th.Patch(e.ctx, c, apigen.ThreadPatch{Archived: &no})
	require.NoError(t, err)
	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, args, true))
	assert.Equal(t, map[string]string{a: sendStatusWaiting, b: sendStatusWaiting, c: sendStatusWaiting}, status)
	assert.Equal(t, []string{"run the checks"}, e.got(a, chat.ID))
	assert.Equal(t, []string{"run the checks\n\nskip e2e"}, e.got(b, chat.ID))
	assert.Equal(t, []string{"run the checks"}, e.got(c, chat.ID))
	assert.Equal(t, gen, e.report(a).Gen, "没有再发，回报登记不变")
	_, left, _ := e.c.lim.takeN(chat.ID+"|send_message", e.clk.Now(), 0, sendMessageRules)
	assert.Equal(t, 60-4, left, "a、b、c（没发成，和单发一样算）与补发的 c")

	r := e.call(chat, ToolSendMessage, args, true)
	require.False(t, r.IsError, "全都发过了不算失败："+r.Text)

	// 别的协调对话发同样的话不受影响
	asst := e.assistant()
	_, status, _ = manyResults(t, e.call(asst, ToolSendMessage, manyArgs("run the checks", a), true))
	assert.Equal(t, sendStatusWaiting, status[a])

	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, manyArgs("run the checks", a+"|now with e2e"), true))
	assert.Equal(t, sendStatusWaiting, status[a])
	details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+a+`","message":"run the checks"}`, true))
	assert.Len(t, e.got(a, chat.ID), 3)
}

// 认作重试的时限从那条线程收下时算起，恰好 10 分钟：整批开始与收下跨了格也一样。过了之后再发同样的话是有意的。
func TestSendManyRepeatWindow(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a := e.workIn(sp, "a").ID
	args := manyArgs("status?", a)
	e.clk.Add(10*time.Minute - time.Second) // 02:09:59，这一格的最后一秒
	details(t, e.call(chat, ToolSendMessage, args, true))
	e.clk.Add(2 * time.Second)
	accepted := e.clk.Now()
	// threads 用真实时钟，对到假时钟上
	set := func(q string, args ...any) {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE thread_sends SET `+q+` WHERE thread_id = ? AND peer = ?`, append(args, a, chat.ID)...)
		require.NoError(t, err)
	}
	set(`created_at = ?, state = 'done'`, accepted.UnixMilli())
	e.clk.Add(repeatWindow - time.Millisecond) // 02:20:00.999，已经隔了两格
	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, args, true))
	assert.Equal(t, sendStatusAlreadySent, status[a])

	// 不知道执行没有的：不重投，也不当作失败
	gen := e.report(a).Gen
	set(`state = 'returned', unsure = 1`)
	r := e.call(chat, ToolSendMessage, args, true)
	_, status, _ = manyResults(t, r)
	assert.False(t, r.IsError)
	assert.Equal(t, sendStatusUnconfirmed, status[a])
	assert.Equal(t, gen, e.report(a).Gen)
	assert.Len(t, e.got(a, chat.ID), 1)

	e.clk.Add(time.Millisecond)
	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, args, true))
	assert.Equal(t, sendStatusWaiting, status[a])
	assert.Len(t, e.got(a, chat.ID), 2)
	assert.NotEqual(t, gen, e.report(a).Gen)
}

// 确定没有执行、已经退回的不算发过：重试时补发，另登记回报。
func TestSendManyRetryReturned(t *testing.T) {
	e := newEnv(t, false)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a := e.workIn(sp, "a").ID
	require.Eventually(t, func() bool { return e.row(a).State == threads.StateIdle }, 20*time.Second, 20*time.Millisecond)
	args := manyArgs("go", a)
	details(t, e.call(chat, ToolSendMessage, args, true))
	select {
	case text := <-e.texts: // 上一次的回合与回报都结束了，内存里不再有它
		require.Contains(t, text, `"outcome":"completed"`)
	case <-time.After(30 * time.Second):
		t.Fatal("没有等到回报")
	}
	// 回报可能先于这条投递记录结清：没结清就改，随后的结清会把它盖回 done
	require.Eventually(t, func() bool {
		r, err := e.st.DB.ExecContext(e.ctx, `UPDATE thread_sends SET state = 'returned' WHERE thread_id = ? AND peer = ? AND state = 'done'`, a, chat.ID)
		require.NoError(t, err)
		n, err := r.RowsAffected()
		require.NoError(t, err)
		return n == 1
	}, 20*time.Second, 5*time.Millisecond, "投递记录没有结清")
	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, args, true))
	assert.Equal(t, sendStatusSent, status[a])
	select {
	case text := <-e.texts:
		assert.Contains(t, text, a+" is now idle (", "补发的那次真的跑了一个回合")
		assert.Contains(t, text, `"outcome":"completed"`)
	case <-time.After(30 * time.Second):
		t.Fatal("补发之后没有回报")
	}
}

// 限流按条数扣，与单发同一份额度：放不下时一条都不发、一条都不扣，每条都记成被限流；越界的照样是越界。额度回来后同一次调用照常。
func TestSendManyRateLimit(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	outside := e.work("elsewhere").ID
	var ids []string
	for i := range 5 {
		ids = append(ids, e.workIn(sp, fmt.Sprint("w", i)).ID)
	}
	for i := range 11 { // 55 条
		_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, manyArgs(fmt.Sprint("m", i), ids...), true))
		require.Equal(t, sendStatusWaiting, status[ids[0]])
	}
	for range 2 { // 共 57 条
		details(t, e.call(chat, ToolSendMessage, `{"threadId":"`+ids[0]+`","message":"x"}`, true))
	}
	before := len(e.got(ids[0], chat.ID))
	r := e.call(chat, ToolSendMessage, manyArgs("last", append(ids, outside)...), true)
	assert.Equal(t, CodeRateLimited, errCodeOf(t, r))
	assert.Contains(t, r.Text, "nothing was sent: this needs 5 messages, and 3 of the 60")
	assert.Contains(t, r.Text, "in 10 minute(s)")
	_, status, _ := manyResults(t, r)
	audits := sendAudits(e.actions())
	for _, id := range ids {
		assert.Equal(t, CodeRateLimited, status[id])
		assert.Equal(t, CodeRateLimited, audits[id])
		assert.NotContains(t, e.got(id, chat.ID), "last")
	}
	assert.Equal(t, CodeForbidden, status[outside])
	assert.Len(t, e.got(ids[0], chat.ID), before)

	details(t, e.call(chat, ToolSendMessage, manyArgs("fits", ids[:3]...), true))
	assert.Equal(t, CodeRateLimited, errCodeOf(t, e.call(chat, ToolSendMessage, `{"threadId":"`+ids[0]+`","message":"x"}`, true)), "批量用掉的，单发也不能再用")
	e.clk.Add(10 * time.Minute)
	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, manyArgs("last", ids...), true))
	assert.Equal(t, sendStatusWaiting, status[ids[4]])
}

// 部分成功后重试、额度又不够：发过的照样认得，写明还剩几条、几分钟后再试；照提示只补没发出的，发过的不会再收到。
func TestSendManyRetryRateLimited(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a, b, c := e.workIn(sp, "a").ID, e.workIn(sp, "b").ID, e.workIn(sp, "c").ID
	require.NoError(t, e.th.Archive(e.ctx, b))
	require.NoError(t, e.th.Archive(e.ctx, c))
	args := manyArgs("go", a, b, c)
	details(t, e.call(chat, ToolSendMessage, args, true))                                                                                           // 3 条
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE thread_sends SET created_at = ?, state = 'done' WHERE peer = ?`, e.clk.Now().UnixMilli(), chat.ID) // 对到假时钟上
	require.NoError(t, err)
	e.clk.Add(4 * time.Minute)
	for range 56 {
		require.True(t, e.c.lim.allow(chat.ID+"|send_message", e.clk.Now(), sendMessageRules))
	}
	no := false
	for _, id := range []string{b, c} {
		_, err := e.th.Patch(e.ctx, id, apigen.ThreadPatch{Archived: &no})
		require.NoError(t, err)
	}
	r := e.call(chat, ToolSendMessage, args, true)
	_, status, _ := manyResults(t, r)
	assert.Equal(t, map[string]string{a: sendStatusAlreadySent, b: CodeRateLimited, c: CodeRateLimited}, status)
	assert.Contains(t, r.Text, "this needs 2 messages, and 1 of the 60 per 10 minutes are left in this conversation. Try again in 6 minute(s), listing only the threads marked rate_limited")
	assert.Contains(t, r.Text, "To repeat it on purpose, use threadId", "混着限流时，发过的照样有说明")
	assert.Empty(t, e.got(b, chat.ID))

	e.clk.Add(6*time.Minute - time.Millisecond)
	assert.Equal(t, CodeRateLimited, errCodeOf(t, e.call(chat, ToolSendMessage, manyArgs("go", b, c), true)))
	e.clk.Add(time.Millisecond)
	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, manyArgs("go", b, c), true))
	assert.Equal(t, map[string]string{b: sendStatusWaiting, c: sendStatusWaiting}, status)
	for _, id := range []string{a, b, c} {
		assert.Equal(t, []string{"go"}, e.got(id, chat.ID))
	}
}

// 参数不对时整批不发。
func TestSendManyInvalid(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a := e.workIn(sp, "a").ID
	var many []string
	for i := range maxSendThreads + 1 {
		many = append(many, fmt.Sprint("T-", i))
	}
	for name, args := range map[string]string{
		"超过上限":     manyArgs("hi", append(many, a)...),
		"两段不同的补充":  manyArgs("hi", a+"|one", a+"|two"),
		"没有正文":     manyArgs(" ", a),
		"又给单个线程":   `{"message":"hi","threadId":"` + a + `","threads":[{"threadId":"` + a + `"}]}`,
		"又给 Space": `{"message":"hi","space":"Alpha","threads":[{"threadId":"` + a + `"}]}`,
		"要答复":      `{"message":"hi","needsReply":true,"threads":[{"threadId":"` + a + `"}]}`,
	} {
		assert.Equal(t, CodeInvalid, errCodeOf(t, e.call(chat, ToolSendMessage, args, true)), name)
	}
	assert.Empty(t, e.got(a, chat.ID))
	_, left, _ := e.c.lim.takeN(chat.ID+"|send_message", e.clk.Now(), 0, sendMessageRules)
	assert.Equal(t, 60, left)

	// 全都没发出去是出错，各条的原因仍在
	r := e.call(chat, ToolSendMessage, manyArgs("hi", many[:2]...), true)
	assert.Equal(t, codeNotSent, errCodeOf(t, r))
	_, status, _ := manyResults(t, r)
	assert.Equal(t, map[string]string{"T-0": CodeForbidden, "T-1": CodeForbidden}, status)
	// 空的 threads 等于没给
	details(t, e.call(chat, ToolSendMessage, `{"message":"hi","threads":[],"threadId":"`+a+`"}`, true))
}

// 真实 agent（fakeomp）：在跑的线程直接收下，每条线程各自回报一次。
func TestSendManyDelivered(t *testing.T) {
	e := newEnv(t, false)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	ids := []string{e.workIn(sp, "a").ID, e.workIn(sp, "b").ID, e.workIn(sp, "c").ID}
	for _, id := range append([]string{chat.ID}, ids...) {
		require.Eventually(t, func() bool { return e.row(id).State == threads.StateIdle }, 20*time.Second, 20*time.Millisecond)
	}
	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, manyArgs("status?", ids...), true))
	for _, id := range ids {
		assert.Equal(t, sendStatusSent, status[id])
	}
	reported := map[string]int{}
	for range ids {
		select {
		case text := <-e.texts:
			for _, id := range ids {
				if strings.HasPrefix(text, "[Oryn thread report · automatic] "+id+" ") {
					reported[id]++
				}
			}
		case <-time.After(30 * time.Second):
			t.Fatal("没有等齐回报")
		}
	}
	assert.Equal(t, map[string]int{ids[0]: 1, ids[1]: 1, ids[2]: 1}, reported)
	require.Eventually(t, func() bool { return !e.hasReport(ids[0]) && !e.hasReport(ids[1]) && !e.hasReport(ids[2]) }, 10*time.Second, 20*time.Millisecond)
	_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, manyArgs("status?", ids...), true))
	for _, id := range ids {
		assert.Equal(t, sendStatusAlreadySent, status[id])
		assert.False(t, e.hasReport(id), "重试没有再发")
	}
	assert.Empty(t, e.sent(), "没有多出来的回报")
}

// 发到一半被取消（超时）：后面的没发出去；重试整批只补没发出的，每条一份回报登记。
func TestSendManyCancelled(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	ids := []string{e.workIn(sp, "a").ID, e.workIn(sp, "b").ID, e.workIn(sp, "c").ID}
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	n := 0
	e.c.afterSend = func() {
		if n++; n == 2 {
			cancel()
		}
	}
	args := manyArgs("go", ids...)
	e.c.HostToolCall(ctx, threads.HostToolCall{ThreadID: chat.ID, Kind: threads.KindSpace, SpaceID: sp.ID, ToolCallID: "t1", Name: ToolSendMessage, Args: json.RawMessage(args)})
	e.c.afterSend = nil
	require.Empty(t, e.got(ids[2], chat.ID))
	_, armed := e.reportTo(ids[2], chat.ID)
	require.False(t, armed)

	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, args, true))
	assert.Equal(t, map[string]string{ids[0]: sendStatusWaiting, ids[1]: sendStatusWaiting, ids[2]: sendStatusWaiting}, status)
	for _, id := range ids {
		assert.Equal(t, []string{"go"}, e.got(id, chat.ID))
		e.report(id) // 恰好一份
	}
}

// 投出后马上被退回的（agent 没有接）不能写成已送达；重试时补发。
func TestSendManyNotTaken(t *testing.T) {
	e := newEnv(t, true)
	sp := e.space("Alpha", "")
	chat := e.spaceChat(sp)
	a, b := e.workIn(sp, "a").ID, e.workIn(sp, "b").ID
	e.c.afterSend = func() {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE thread_sends SET state = 'returned' WHERE thread_id = ? AND peer = ?`, a, chat.ID)
		require.NoError(t, err)
	}
	_, status, _ := manyResults(t, e.call(chat, ToolSendMessage, manyArgs("go", a, b), true))
	assert.Equal(t, map[string]string{a: codeNotDelivered, b: sendStatusWaiting}, status)
	assert.Equal(t, map[string]string{a: codeNotDelivered, b: "ok"}, sendAudits(e.actions()))

	r := e.call(chat, ToolSendMessage, `{"threadId":"`+a+`","message":"again"}`, true)
	assert.True(t, r.IsError && strings.HasPrefix(r.Text, codeNotDelivered), r.Text)
}

// 收下之后查不到走到了哪一步、或收下它的进程恰好没了：不能写成已送达。重试整批不再发，每条线程只收到一次。
func TestSendUnconfirmed(t *testing.T) {
	for name, tc := range map[string]struct {
		lose  func(e *env, threadID string, cancel func())
		retry string // 重试时查得到了：这里的线程没有环境，消息还排着
	}{
		"查询失败": {func(_ *env, _ string, cancel func()) { cancel() }, sendStatusWaiting},
		"进程没了": {func(e *env, threadID string, _ func()) {
			_, err := e.st.DB.ExecContext(e.ctx, `UPDATE thread_sends SET state = 'returned', unsure = 1 WHERE thread_id = ?`, threadID)
			require.NoError(e.t, err)
		}, sendStatusUnconfirmed},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, true)
			sp := e.space("Alpha", "")
			chat := e.spaceChat(sp)
			a, b, one := e.workIn(sp, "a").ID, e.workIn(sp, "b").ID, e.workIn(sp, "one").ID
			// call 发一次，第 n 条收下之后出事
			call := func(args, victim string, n int) threads.HostToolResult {
				ctx, cancel := context.WithCancel(e.ctx)
				defer cancel()
				e.c.afterSend = func() {
					if n--; n == 0 {
						tc.lose(e, victim, cancel)
					}
				}
				defer func() { e.c.afterSend = nil }()
				return e.c.HostToolCall(ctx, threads.HostToolCall{ThreadID: chat.ID, Kind: threads.KindSpace, SpaceID: sp.ID, ToolCallID: "t" + victim, Name: ToolSendMessage, Args: json.RawMessage(args)})
			}

			many := manyArgs("go", a, b)
			r := call(many, b, 2)
			_, status, _ := manyResults(t, r)
			assert.Equal(t, map[string]string{a: sendStatusWaiting, b: sendStatusUnconfirmed}, status)
			assert.Contains(t, r.Text, "within 10 minutes never sends it twice")
			assert.Equal(t, map[string]string{a: "ok", b: "ok"}, sendAudits(e.actions()))
			_, status, _ = manyResults(t, e.call(chat, ToolSendMessage, many, true))
			assert.Equal(t, map[string]string{a: sendStatusWaiting, b: tc.retry}, status)
			for _, id := range []string{a, b} {
				assert.Equal(t, []string{"go"}, e.got(id, chat.ID))
			}

			res := details(t, call(`{"threadId":"`+one+`","message":"go"}`, one, 1))
			assert.Equal(t, sendStatusUnconfirmed, res["status"], "单发也一样")
			assert.Contains(t, res["note"], "read the thread first")
			assert.Equal(t, []string{"go"}, e.got(one, chat.ID))
		})
	}
}

// takeN 放不下时说得出最早何时放得下。
func TestLimiterTakeN(t *testing.T) {
	l, now := newLimiter(), time.Unix(1000, 0)
	rules := []rule{{5, time.Minute}}
	for i := range 4 {
		ok, _, _ := l.takeN("k", now.Add(time.Duration(i)*time.Second), 1, rules)
		require.True(t, ok)
	}
	at := now.Add(4 * time.Second)
	ok, left, retry := l.takeN("k", at, 3, rules)
	assert.False(t, ok)
	assert.Equal(t, 1, left)
	assert.Equal(t, now.Add(time.Minute+time.Second), retry, "前两次滑出窗口之后")
	ok, _, _ = l.takeN("k", retry.Add(-time.Millisecond), 3, rules)
	assert.False(t, ok)
	ok, left, _ = l.takeN("k", retry, 3, rules)
	assert.True(t, ok)
	assert.Zero(t, left)
}
