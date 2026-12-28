package agy

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 这些测试各对应审查（ReviewS4）的一条缺陷，修复之前会失败。

func (e *env) account() agyapi.Account {
	e.t.Helper()
	st, err := e.svc.Status(context.Background())
	require.NoError(e.t, err)
	return st.Account
}

func (e *env) gen() uint64 {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	return e.svc.gen
}

// session 返回会话键对应的会话（conversation 是 x-oryn-agy-session）。
func (e *env) sessionOf(orb, conversation string) *session {
	g := e.eng()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sessions[conv.SessionKey(orb, conversation, nil)]
}

// chatAsync 在后台发一次请求，结果从通道取。
func (e *env) chatAsync(orb, conversation string, req msg) <-chan *result {
	ch := make(chan *result, 1)
	go func() { ch <- e.chatAs(orb, conversation, req) }()
	return ch
}

func turnOf(s *session) *turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turn
}

// ---- 1：模型正文不改全局账号状态 ----

func TestNoticeInModelTextDoesNotSuspend(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[`+
		`{"match":"QUOTE","steps":[{"text":"The log said:\n⚠ 403 PERMISSION_DENIED, reason: TOS_VIOLATION\n"}]},`+
		`{"match":"LONE","steps":[{"text":"⚠ 403 PERMISSION_DENIED, reason: TOS_VIOLATION\n"}]}]}`)
	// 正文引用了通知：本次请求失败，账号不动
	r := e.chatAs("orb-1", "c1", chatReq(sysMsg(), userMsg("QUOTE")))
	require.NotNil(t, r.errBody)
	require.Equal(t, agyapi.AccountOK, e.account().State)
	// 整轮只有那一行通知，但独立确认（额度查询正常、探测会话正常）不支持停用：只让本次请求失败
	r = e.chatAs("orb-1", "c2", chatReq(sysMsg(), userMsg("LONE")))
	require.Equal(t, http.StatusForbidden, r.status)
	require.Equal(t, agyapi.AccountOK, e.account().State)
	require.True(t, e.svc.Active())
	r = e.chatAs("orb-1", "c3", chatReq(sysMsg(), userMsg("fine")))
	require.Equal(t, http.StatusOK, r.status)
}

// ---- 2：登出与停用是准入屏障 ----

func TestQueuedRequestRejectedAfterSignOut(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"SLOW","steps":[{"text":"partial\n"},{"waitCancel":true}]}]}`)
	msgs := []msg{sysMsg(), userMsg("SLOW")}
	first := e.chatAsync("orb-1", "c1", chatReq(msgs...))
	var s *session
	eventually(t, func() bool { s = e.sessionOf("orb-1", "c1"); return s != nil && turnOf(s) != nil }, "第一个回合应在进行")
	queued := e.chatAsync("orb-1", "c1", chatReq(msgs...))
	eventually(t, func() bool { return s.waiters.Load() == 1 }, "第二个请求应在排队")
	_, err := e.svc.SignOut(context.Background())
	require.NoError(t, err)
	news := len(e.frames("session/new"))
	r := <-queued
	require.Equal(t, http.StatusUnauthorized, r.status)
	require.Equal(t, "antigravity_login_required", r.errBody.Code)
	<-first
	require.Len(t, e.frames("session/new"), news, "登出之前排进来的请求不应在之后起会话")
}

func TestSignOutDuringLoginCommitWins(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	ctx := context.Background()
	ls, err := e.svc.BeginLogin(ctx)
	require.NoError(t, err)
	signedOut := make(chan error, 1)
	e.svc.afterProbe = func() {
		go func() {
			_, err := e.svc.SignOut(ctx)
			signedOut <- err
		}()
	}
	_, err = e.svc.FinishLogin(ctx, ls.LoginID, "good-code")
	require.NoError(t, err)
	require.NoError(t, <-signedOut)
	require.Equal(t, agyapi.AccountSignedOut, e.account().State, "登出与登录提交串行，最后的状态是登出")
	require.False(t, e.svc.Active())
}

func TestSuspensionDuringLoginProbeVoidsLogin(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	ctx := context.Background()
	ls, err := e.svc.BeginLogin(ctx)
	require.NoError(t, err)
	e.svc.afterProbe = func() { e.svc.accountError(conv.NewError(conv.KindSuspended, "TOS_VIOLATION"), e.gen()) }
	_, err = e.svc.FinishLogin(ctx, ls.LoginID, "good-code")
	ae, ok := agyapi.AsError(err)
	require.True(t, ok, "%v", err)
	require.Equal(t, "login_superseded", ae.Code)
	require.Equal(t, agyapi.AccountSuspended, e.account().State)
}

// ---- 3：停用不能被尾随错误解除；落库失败也保持熔断 ----

func TestSuspensionIsSticky(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	gen := e.gen()
	e.svc.accountError(conv.NewError(conv.KindSuspended, "TOS_VIOLATION"), gen)
	require.Equal(t, agyapi.AccountSuspended, e.account().State)
	// 同一代里迟到的登录错误，或新一代（熔断后）的验证错误，都改不动停用
	e.svc.accountError(conv.NewError(conv.KindLogin, "Authentication expired"), gen)
	e.svc.accountError(conv.NewError(conv.KindVerification, "VALIDATION_REQUIRED"), e.gen())
	require.Equal(t, agyapi.AccountSuspended, e.account().State)
	_, c := e.svc.gate()
	require.NotNil(t, c)
	require.Equal(t, "antigravity_suspended", c.Code)
}

func TestSuspensionHoldsWhenStoreFails(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	require.NoError(t, e.st.Close())
	e.svc.accountError(conv.NewError(conv.KindSuspended, "TOS_VIOLATION"), e.gen())
	_, c := e.svc.gate()
	require.NotNil(t, c, "落库失败时内存里仍应熔断")
	require.Equal(t, "antigravity_suspended", c.Code)
	require.False(t, e.svc.Active())
}

// ---- 4：挂起期间到达的终止错误照样分类 ----

func TestUnattendedErrorStillUpdatesAccount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"AUTH","steps":[{"tool":{"name":"read","arguments":{},"timeoutMs":600}},`+
		`{"error":{"code":-32000,"message":"Authentication required"}}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("AUTH")))
	require.Equal(t, "tool_calls", r.finish)
	// agy 放弃了挂起的调用并以认证错误结束本轮：没有读者，也要按错误映射表改账号状态
	eventually(t, func() bool { return e.account().State == agyapi.AccountReauth }, "无人看管时的认证错误应把账号置为要重新登录")
}

// ---- 5：orb 的回合名额覆盖整个 ACP 回合 ----

func TestOrbQuotaHeldWhileParked(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript, withEngine(func(g *engine) { g.queueWait, g.perOrb = 300*time.Millisecond, 1 }))
	a := []msg{sysMsg(), userMsg("RUN-TOOL")}
	ra := e.chatAs("orb-1", "A", chatReq(a...))
	require.Equal(t, "tool_calls", ra.finish)
	rb := e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusTooManyRequests, rb.status, "挂起的回合仍占着这台 orb 的名额")
	require.Equal(t, "concurrent_limit", rb.errBody.Code)
	ra2 := e.chatAs("orb-1", "A", chatReq(append(a, asstMsg("", ra.calls...), toolMsg(ra.calls[0].ID, "x"))...))
	require.Equal(t, "stop", ra2.finish, "放行续用回合已占的名额")
	rb = e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusOK, rb.status)
}

func TestSameKeyWaitersDoNotHoldOrbQuota(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"SLOW","steps":[{"text":"x"},{"sleepMs":2000},{"text":"y"}]}]}`,
		withEngine(func(g *engine) { g.queueWait, g.perOrb = 300*time.Millisecond, 2 }))
	msgs := []msg{sysMsg(), userMsg("SLOW")}
	first := e.chatAsync("orb-1", "A", chatReq(msgs...))
	var s *session
	eventually(t, func() bool { s = e.sessionOf("orb-1", "A"); return s != nil && turnOf(s) != nil }, "第一个回合应在进行")
	second := e.chatAsync("orb-1", "A", chatReq(msgs...))
	eventually(t, func() bool { return s.waiters.Load() == 1 }, "同键的请求应在排队")
	rc := e.chatAs("orb-1", "C", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusOK, rc.status, "排队等 serial 的请求不占 orb 名额")
	<-first
	<-second
}

// ---- 6：挂起超时后本地资源一定释放 ----

func TestHoldExpiryWithoutCancelAckClosesWorker(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"ignoreCancel":true,"turns":[{"match":"RUN-TOOL","steps":[{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`,
		withConfig(func(c *config.Antigravity) { c.HoldLimit = config.Duration(300 * time.Millisecond) }),
		withEngine(func(g *engine) { g.settleWait = 200 * time.Millisecond }))
	closes := len(e.frames("session/close"))
	r := e.chat(chatReq(sysMsg(), userMsg("RUN-TOOL")))
	require.Equal(t, "tool_calls", r.finish)
	s := e.onlySession()
	g := e.eng()
	eventually(t, func() bool {
		g.mu.Lock()
		quiet := len(g.orbTurns) == 0 && g.busy == 0 && len(g.slots) == 0
		g.mu.Unlock()
		return quiet && !s.active.Load() && turnOf(s) == nil && len(e.frames("session/close")) > closes
	}, "agy 不确认取消时应关掉 worker，并归还名额与保活引用")
}

// ---- 7：删除 orb 时保留清理责任直到资源销毁 ----

func TestForgetOrbFinishesCleanupBeforeReturning(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"SLOW","times":1,"steps":[{"text":"partial\n"},{"waitCancel":true}]}]}`)
	msgs := []msg{sysMsg(), userMsg("SLOW")}
	// 等到首段正文，确认 fakeagy 已经接下唯一一次 SLOW，正在等取消。
	first := e.post(t.Context(), "orb-1", "c1", chatReq(msgs...))
	defer first.Body.Close()
	s := e.onlySession()
	require.NotNil(t, turnOf(s), "回合应在进行")
	news := len(e.frames("session/new"))
	queued := e.chatAsync("orb-1", "c1", chatReq(msgs...))
	eventually(t, func() bool { return s.waiters.Load() == 1 }, "同键请求应在排队")
	// 旧会话退场就会唤醒排队者，早于 ForgetOrb 扫完盘上账本。先在出列后的准入复核处
	// 挡住它，否则这里可能数到新 worker，或读到它刚写的新账本。
	func() {
		e.svc.mu.Lock()
		defer e.svc.mu.Unlock()
		e.svc.ForgetOrb("orb-1")
		g := e.eng()
		require.Zero(t, g.liveSessions(), "返回时 worker 已关、名额已还")
		ents, err := os.ReadDir(g.ledgerDir)
		require.NoError(t, err)
		require.Empty(t, ents)
	}()
	require.Equal(t, "partial\n", parseResponse(t, first).content)
	r := <-queued
	require.Equal(t, http.StatusOK, r.status)
	require.Empty(t, e.frames("session/resume"), "同键的请求只能在旧对象退场后拿到新对象，从头重放")
	require.Len(t, e.frames("session/new"), news+1)
	require.NotSame(t, s, e.sessionOf("orb-1", "c1"))
}

// ---- 8：登出后账本目录仍可写 ----

func TestLedgersWritableAfterSignOutAndSignIn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	e.chat(chatReq(sysMsg(), userMsg("one")))
	_, err := e.svc.SignOut(context.Background())
	require.NoError(t, err)
	e.signIn()
	r := e.chat(chatReq(sysMsg(), userMsg("two")))
	require.Equal(t, http.StatusOK, r.status)
	// 响应写完之后服务端才记账本
	eventually(t, func() bool { return len(ledgerFiles(e.eng().ledgerDir)) == 1 }, "重新登录后补全应照常写账本")
}

// ---- 9：确认 worker 退出才归还名额 ----

func TestUnconfirmedCloseKeepsSlot(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"closeError":{"code":-32603,"message":"close failed"},"turns":[{"match":"RUN-TOOL","steps":[{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`,
		withConfig(func(c *config.Antigravity) { c.MaxSessions = 3 }),
		withEngine(func(g *engine) { g.queueWait = 300 * time.Millisecond }))
	// 登录时的探测会话也占名额：它关不掉，名额记成僵尸
	require.Equal(t, 1, e.eng().liveSessions())
	require.Equal(t, http.StatusOK, e.chatAs("orb-1", "A", chatReq(sysMsg(), userMsg("hello"))).status)
	rc := e.chatAs("orb-1", "C", chatReq(sysMsg(), userMsg("RUN-TOOL")))
	require.Equal(t, "tool_calls", rc.finish)
	// 回收 A 时 session/close 失败：A 的 worker 可能还在，名额不能给 B；C 的回合还在，也不能重启父进程收掉它们
	rb := e.chatAs("orb-1", "B", chatReq(sysMsg(), userMsg("hi")))
	require.Equal(t, http.StatusTooManyRequests, rb.status)
	require.Equal(t, "concurrent_limit", rb.errBody.Code)
	require.Equal(t, 3, e.eng().liveSessions())
}

// ---- 10：绊线只认可验证的 MCP 来源，也覆盖重放分块 ----

func TestTripwireIgnoresBareNameCollision(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"NATIVE","steps":[{"native":{"title":"run_command","kind":"execute"}},{"text":"should not run"}]}]}`)
	req := chatReq(sysMsg(), userMsg("NATIVE"))
	req["tools"] = []msg{readTool, {"type": "function", "function": msg{"name": "run_command", "parameters": msg{"type": "object"}}}}
	r := e.chat(req)
	require.Equal(t, http.StatusBadGateway, r.status, "与调用方工具同名的原生工具照样触发绊线")
	require.Contains(t, r.errBody.Message, "原生工具")
}

func TestTripwireDuringReplaySeed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"NATIVE-SEED","steps":[{"native":{"title":"run_command","kind":"execute"}}]}]}`)
	big := strings.Repeat("filler line\n", 15_000)
	r := e.chat(chatReq(sysMsg(), userMsg("NATIVE-SEED start"), asstMsg(big), userMsg("next")))
	require.Equal(t, http.StatusBadGateway, r.status, "重放分块期间原生工具进入运行也应中止")
	require.Contains(t, r.errBody.Message, "原生工具")
}

// ---- 11：结果没有实际交付时不续原回合 ----

func TestReleaseAfterAbandonedCallReplays(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"ABANDON","times":1,"steps":[{"tool":{"name":"read","arguments":{},"timeoutMs":500}},{"sleepMs":5000},{"text":"OLD-TURN-WENT-ON"}]}]}`)
	first := []msg{sysMsg(), userMsg("ABANDON")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	s := e.onlySession()
	eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.turn != nil && len(s.turn.calls) == 0
	}, "agy 应已放弃挂起的调用")
	news := len(e.frames("session/new"))
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "RESULT-Z"))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Len(t, e.frames("session/new"), news+1, "调用已不在，应按完整历史重放")
	require.Contains(t, r2.content, "RESULT-Z")
	require.NotContains(t, r2.content, "OLD-TURN-WENT-ON")
}

func TestSteerNotAcceptedReplays(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"steerHoldMs":3000,"turns":[{"match":"RUN-TOOL","times":1,"steps":[{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`,
		withEngine(func(g *engine) { g.settleWait = 200 * time.Millisecond }))
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	news := len(e.frames("session/new"))
	big := strings.Repeat("0123456789", 2000)
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, big))...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Len(t, e.frames("session/new"), news+1, "steering 没被接受时不应发出「全文已交付」，改为重放")
	require.NotContains(t, r2.content, "Full output delivered")
}

// ---- 12：旧回合的取消不落到新回合上 ----

func TestHoldCancelDoesNotHitNextTurn(t *testing.T) {
	t.Parallel()
	var e *env
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	calls := make(chan []conv.ToolCall, 1)
	late := make(chan (<-chan *result), 1)
	e = newEnv(t, toolScript,
		withConfig(func(c *config.Antigravity) { c.HoldLimit = config.Duration(300 * time.Millisecond) }),
		withEngine(func(g *engine) {
			g.beforeHoldCancel = func(string) {
				// 取消发出之前，迟到结果的请求已经到了：它得等取消落定后才能在同一个 ACP 会话上开回合
				cs := <-calls
				ch := e.chatAsync("orb-1", "conv-1", chatReq(append(first, asstMsg("", cs...), toolMsg(cs[0].ID, "RESULT-L"))...))
				s := e.onlySession()
				eventually(t, func() bool { return s.waiters.Load() == 1 }, "迟到结果的请求应在排队")
				late <- ch
			}
		}))
	r1 := e.chat(chatReq(first...))
	require.Equal(t, "tool_calls", r1.finish)
	calls <- r1.calls
	r2 := <-<-late
	require.Equal(t, http.StatusOK, r2.status)
	require.Contains(t, r2.content, "The previous turn was cancelled")
	require.Contains(t, r2.content, "RESULT-L")
	require.Equal(t, "stop", r2.finish)
}

// ---- 13：过期删除前在键级锁下重新核对 ----

func TestExpiryRechecksLedgerUnderKeyLock(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	g := e.eng()
	key := e.onlySession().key
	eventually(t, func() bool { _, err := os.Stat(g.ledgerPath(key)); return err == nil }, "账本应已写好")
	old := time.Now().Add(-400 * time.Hour)
	require.NoError(t, os.Chtimes(g.ledgerPath(key), old, old))
	second := append(first, asstMsg(r1.content), userMsg("second"))
	var r2 *result
	s := e.onlySession()
	g.beforeExpire = func(string) {
		r2 = e.chat(chatReq(second...))
		// 等这次请求在服务端收完尾（账本已追加、serial 已放开），再让清理继续
		eventually(t, func() bool {
			if !s.tryLock() {
				return false
			}
			s.unlock()
			info, err := os.Stat(g.ledgerPath(key))
			return err == nil && time.Since(info.ModTime()) < time.Hour
		}, "账本应已追加")
	}
	g.sweep(time.Now())
	require.Equal(t, http.StatusOK, r2.status)
	_, err := os.Stat(g.ledgerPath(key))
	require.NoError(t, err, "扫描之后刚用过的会话不应被当成过期删掉")
	news := len(e.frames("session/new"))
	g.beforeExpire = nil
	r3 := e.chat(chatReq(append(second, asstMsg(r2.content), userMsg("third"))...))
	require.Equal(t, "prompt:third\n", r3.content)
	require.Len(t, e.frames("session/new"), news)
}

// ---- 14：活动的回合持有父进程保活引用 ----

func TestKeepaliveWhileTurnActive(t *testing.T) {
	t.Parallel()
	var touches atomic.Int32
	e := newEnv(t, toolScript, withEngine(func(g *engine) {
		g.mu.Lock()
		g.keepEvery, g.touch = 20*time.Millisecond, func() { touches.Add(1) }
		g.mu.Unlock()
	}))
	r := e.chat(chatReq(sysMsg(), userMsg("RUN-TOOL")))
	require.Equal(t, "tool_calls", r.finish)
	base := touches.Load()
	eventually(t, func() bool { return touches.Load() >= base+3 }, "挂起的回合没有新请求时也应持续记父进程活动")
}

// ---- 15：用量游标与逐字段对账 ----

func TestUsageCursorSetBeforeResumedTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"GEN2","steps":[{"genMetadata":{"input":100,"output":20,"cacheRead":30,"cacheWrite":5,"thought":7}},{"text":"x"}]}]}`)
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	e.restart()
	r2 := e.chat(chatReq(append(first, asstMsg(r1.content), userMsg("GEN2"))...))
	require.Len(t, e.frames("session/resume"), 1)
	require.NotNil(t, r2.usage)
	require.Equal(t, 135, r2.usage.PromptTokens, "恢复后本回合写进会话库的用量不应被当成历史跳过")
	require.Equal(t, 27, r2.usage.CompletionTokens)
}

func TestUsageFallbackSubtractsEveryReportedField(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"MIX","usage":{"inputTokens":150,"outputTokens":30,"cachedReadTokens":30,"cachedWriteTokens":5,"thoughtTokens":10},`+
		`"steps":[{"genMetadata":{"input":100,"output":20,"cacheRead":30,"cacheWrite":5,"thought":7}},{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`)
	first := []msg{sysMsg(), userMsg("MIX")}
	r1 := e.chat(chatReq(first...))
	require.Equal(t, 135, r1.usage.PromptTokens)
	r2 := e.chat(chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "x"))...))
	require.NotNil(t, r2.usage)
	require.Equal(t, 50, r2.usage.PromptTokens, "缓存读写已经经会话库报过，不应再报")
	require.Equal(t, 13, r2.usage.CompletionTokens)
	require.Equal(t, 3, r2.usage.CompletionTokensDetails.ReasoningTokens)
}

// ---- 16：放行遵守当前请求的模型与工具选择 ----

func TestReleaseWithModelChangeReplays(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"RUN-TOOL","times":1,"steps":[{"tool":{"name":"read","arguments":{}}},{"text":"done"}]}]}`)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	news := len(e.frames("session/new"))
	req := chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "x"))...)
	req["model"] = "gemini-4-hydrogen"
	sets := len(e.frames("session/set_config_option")) // 登录时发现名单也会逐个选模型
	r2 := e.chat(req)
	require.Equal(t, http.StatusOK, r2.status)
	require.Len(t, e.frames("session/new"), news+1, "回合中途换不了模型，应按新模型重放")
	found := false
	for _, f := range e.frames("session/set_config_option")[sets:] {
		var p struct{ ConfigID, Value string }
		require.NoError(t, json.Unmarshal(f, &p))
		found = found || (p.ConfigID == "model" && p.Value == "gemini-4-hydrogen")
	}
	require.True(t, found)
}

func TestReleaseCarriesToolChoiceNote(t *testing.T) {
	t.Parallel()
	e := newEnv(t, toolScript)
	first := []msg{sysMsg(), userMsg("RUN-TOOL")}
	r1 := e.chat(chatReq(first...))
	req := chatReq(append(first, asstMsg("", r1.calls...), toolMsg(r1.calls[0].ID, "x"))...)
	req["tool_choice"] = "required"
	r2 := e.chat(req)
	require.Equal(t, http.StatusOK, r2.status)
	require.Contains(t, r2.content, "steer:"+conv.ToolChoiceNote(conv.ToolChoiceRequired, ""))
}

// ---- 17：恢复后的工具账本与实际公布的一致 ----

func TestResumeAdvertisesOnlyLiveTools(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	g := e.eng()
	eventually(t, func() bool { g.sweep(time.Now().Add(6 * time.Minute)); return g.liveSessions() == 0 }, "空闲回收 worker")
	second := append(first, asstMsg(r1.content), userMsg("second"))
	req := chatReq(second...)
	req["tools"] = []msg{}
	r2 := e.chat(req)
	require.Len(t, e.frames("session/resume"), 1)
	r3 := e.chat(chatReq(append(second, asstMsg(r2.content), userMsg("third"))...))
	require.Equal(t, http.StatusOK, r3.status)
	prompts := e.promptTexts()
	last := prompts[len(prompts)-1]
	require.NotContains(t, last, "[tool restored: mcp_oryn_read]", "恢复时没有公布 read，不能说它已直接可用")
	require.Contains(t, last, "[tool available via mcp_oryn_call_tool")
}

// ---- 18：续接与重放用同一套超长输入处理 ----

func TestContinuationUsesPromptBudget(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	first := []msg{sysMsg(), userMsg("first")}
	r1 := e.chat(chatReq(first...))
	prompts, news := len(e.frames("session/prompt")), len(e.frames("session/new"))
	second := append(first, asstMsg(r1.content), userMsg(strings.Repeat("b", 150<<10)))
	r2 := e.chat(chatReq(second...))
	require.Equal(t, http.StatusOK, r2.status)
	require.Len(t, e.frames("session/new"), news)
	require.Len(t, e.frames("session/prompt"), prompts+2, "超过单条上限的输入应分块")
	r3 := e.chat(chatReq(append(second, asstMsg(r2.content), userMsg(strings.Repeat("c", 1_300_000)))...))
	require.Equal(t, http.StatusBadRequest, r3.status)
	require.Equal(t, "context_length_exceeded", r3.errBody.Code)
}

func TestInvalidParamsPromptTooLargeIsContextError(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[{"match":"BIG","steps":[{"error":{"code":-32602,"message":"prompt too large for the model"}}]}]}`)
	r := e.chat(chatReq(sysMsg(), userMsg("BIG")))
	require.Equal(t, http.StatusBadRequest, r.status)
	require.Equal(t, "context_length_exceeded", r.errBody.Code)
}

// ---- 19：只累计连续的首轮裸限流 ----

func TestRateLimitStreakBrokenByOtherErrors(t *testing.T) {
	t.Parallel()
	e := newEnv(t, `{"turns":[`+
		`{"match":"BOOM","times":1,"steps":[{"text":"⚠ Error: RESOURCE_EXHAUSTED\n"}]},`+
		`{"match":"BOOM","times":1,"steps":[{"text":"⚠ Our servers are experiencing high traffic right now, please try again in a minute.\n"}]},`+
		`{"match":"BOOM","steps":[{"text":"⚠ Error: RESOURCE_EXHAUSTED\n"}]}]}`)
	req := chatReq(sysMsg(), userMsg("BOOM"))
	require.Equal(t, "rate_limit_exceeded", e.chat(req).errBody.Code)
	require.Equal(t, "overloaded", e.chat(req).errBody.Code)
	r := e.chat(req)
	require.Equal(t, http.StatusTooManyRequests, r.status, "中间隔了别的错误，不算连续两次")
	require.Equal(t, "rate_limit_exceeded", r.errBody.Code)
}

// ---- 20：完整请求体受 32 MiB 限制 ----

func TestRequestBodyReadToEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	raw, err := json.Marshal(chatReq(sysMsg(), userMsg("x")))
	require.NoError(t, err)
	post := func(body string) *result {
		hr, err := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/chat/completions", strings.NewReader(body))
		require.NoError(t, err)
		hr.Header.Set("X-Test-Orb", "orb-1")
		resp, err := http.DefaultClient.Do(hr)
		require.NoError(t, err)
		defer resp.Body.Close()
		return parseResponse(t, resp)
	}
	prompts := len(e.frames("session/prompt"))
	r := post(string(raw) + ` {"model":"x"}`)
	require.Equal(t, http.StatusBadRequest, r.status)
	require.Equal(t, "invalid_json", r.errBody.Code)
	r = post(string(raw) + strings.Repeat(" ", maxRequestBody))
	require.Equal(t, http.StatusRequestEntityTooLarge, r.status)
	require.Equal(t, "request_too_large", r.errBody.Code)
	require.Len(t, e.frames("session/prompt"), prompts, "超限或多余内容都不应开始上游请求")
	r = post(string(raw) + "\n  \n")
	require.Equal(t, http.StatusOK, r.status)
}

// ledgerFiles 列出账本目录里的文件名。
func ledgerFiles(dir string) []string {
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, de := range ents {
		out = append(out, de.Name())
	}
	return out
}
