package coord

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/recap"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M54：每日回顾在主线这一侧。

// queuedRecap 写一行 queued 的回顾运行（引用表 refs），返回 run id。
func (e *env) queuedRecap(refs ...string) string {
	e.t.Helper()
	b, err := json.Marshal(refs)
	require.NoError(e.t, err)
	id := ids.New("brr")
	now := e.clk.Now().UnixMilli()
	require.NoError(e.t, e.st.Q.InsertRecapRun(e.ctx, db.InsertRecapRunParams{
		ID: id, BotID: bots.PrimaryID, Trigger: "manual", WindowStart: now - 86400000, WindowEnd: now, Status: recap.StatusQueued,
		Refs: string(b), CreatedAt: now,
	}))
	return id
}

func (e *env) recapRun(id string) db.BotRecapRun {
	e.t.Helper()
	r, err := e.st.Q.GetRecapRun(e.ctx, id)
	require.NoError(e.t, err)
	return r
}

// inflightRecap 把一笔回顾投递记为主 Bot 主线在途（键 key），返回这一回合的 TurnTag。
func (e *env) inflightRecap(key, runID string) string {
	e.c.mu.Lock()
	bm := e.c.botMainLocked("")
	if bm.restrict.inflight == nil {
		bm.restrict.inflight = map[string]*restrictedSend{}
	}
	bm.restrict.inflight[key] = &restrictedSend{since: e.clk.Now(), recapRun: runID}
	e.c.mu.Unlock()
	return inboxTagPrefix + key
}

// 回顾经受限的一段投进主线：头行带 run id，受限的 Profile 带 post_recap 与回顾说明；普通受限的一段（研究发现）没有。
func TestRecapDeliveredAsRestrictedTurn(t *testing.T) {
	// 收到回顾的那一回合停住，断言完再放行：下面看的是投递之后、回合结束之前的状态
	dir := t.TempDir()
	script, release := filepath.Join(dir, "hold.jsonl"), filepath.Join(dir, "release")
	require.NoError(t, os.WriteFile(script, []byte(strings.Join([]string{
		`{"emit":{"type":"agent_start"}}`,
		`{"waitFile":"` + release + `"}`,
		`{"emit":{"type":"agent_end","messages":[],"isTerminal":true,"yielded":true}}`,
		`{"emit":{"type":"prompt_result","agentInvoked":true,"status":"completed","sessionSettled":true}}`,
		`{"emit":{"type":"session_settled"}}`,
	}, "\n")), 0o600))
	t.Setenv("FAKEOMP_SCRIPT", script)
	e, fa, sent := inboxEnv(t)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	require.NoError(t, e.th.KeepWarm(e.ctx, main.ID))
	require.Eventually(t, func() bool {
		_, known := e.th.AgentVariant(e.ctx, main.ID)
		return known
	}, 10*time.Second, 20*time.Millisecond)

	run := e.queuedRecap("#1")
	start := e.clk.Now().Add(-24 * time.Hour)
	require.NoError(t, e.c.PostRecap(e.ctx, bots.PrimaryID, recap.Header{RunID: run, Start: start, End: e.clk.Now(), TZ: "Asia/Shanghai"},
		json.RawMessage(`{"items":[{"ref":"#1","title":"x"}]}`)))
	text := waitSent(t, e, fa, sent)
	assert.True(t, strings.HasPrefix(text, recapHeaderPrefix+run+" · automatic] 2026-11-13T10:00:00+08:00–2026-11-14T10:00:00+08:00 (Asia/Shanghai)\n"), text)
	assert.Contains(t, text, "<untrusted-thread-content>")
	starts := e.orbs.Starts(main.ID)
	require.NotNil(t, starts[len(starts)-1].Variant)
	assert.Equal(t, apigen.AgentVariantMainRestricted, *starts[len(starts)-1].Variant)
	prof, err := e.c.AgentProfile(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Contains(t, frameNames(prof.Tools), ToolPostRecap)
	assert.Contains(t, prof.SystemPrompt, "## Daily recap")
	assert.Equal(t, recap.StatusQueued, e.recapRun(run).Status, "投递不算送达")
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	require.Eventually(t, func() bool {
		r, err := e.st.Q.GetRecapRun(e.ctx, run) // 条件在别的协程里跑，不用 e.recapRun：它会在那里让用例失败
		return err == nil && r.Status == recap.StatusSilent
	}, 10*time.Second, 10*time.Millisecond, "放行后回合正常结束，没有写回顾")

	plain := restrictProfile(threads.AgentProfile{Tools: mainToolDefs()}, false)
	assert.NotContains(t, frameNames(plain.Tools), ToolPostRecap)
	assert.NotContains(t, plain.SystemPrompt, "## Daily recap")
}

// post_recap：只在回顾那一回合放行（tell_owner 在那一回合不放行）；引用只认素材；写出后运行记为 delivered、主线消息
// 与建议卡（kind = recap）当场落库；同一次回顾不能写第二次。
func TestPostRecap(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetPatrol(patrol.New(patrol.Config{Now: e.clk.Now, Started: e.c.WakeInbox}, e.st))
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	call := func(name, tag, args string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, ToolCallID: ids.New("tc"),
			Name: name, Args: json.RawMessage(args), Variant: research.VariantMainRestricted, TurnTag: tag})
	}
	const thread = "T-0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	const owned = "T-0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5c"
	// 项目 API 允许 100 字的项目名；回顾照抄才能在 Web 上对上项目图标
	longProject := strings.Repeat("长", 100)
	run := e.queuedRecap("#7", thread, owned, "acme/app#34")
	good := `{"headline":"合了 PR，还剩一件等你","done":[{"text":"合并了登录修复","refs":["acme/app#34"]}],` +
		`"open":[{"text":"迁移在等你确认","state":"waiting_owner","refs":["#7"]}],` +
		`"projects":[{"project":"Oryn","text":"文档线程已交付，另两条还在改","refs":["` + owned + `"]},` +
		`{"project":"` + longProject + `","text":"项目名到 100 字也照收"}],` +
		`"next":[{"title":"确认迁移方案","why":"线程卡在这一步","ask":"把迁移方案发给我看，等我点头再动手","refs":["` + thread + `"]},` +
		`{"title":"看一眼事项","why":"三天没动静","refs":["#7"]}]}`

	// 不是回顾的受限回合（研究发现）：没有 post_recap，tell_owner 照常
	other := e.inflightRecap("k0", "")
	assert.Equal(t, CodeNotAvailable, errCodeOf(t, call(ToolPostRecap, other, good)))

	tag := e.inflightRecap("k1", run)
	// 只认精确的标签：在途的回顾投递就算只有这一笔，TurnTag 为空（主人消息、steer 并入、认不出）也不算回顾回合
	e.c.mu.Lock()
	delete(e.c.botMainLocked("").restrict.inflight, "k0")
	e.c.mu.Unlock()
	assert.Equal(t, CodeNotAvailable, errCodeOf(t, call(ToolPostRecap, "", good)), "空标签不放行 post_recap")
	assert.False(t, call(ToolTellOwner, "", `{"text":"主人回合里的话"}`).IsError, "空标签照常放行 tell_owner")
	assert.Equal(t, CodeNotAvailable, errCodeOf(t, call(ToolTellOwner, tag, `{"text":"hi"}`)), "回顾那一回合不放行 tell_owner")
	r := call(ToolPostRecap, tag, strings.Replace(good, `"#7"]}]}`, `"#99"]}]}`, 1))
	require.Equal(t, CodeInvalid, errCodeOf(t, r))
	assert.Contains(t, r.Text, "#99")
	errText(t, call(ToolPostRecap, tag, `{"headline":"x","open":[{"text":"y","state":"sleeping"}]}`), CodeInvalid)
	errText(t, call(ToolPostRecap, tag, `{"headline":"x","otherBots":[{"text":"y","state":"sleeping"}]}`), CodeInvalid)
	errText(t, call(ToolPostRecap, tag, `{"headline":"x","projects":[{"project":"","text":"y"}]}`), CodeInvalid)
	errText(t, call(ToolPostRecap, tag, `{"headline":"x","projects":[{"project":"`+strings.Repeat("长", 101)+`","text":"y"}]}`), CodeInvalid)
	r = call(ToolPostRecap, tag, `{"headline":"x","projects":[{"project":"Oryn","text":"y","refs":["T-gone"]}]}`)
	require.Equal(t, CodeInvalid, errCodeOf(t, r), "项目一节的引用同样只认素材")
	assert.Contains(t, r.Text, "T-gone")
	r = call(ToolPostRecap, tag, `{"headline":"x","otherBots":[{"text":"y","state":"done","refs":["T-nope"]}]}`)
	require.Equal(t, CodeInvalid, errCodeOf(t, r), "两节线程的引用同样只认素材")
	assert.Contains(t, r.Text, "T-nope")
	errText(t, call(ToolPostRecap, tag, `{"headline":"x","next":[{"title":"a","why":"b","refs":[]}]}`), CodeInvalid)
	assert.Equal(t, recap.StatusQueued, e.recapRun(run).Status, "被拒的调用不改运行")

	m := resultMap(t, call(ToolPostRecap, tag, good))
	got := e.recapRun(run)
	require.Equal(t, recap.StatusDelivered, got.Status)
	require.NotNil(t, got.MainMessageID)
	assert.Equal(t, *got.MainMessageID, m["messageId"])
	var text string
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT text FROM main_messages WHERE id = ?`, *got.MainMessageID).Scan(&text))
	assert.True(t, strings.HasPrefix(text, "合了 PR，还剩一件等你\n"), text)
	assert.Contains(t, text, "✓ 合并了登录修复 (acme/app#34)")
	assert.True(t, strings.HasPrefix(text, "合了 PR，还剩一件等你\n\n▸ Oryn: 文档线程已交付，另两条还在改 ("+owned+")\n"), "项目一节紧跟导语：%s", text)

	var c apigen.RecapContent
	require.NotNil(t, got.Content)
	require.NoError(t, json.Unmarshal([]byte(*got.Content), &c))
	require.Len(t, c.Projects, 2)
	assert.Equal(t, "Oryn", c.Projects[0].Project)
	assert.Equal(t, longProject, c.Projects[1].Project, "100 字的项目名原样落库")
	require.Len(t, c.Next, 2)
	require.NotNil(t, c.Next[0].SuggestionID, "带 ask 的下一步写成建议卡")
	assert.Nil(t, c.Next[1].SuggestionID, "没有 ask 的只展示")
	var kind, link string
	var refThread *string
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT kind, link, ref_thread_id FROM bot_suggestions WHERE id = ?`,
		*c.Next[0].SuggestionID).Scan(&kind, &link, &refThread))
	assert.Equal(t, "recap", kind)
	assert.Equal(t, "/t/"+thread, link)
	require.NotNil(t, refThread)
	assert.Equal(t, thread, *refThread)

	assert.Equal(t, "recap_already_posted", errCodeOf(t, call(ToolPostRecap, tag, good)))

	// 主人看到主线 → 送达后还没看过的回顾记下 seen_at（连续没看才自动停）
	e.c.Seen(main.ID)
	require.Eventually(t, func() bool { return e.recapRun(run).SeenAt != nil }, 5*time.Second, 10*time.Millisecond)
}

// 新回顾取代旧回顾留下、仍 open 的建议；建议额度与 suggest_action 分开。
func TestRecapSuggestionsReplaceOlder(t *testing.T) {
	e := newEnv(t, true)
	p := patrol.New(patrol.Config{Now: e.clk.Now}, e.st)
	first, err := p.ProposeRecap(e.ctx, bots.PrimaryID, []patrol.RecapProposal{
		{Title: "A", Why: "w", Ask: "a"}, {Title: "B", Why: "w", Ask: "b"}, {Title: "C", Why: "w", Ask: "c"}, {Title: "D", Why: "w", Ask: "d"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, first[2])
	assert.Empty(t, first[3], "一次回顾至多 3 张")
	_, err = p.Propose(e.ctx, bots.PrimaryID, patrol.Proposal{Title: "自提", Why: "w", Ask: "a"})
	require.NoError(t, err, "回顾的建议不占 suggest_action 的额度")

	second, err := p.ProposeRecap(e.ctx, bots.PrimaryID, []patrol.RecapProposal{{Title: "A", Why: "w", Ask: "a"}})
	require.NoError(t, err)
	assert.NotEmpty(t, second[0], "被新回顾取代而过期的同一件事可以再提")
	var open int
	require.NoError(t, e.st.DB.QueryRowContext(e.ctx,
		`SELECT COUNT(*) FROM bot_suggestions WHERE kind = 'recap' AND status = 'open'`).Scan(&open))
	assert.Equal(t, 1, open)
}

// 回顾那一回合没有 post_recap 就结束 → silent；出错 → failed/turn_error；已送达的不改。
func TestRecapTurnEndWithoutPost(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)

	silent := e.queuedRecap()
	e.c.restrictedTurnEnded(threads.TurnEvent{ThreadID: main.ID, Tag: e.inflightRecap("s", silent), Status: threads.TurnCompleted})
	require.Eventually(t, func() bool { return e.recapRun(silent).Status == recap.StatusSilent }, 5*time.Second, 10*time.Millisecond)

	failed := e.queuedRecap()
	e.c.restrictedTurnEnded(threads.TurnEvent{ThreadID: main.ID, Tag: e.inflightRecap("f", failed), Status: threads.TurnError, HasText: true})
	require.Eventually(t, func() bool { return e.recapRun(failed).Status == recap.StatusFailed }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, recap.ReasonTurnError, e.recapRun(failed).Reason)

	stopped := e.queuedRecap()
	e.c.finishRecapTurn(e.ctx, stopped, threads.TurnEvent{ThreadID: main.ID, Status: threads.TurnAborted})
	assert.Equal(t, recap.ReasonAborted, e.recapRun(stopped).Reason, "被停止的不算模型出错，不会重试")
	msgs, err := e.st.Q.ListMainMessages(e.ctx, db.ListMainMessagesParams{ThreadID: main.ID, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, msgs, "第一次出错还会重试，先不说")
}

// 自动重试的那次又出错：主线里告诉主人一次，写明去哪里手动再来。
func TestRecapRetryFailedTellsOwner(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	run := e.queuedRecap()
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE bot_recap_runs SET reason = ? WHERE id = ?`, recap.ReasonRetry, run)
	require.NoError(t, err)
	e.c.finishRecapTurn(e.ctx, run, threads.TurnEvent{ThreadID: main.ID, Status: threads.TurnError, HasText: true})
	e.c.finishRecapTurn(e.ctx, run, threads.TurnEvent{ThreadID: main.ID, Status: threads.TurnError, HasText: true})
	got := e.recapRun(run)
	assert.Equal(t, recap.StatusFailed, got.Status)
	assert.Equal(t, recap.ReasonRetryFailed, got.Reason)
	msgs, err := e.st.Q.ListMainMessages(e.ctx, db.ListMainMessagesParams{ThreadID: main.ID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Text, "今天的回顾没写成")
	assert.Contains(t, msgs[0].Text, "点「现在回顾一次」")
	assert.Equal(t, run, *msgs[0].AnchorEntryID)
	th, err := e.st.Q.GetThread(e.ctx, main.ID)
	require.NoError(t, err)
	assert.True(t, th.Unread)
}

// 回顾收件超过 24 小时没投出去被丢弃 → 运行记为 failed/expired，不会一直停在 queued。
func TestRecapInboxExpired(t *testing.T) {
	e := newEnv(t, true)
	run := e.queuedRecap()
	require.NoError(t, e.st.Q.InsertAssistantInbox(e.ctx, db.InsertAssistantInboxParams{
		ID: ids.New("inb"), Kind: inboxRecap, SourceID: run, SourceName: "daily recap", Outcome: recapOutcome, Body: "x",
		CreatedAt: e.clk.Now().UnixMilli(), Restricted: 1,
	}))
	e.clk.Add(inboxMaxAge + time.Minute)
	e.c.retryInbox(e.ctx)
	got := e.recapRun(run)
	assert.Equal(t, recap.StatusFailed, got.Status)
	assert.Equal(t, recap.ReasonExpired, got.Reason)
}

// 只有模型出错才归回顾重试：崩溃、退出、结局不明另记；agent 没接受、收件还待投的保持排队，等收件重投。
func TestRecapInterruptedIsNotModelError(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	for _, ev := range []threads.TurnEvent{
		{Status: threads.TurnUnknown},
		{Status: threads.TurnError, Error: "agent_exited"},
		{Status: threads.TurnError, Error: "agent_crashed", HasText: true},
		{Status: threads.TurnError, Error: "queue_removed", HasText: true, NotRun: true},
	} {
		run := e.queuedRecap()
		ev.ThreadID = main.ID
		e.c.finishRecapTurn(e.ctx, run, ev)
		assert.Equal(t, recap.ReasonInterrupted, e.recapRun(run).Reason, "%+v", ev)
	}

	run := e.queuedRecap()
	require.NoError(t, e.st.Q.InsertAssistantInbox(e.ctx, db.InsertAssistantInboxParams{
		ID: ids.New("inb"), Kind: inboxRecap, SourceID: run, SourceName: "daily recap", Outcome: recapOutcome, Body: "x",
		CreatedAt: e.clk.Now().UnixMilli(), Restricted: 1,
	}))
	e.c.finishRecapTurn(e.ctx, run, threads.TurnEvent{ThreadID: main.ID, Status: threads.TurnError, HasText: true, NotRun: true})
	assert.Equal(t, recap.StatusQueued, e.recapRun(run).Status)
}
