package crosscheck

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

type fakeNotes struct {
	mu  sync.Mutex
	got []string
}

func (f *fakeNotes) add(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, s)
}
func (f *fakeNotes) ReviewDone(string) { f.add("done") }
func (f *fakeNotes) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

// say 往对话里加一条消息。
func (e *env) say(role, text, stop string) {
	e.t.Helper()
	e.seq++
	msg := map[string]any{"role": role, "content": text}
	if role == "assistant" {
		msg["stopReason"], msg["provider"], msg["model"] = stop, "anthropic", "claude-opus-5-6"
		msg["content"] = []map[string]string{{"type": "text", "text": text}}
	}
	b, _ := json.Marshal(map[string]any{"message": msg})
	p := db.UpsertEntryParams{ThreadID: e.thread, File: "a.jsonl", EntryID: fmt.Sprintf("m%d", e.seq), Type: "message", Payload: b}
	if e.seq > 1 {
		p.ParentID = new(fmt.Sprintf("m%d", e.seq-1))
	}
	_, err := e.st.Q.UpsertEntry(e.ctx, p)
	require.NoError(e.t, err)
	e.leaf(p.EntryID)
	e.s.EntriesAppended(e.thread)
}

func (e *env) leaf(id string) {
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET leaf_entry_id = ? WHERE id = ?`, id, e.thread)
	require.NoError(e.t, err)
}

// 每一段记下当时是谁做的：之后换了 role，历史不跟着变。
func TestReviewStepsKeepWhoDidThem(t *testing.T) {
	e := newEnv(t)
	as := func(role string) {
		_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET model_role = ? WHERE id = ?`, role, e.thread)
		require.NoError(t, err)
	}
	as("default")
	e.turnOn()
	e.turn("加个导出", "stop")
	e.verdict(1, changesBody)
	msg := e.sentBack(1)
	as("smol")
	e.turn(msg, "stop")
	e.verdict(2, passBody)
	d := e.review(ReviewPassed, "")
	assert.Equal(t, "default", *d.Steps[0].Role)
	assert.Equal(t, "slow", *d.Steps[1].Check.Role)
	assert.Equal(t, "smol", *d.Steps[2].Role)
}

func (e *env) state(st string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{ID: e.thread, State: st, StateChangedAt: time.Now().UnixMilli()}))
	e.s.StateChanged(threads.StateEvent{ThreadID: e.thread, State: st})
}

// turn 是主人（或退回去的话）带起的一轮：说一句、做、答完停下。
func (e *env) turn(ask, stop string) {
	e.t.Helper()
	e.state(threads.StateWorking)
	e.say("user", ask, "")
	e.say("assistant", "做好了", stop)
	e.state(threads.StateIdle)
}

func (e *env) turnOn() {
	e.t.Helper()
	_, err := e.s.SetReview(e.ctx, e.thread, apigen.ThreadReviewSettings{Enabled: true, Role: new("slow")})
	require.NoError(e.t, err)
}

func (e *env) act(a apigen.ThreadReviewActionRequestAction, text string) error {
	in := apigen.ThreadReviewActionRequest{Action: a}
	if text != "" {
		in.Text = &text
	}
	_, err := e.s.Act(e.ctx, e.thread, in)
	return err
}

func (e *env) review(state, reason string) apigen.ThreadReviewDetail {
	e.t.Helper()
	var d apigen.ThreadReviewDetail
	defer func() {
		if e.t.Failed() && d.Review != nil {
			e.t.Logf("停在 %+v，%v", *d.Review, kinds(d))
		}
	}()
	e.until("审查到 "+state, func() bool {
		var err error
		d, err = e.s.Review(e.ctx, e.thread)
		require.NoError(e.t, err)
		return d.Review != nil && string(d.Review.State) == state
	})
	// 状态先入库，提问卡与通知在同一步里随后才有：等这一步走完
	e.s.reviewMu.Lock()
	e.s.reviewMu.Unlock() //nolint:staticcheck // 只为等待
	got := ""
	if d.Review.Reason != nil {
		got = string(*d.Review.Reason)
	}
	require.Equal(e.t, reason, got)
	return d
}

// runningCheck 等第 n 遍检查真正开始，返回它的 ID。
func (e *env) runningCheck(n int) string {
	e.t.Helper()
	var id string
	e.until(fmt.Sprintf("第 %d 遍检查", n), func() bool {
		rows, err := e.st.Q.ListThreadChecks(e.ctx, e.thread)
		require.NoError(e.t, err)
		if len(rows) != n || rows[0].State != StateRunning {
			return false
		}
		id = rows[0].ID
		return true
	})
	return id
}

func (e *env) verdict(n int, body string) {
	e.t.Helper()
	e.reply(e.runningCheck(n), fence(body))
}

// sentBack 等第 n 次退回送出，返回它的正文。
func (e *env) sentBack(n int) string {
	e.t.Helper()
	e.until(fmt.Sprintf("第 %d 次退回", n), func() bool { _, d := e.th.counts(); return d == n })
	e.th.mu.Lock()
	defer e.th.mu.Unlock()
	return e.th.delivered[n-1].Text
}

// cards 是现在挂着的提问卡写的话。
func (e *env) cards() (out []string) {
	e.th.mu.Lock()
	defer e.th.mu.Unlock()
	if n := len(e.th.cards); n > 0 {
		out = e.th.asked[len(e.th.asked)-n:]
	}
	return out
}

// answer 是主人在提问卡上作答：卡先撤下，再交给审查。
func (e *env) answer(resp string) {
	e.t.Helper()
	r, err := e.st.Q.GetThreadReview(e.ctx, e.thread)
	require.NoError(e.t, err)
	require.True(e.t, e.th.WithdrawUI(e.ctx, e.thread, cardID(r)))
	e.s.Answered(e.ctx, e.thread, json.RawMessage(resp))
}

func kinds(d apigen.ThreadReviewDetail) (out []string) {
	for _, s := range d.Steps {
		if s.Check != nil {
			out = append(out, string(s.Check.State))
		} else if s.How != nil {
			out = append(out, string(*s.How))
		} else {
			out = append(out, "…")
		}
	}
	return out
}

func TestReviewSendsBackUntilItPasses(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	assert.True(t, e.s.Holding(e.thread), "做完那一刻不能先说完成")
	e.turn("加个导出", "stop")
	e.review(ReviewChecking, "")
	e.verdict(1, changesBody)
	msg := e.sentBack(1)
	assert.Contains(t, msg, "1. 会丢数据 (a/b.go:12)")
	e.review(ReviewFixing, "")

	e.turn(msg, "stop")
	e.verdict(2, passBody)
	e.th.mu.Lock()
	again := e.th.created[1].Prompt
	e.th.mu.Unlock()
	assert.Contains(t, again, "<found_before>\n1. 会丢数据", "再查时要先看上次的改了没有")
	assert.NotContains(t, again, CheckMessagePrefix, "退回去的话不是主人要的")

	d := e.review(ReviewPassed, "")
	assert.Equal(t, 1, d.Review.Backs)
	assert.Equal(t, []string{"done", "changes", "done", "passed"}, kinds(d))
	assert.Equal(t, []string{"done"}, e.note.all(), "一件事只说一次做完")

	e.turn("再加个导入", "stop") // 下一件事从头算
	d = e.review(ReviewChecking, "")
	assert.Equal(t, 0, d.Review.Backs)
}

// 查的 agent 把密钥写进意见：退回去的话里没有原文。
func TestReviewSendsBackWithoutSecrets(t *testing.T) {
	const key = "wh-live-5up3rS3cretValue"
	e := newEnv(t)
	e.secrets = func(context.Context) (*redact.Redactor, error) {
		return redact.New([]redact.Value{{ID: "PAY_KEY", Secret: key}}), nil
	}
	e.boot()
	e.turnOn()
	e.turn("加个导出", "stop")
	e.verdict(1, strings.ReplaceAll(changesBody, "会丢数据", "日志里有 "+key))
	msg := e.sentBack(1)
	assert.NotContains(t, msg, key)
	assert.Contains(t, msg, "日志里有 [REDACTED:secret]")
}

// 退回两次还不过就停下来问；主人说再改一次，只多一次。
func TestReviewAsksAfterTwoRounds(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	for i := 1; i <= 2; i++ {
		e.verdict(i, changesBody)
		e.turn(e.sentBack(i), "stop")
	}
	e.verdict(3, changesBody)
	e.review(ReviewAsking, "rounds")
	assert.Equal(t, []string{"会丢数据，查了 3 遍还没谈拢"}, e.cards())
	require.Error(t, e.act(apigen.ReviewStop, ""), "没在查，停不了")
	assert.Len(t, e.cards(), 1, "动作没成，卡还在")

	e.answer(`{"answers":[{"id":"review","selectedOptions":[],"customInput":"先别管断电"}]}`)
	msg := e.sentBack(3)
	assert.Contains(t, msg, "先别管断电")
	e.turn(msg, "stop")
	e.verdict(4, changesBody)
	e.th.mu.Lock()
	assert.Contains(t, e.th.created[3].Prompt, "<asked_later>\n先别管断电\n</asked_later>", "主人补的话要交给查的人")
	e.th.mu.Unlock()
	e.review(ReviewAsking, "rounds")
	_, sent := e.th.counts()
	assert.Equal(t, 3, sent)
	assert.Len(t, e.cards(), 1)
	e.answer(`{"answers":[{"id":"review","selectedOptions":["就这样收下"]}]}`)
	e.review(ReviewAccepted, "")
	assert.Empty(t, e.cards())
	assert.Empty(t, e.note.all(), "没过就不说做完")
}

// 没查成绝不能走到「通过」；重查一次过了才算。
func TestReviewFailureAsksAndCanRetry(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	e.until("检查开始", func() bool {
		rows, _ := e.st.Q.ListThreadChecks(e.ctx, e.thread)
		return len(rows) == 1 && rows[0].State == StateRunning
	})
	rows, _ := e.st.Q.ListThreadChecks(e.ctx, e.thread)
	e.s.TurnEnded(threads.TurnEvent{Tag: rows[0].ID, Status: threads.TurnError, Error: "402 You exceeded your current quota"})
	d := e.review(ReviewAsking, "quota")
	assert.Equal(t, 0, d.Review.Backs, "没查成不占退回次数")
	e.answer(`{"answers":[{"id":"review","selectedOptions":["再查一次"]}]}`)
	e.verdict(2, passBody)
	d = e.review(ReviewPassed, "")
	assert.Equal(t, []string{"done", "failed", "passed"}, kinds(d))
}

func TestReviewWhenTheWorkDoesNotFinish(t *testing.T) {
	for name, c := range map[string]struct{ stop, state, reason string }{
		"主人停了": {"aborted", ReviewStopped, ""},
		"断了":   {"error", ReviewAsking, "broke"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.turnOn()
			e.turn("加个导出", c.stop)
			e.review(c.state, c.reason)
			rows, err := e.st.Q.ListThreadChecks(e.ctx, e.thread)
			require.NoError(t, err)
			assert.Empty(t, rows, "没做完的不查")
		})
	}
}

// 正在查的时候主人又说了一句：这一遍作废，做完从头查。
func TestReviewRestartsWhenOwnerSpeaks(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	e.verdict(1, changesBody)
	e.turn(e.sentBack(1), "stop")
	e.review(ReviewChecking, "")
	// checking 还包括准备环境的阶段，此时插话可能让环境启动失败，而不是取消正在跑的检查。
	second := e.runningCheck(2)
	e.turn("表头也要翻译", "stop")
	e.until("作废后重查", func() bool {
		rows, _ := e.st.Q.ListThreadChecks(e.ctx, e.thread)
		return len(rows) == 3 && rows[1].ID == second && rows[1].State == StateCanceled
	})
	e.verdict(3, passBody)
	assert.Equal(t, 0, e.review(ReviewPassed, "").Review.Backs)
}

// 交付只提交已有的改动：交付完不再查一遍，主人跳过的也不重新开始；之后有了新的要求照样查。
func TestReviewDeliveryIsNotNewWork(t *testing.T) {
	const ship = "Deliver the file changes from turn m2 (2 files).\n\nCommit only the files listed below."
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	e.verdict(1, passBody)
	e.review(ReviewPassed, "")
	e.turn(ship, "stop")
	e.turn("表头也要翻译", "stop")
	e.review(ReviewChecking, "")
	require.NoError(t, e.act(apigen.ReviewSkip, ""))
	e.review(ReviewSkipped, "")
	e.turn(ship, "stop")
	require.NoError(t, e.s.step(e.ctx, e.thread))
	e.review(ReviewSkipped, "")
	rows, err := e.st.Q.ListThreadChecks(e.ctx, e.thread)
	require.NoError(t, err)
	assert.Len(t, rows, 2, "两次交付都没有多查")
}

func TestReviewStopSkipAndRewind(t *testing.T) {
	t.Run("停下正在查的", func(t *testing.T) {
		e := newEnv(t)
		e.turnOn()
		e.turn("加个导出", "stop")
		e.review(ReviewChecking, "")
		require.NoError(t, e.act(apigen.ReviewStop, ""))
		e.review(ReviewStopped, "")
		e.until("环境删干净", func() bool { return e.envs() == 0 })
	})
	t.Run("还在做时说不查了", func(t *testing.T) {
		e := newEnv(t)
		e.turnOn()
		e.state(threads.StateWorking)
		e.say("user", "加个导出", "")
		e.review(ReviewWorking, "")
		require.NoError(t, e.act(apigen.ReviewSkip, ""))
		assert.False(t, e.s.Holding(e.thread))
		e.say("assistant", "做好了", "stop")
		e.state(threads.StateIdle)
		e.review(ReviewSkipped, "")
	})
	t.Run("查的时候撤回了对话", func(t *testing.T) {
		e := newEnv(t)
		e.turnOn()
		e.turn("加个导出", "stop")
		e.review(ReviewChecking, "")
		e.leaf("m1")
		e.s.EntriesAppended(e.thread)
		e.review(ReviewStopped, "")
	})
}

// 后台还有子 agent、或消息还排着：停下不等于做完。
func TestReviewWaitsUntilTheThreadRests(t *testing.T) {
	e := newEnv(t)
	e.th.busy = true
	e.turnOn()
	e.turn("加个导出", "stop")
	e.review(ReviewWorking, "")
	time.Sleep(50 * time.Millisecond)
	e.review(ReviewWorking, "")
	e.th.mu.Lock()
	e.th.busy = false
	e.th.mu.Unlock()
	e.s.StateChanged(threads.StateEvent{ThreadID: e.thread})
	e.review(ReviewChecking, "")
}

// 控制面在记下「退回」之后、送出之前重启：接着送，且只送一次。
func TestReviewSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	e.verdict(1, changesBody)
	e.sentBack(1)
	e.stop()
	e.th.delivered = nil
	e.boot()
	msg := e.sentBack(1)
	e.th.mu.Lock()
	assert.Regexp(t, `^review_chk_.*_1$`, e.th.delivered[0].Key, "同一个 Key，送过的不会再收")
	e.th.mu.Unlock()
	assert.True(t, e.s.Holding(e.thread))
	e.turn(msg, "stop")
	e.verdict(2, passBody)
	e.review(ReviewPassed, "")
}

// 用真实的登记和对话记录逐步核对，不让后台轮询跨过等待中的临时状态。
func (e *env) restartReview() {
	e.s = New(e.st, e.th, e.orbs, e.note, nil)
	e.s.limit.settle = 0
	e.s.loadReviews(e.ctx)
}

func (e *env) stepReview() db.ThreadReview {
	e.t.Helper()
	require.NoError(e.t, e.s.step(e.ctx, e.thread))
	r, err := e.st.Q.GetThreadReview(e.ctx, e.thread)
	require.NoError(e.t, err)
	return r
}

func (e *env) waitQuota() {
	e.t.Helper()
	now := time.Now().UnixMilli()
	n, err := e.st.Q.RegisterThreadRecovery(e.ctx, db.RegisterThreadRecoveryParams{
		ThreadID: e.thread, ID: "rec", File: "a.jsonl", EntryID: fmt.Sprintf("m%d", e.seq),
		Phase: "waiting", Reason: "quota", Since: now, DueAt: new(now + 60000),
	})
	require.NoError(e.t, err)
	require.EqualValues(e.t, 1, n)
}

type quotaThreads struct {
	*fakeThreads
	blocked threads.AutoMessage
}

func (f *quotaThreads) Deliver(_ context.Context, _ string, msg threads.AutoMessage, _ func(error)) (func() bool, error) {
	f.blocked = msg
	return nil, &threads.Error{Code: "quota_waiting", Message: "预计明早恢复"}
}

func reviewChanges(t *testing.T) *env {
	t.Helper()
	e := prepareEnv(t)
	e.restartReview()
	e.turnOn()
	e.turn("加个导出", "stop")
	require.Equal(t, ReviewWorking, e.stepReview().State)
	require.Equal(t, ReviewChecking, e.stepReview().State)
	c, err := e.s.latest(e.ctx, e.thread)
	require.NoError(t, err)
	require.NoError(t, e.s.finish(e.ctx, c.ID, db.FinishThreadCheckParams{State: StateChanges, Verdict: changesBody}))
	return e
}

func TestReviewQuotaBlockedBack(t *testing.T) {
	for name, owner := range map[string]bool{"自动恢复后补送": false, "主人接管后不补送": true} {
		t.Run(name, func(t *testing.T) {
			e := reviewChanges(t)
			th := &quotaThreads{fakeThreads: e.th}
			e.s.th = th
			e.waitQuota()
			r := e.stepReview()
			require.NotEmpty(t, th.blocked.Key)
			require.Equal(t, ReviewFixing, r.State)
			require.EqualValues(t, 1, r.Backs)

			e.restartReview()
			e.state(threads.StateError)
			require.Equal(t, r, e.stepReview())
			e.state(threads.StateIdle)
			require.Equal(t, r, e.stepReview())
			require.Empty(t, e.th.delivered)

			require.NoError(t, e.st.Q.ForgetThreadRecovery(e.ctx, e.thread))
			if owner {
				e.turn("我来改完了，请看现在的结果", "stop")
				require.Equal(t, ReviewChecking, e.stepReview().State)
				require.Empty(t, e.th.delivered)
				return
			}
			// 自动 retry 只有答复，没有新的主人消息，也没收到退回。
			e.say("assistant", "恢复成功", "stop")
			require.Equal(t, r, e.stepReview())
			require.Equal(t, r, e.stepReview())
			require.Equal(t, []threads.AutoMessage{th.blocked}, e.th.delivered)
			e.turn(th.blocked.Text, "stop")
			require.Equal(t, ReviewChecking, e.stepReview().State)
		})
	}
}

func TestReviewQuotaAlreadySent(t *testing.T) {
	e := reviewChanges(t)
	require.Equal(t, ReviewFixing, e.stepReview().State)
	require.Len(t, e.th.delivered, 1)
	e.turn(e.th.delivered[0].Text, "error")
	e.waitQuota()
	e.restartReview()
	require.Equal(t, ReviewFixing, e.stepReview().State)
	require.NoError(t, e.st.Q.ForgetThreadRecovery(e.ctx, e.thread))
	e.say("assistant", "改好了", "stop")
	require.Equal(t, ReviewChecking, e.stepReview().State)
	require.Len(t, e.th.delivered, 1)
}

func TestReviewQuotaEnds(t *testing.T) {
	for _, reason := range []string{"signed_out", "timeout", "attempt_limit", "archived", "deleted"} {
		t.Run(reason, func(t *testing.T) {
			e := reviewChanges(t)
			require.Equal(t, ReviewFixing, e.stepReview().State)
			e.waitQuota()
			switch reason {
			case "archived":
				_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET archived_at = 1 WHERE id = ?`, e.thread)
				require.NoError(t, err)
				require.Equal(t, ReviewStopped, e.stepReview().State)
			case "deleted":
				require.NoError(t, e.th.Delete(e.ctx, e.thread))
				require.NoError(t, e.s.step(e.ctx, e.thread))
				require.False(t, e.s.Holding(e.thread))
			default:
				n, err := e.st.Q.StopThreadRecovery(e.ctx, db.StopThreadRecoveryParams{ThreadID: e.thread, ID: "rec", Revision: 1, Reason: reason})
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
				r := e.stepReview()
				require.Equal(t, ReviewAsking, r.State)
				require.Equal(t, "broke", r.Reason)
				require.Equal(t, reason, r.Detail)
			}
			require.Len(t, e.th.delivered, 1)
		})
	}
}

func TestReviewQuotaWaitsDuringWork(t *testing.T) {
	e := prepareEnv(t)
	e.restartReview()
	e.turnOn()
	e.turn("加个导出", "error")
	e.waitQuota()
	require.Equal(t, ReviewWorking, e.stepReview().State)
	require.Equal(t, ReviewWorking, e.stepReview().State)
	require.NoError(t, e.st.Q.ForgetThreadRecovery(e.ctx, e.thread))
	e.say("assistant", "做好了", "stop")
	require.Equal(t, ReviewChecking, e.stepReview().State)
}

// 角色背后就是做的那个模型（含别名）：不开环境，直接告诉主人。
func TestReviewSameModelDoesNotStart(t *testing.T) {
	e := newEnv(t)
	e.stop()
	e.boot()
	e.s.roles = func() []agentcfg.KnownRole {
		return []agentcfg.KnownRole{{Role: "slow", Selector: "@default:high"}, {Role: "default", Selector: "anthropic/claude-opus-5-6:high"}}
	}
	e.turnOn()
	e.turn("加个导出", "stop")
	d := e.review(ReviewAsking, "same")
	assert.Equal(t, "default", *d.Review.RoleAlias, "没有自己头像的别名显示它指向的那个")
	e.orbs.set(func() { assert.Empty(t, e.orbs.created) })
}

// 等主人定的时候重启：卡要重新挂出来。关掉卡等于收下。
func TestReviewCardSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	e.turnOn()
	e.turn("加个导出", "stop")
	e.until("检查开始", func() bool {
		rows, _ := e.st.Q.ListThreadChecks(e.ctx, e.thread)
		return len(rows) > 0 && rows[0].State == StateRunning
	})
	rows, _ := e.st.Q.ListThreadChecks(e.ctx, e.thread)
	e.s.TurnEnded(threads.TurnEvent{Tag: rows[0].ID, Status: threads.TurnError, Error: "boom"})
	e.review(ReviewAsking, "agent")
	e.stop()
	e.th.mu.Lock()
	clear(e.th.cards)
	e.th.mu.Unlock()
	e.boot()
	e.until("卡又挂出来", func() bool { return len(e.cards()) == 1 })
	e.answer(`{"cancelled":true}`)
	e.review(ReviewSkipped, "")
}
