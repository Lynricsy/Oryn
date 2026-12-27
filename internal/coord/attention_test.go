package coord

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// askMachines 是只返回一台共享电脑的 Machines：main 屏上有一条待答的 desktop_ask_user。
type askMachines struct {
	fakeMachines
	orb apigen.Orb
}

func (m *askMachines) Computer(_ context.Context, botID string) (apigen.Orb, bool, error) {
	if botID != "" {
		return apigen.Orb{}, false, nil
	}
	return m.orb, true, nil
}

// attnEnv 在 env 上插入 attention 用的行（直接写库，时间相对测试时钟）。
type attnEnv struct {
	*env
	now int64
}

func (a *attnEnv) exec(q string, args ...any) {
	a.t.Helper()
	_, err := a.st.DB.ExecContext(a.ctx, q, args...)
	require.NoError(a.t, err)
}

// conv 插入一条助手对话（botID 空 = 主 Bot）；archived / hidden 按需。
func (a *attnEnv) conv(botID string, archived, hidden bool) string {
	a.t.Helper()
	id := ids.Thread()
	p := db.CreateThreadParams{ID: id, Kind: threads.KindAssistant, Title: "conv " + id[len(id)-4:], TitleSource: "user",
		State: threads.StateIdle, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1}
	if botID != "" {
		p.BotID = &botID
	}
	if hidden {
		p.Hidden = new(int64(1))
	}
	require.NoError(a.t, a.st.Q.CreateThread(a.ctx, p))
	if archived {
		a.exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, id)
	}
	return id
}

// worker 插入一条 Bot 派出的工作线程。
func (a *attnEnv) worker(origin, state string, changedAt int64, archived bool) string {
	a.t.Helper()
	id := ids.Thread()
	require.NoError(a.t, a.st.Q.CreateThread(a.ctx, db.CreateThreadParams{ID: id, Kind: threads.KindWork, Title: "worker " + state,
		TitleSource: "user", State: state, StateChangedAt: changedAt, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1, OriginBotID: &origin}))
	if archived {
		a.exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, id)
	}
	return id
}

// confirm 插入一张待答确认卡并返回其行。
func (a *attnEnv) confirm(threadID, action string, createdAt int64) db.AssistantConfirmation {
	a.t.Helper()
	row := db.AssistantConfirmation{ID: ids.New("cfm"), ThreadID: threadID, Action: action, Target: "thr_x", Summary: "sum " + action,
		Params: `{"title":"Delete \"x\"?","targetLabel":"x"}`, State: confirmPending, CreatedAt: createdAt}
	require.NoError(a.t, a.st.Q.InsertAssistantConfirmation(a.ctx, db.InsertAssistantConfirmationParams{
		ID: row.ID, ThreadID: row.ThreadID, Action: row.Action, Target: row.Target, Summary: row.Summary, Params: row.Params, CreatedAt: row.CreatedAt,
	}))
	return row
}

// review 插入一条守门人审查记录（outcome = carded 时连着确认卡）。
func (a *attnEnv) review(botID, threadID, outcome, confirmationID string, createdAt int64) string {
	a.t.Helper()
	id := ids.New("grv")
	var cfm any
	if confirmationID != "" {
		cfm = confirmationID
	}
	a.exec(`INSERT INTO gate_reviews (id, bot_id, thread_id, surface, target, fingerprint, request, path, outcome, reason, card,
		confirmation_id, owner_turn, created_at) VALUES (?, ?, ?, 'oryn', 'deleteThread', 'fp', '{}', 'stage2', ?, 'looks risky',
		'{"title":"Gate: delete","options":["Allow","Deny"]}', ?, 0, ?)`, id, botID, threadID, outcome, cfm, createdAt)
	return id
}

func (a *attnEnv) schedule(mode, threadID, botID, createdBy string, hand bool, enabled bool, next any) string {
	a.t.Helper()
	id := ids.New("sch")
	var th, bot any
	if threadID != "" {
		th = threadID
	}
	if botID != "" {
		bot = botID
	}
	a.exec(`INSERT INTO schedules (id, mode, thread_id, name, kind, spec, timezone, prompt, enabled, next_run_at, created_by,
		created_at, updated_at, hand_to_assistant, bot_id) VALUES (?, ?, ?, ?, 'every', '1h0m0s', 'UTC', 'p', ?, ?, ?, 1, 1, ?, ?)`,
		id, mode, th, "sched "+id[len(id)-4:], enabled, next, createdBy, hand, bot)
	return id
}

func (a *attnEnv) trigger(projectID, botID string, hand, enabled bool) string {
	a.t.Helper()
	id := ids.New("ght")
	var bot any
	if botID != "" {
		bot = botID
	}
	a.exec(`INSERT INTO github_triggers (id, project_id, name, event, label, prompt, enabled, run_count, last_run_at, created_at,
		updated_at, hand_to_assistant, bot_id) VALUES (?, ?, ?, 'issue_labeled', 'bug', 'p', ?, 3, 77, ?, 1, ?, ?)`,
		id, projectID, "trig "+id[len(id)-4:], enabled, a.now, hand, bot)
	return id
}

func kindsOf(ws []apigen.AttentionWaiting) []apigen.AttentionWaitingKind {
	out := []apigen.AttentionWaitingKind{}
	for _, w := range ws {
		out = append(out, w.Kind)
	}
	return out
}

func waitingOf(ws []apigen.AttentionWaiting, kind apigen.AttentionWaitingKind) []apigen.AttentionWaiting {
	var out []apigen.AttentionWaiting
	for _, w := range ws {
		if w.Kind == kind {
			out = append(out, w)
		}
	}
	return out
}

// M48：每类卡、归属、排除规则、定时谓词、触发跨项目、过期卡不出现；botId 过滤。
func TestAttentionAggregate(t *testing.T) {
	a := &attnEnv{env: newEnv(t, true)}
	a.now = a.clk.Now().UnixMilli()
	ctx := a.ctx
	pm, err := a.c.EnsureMain(ctx, "")
	require.NoError(t, err)
	b, bm := a.specialBot("Writer", bots.CreatedByOwner)
	c, cm := a.specialBot("Gone", bots.CreatedByOwner)
	sp := a.spaceChat(a.space("Alpha", ""))

	// 确认卡：主 Bot 一张新鲜的（挂出卡帧、有可一触作答的通知），一张 25 小时前的（过期，不出现）
	fresh := a.confirm(pm.ID, "probe", a.now-3_600_000)
	require.NoError(t, a.c.showConfirm(ctx, fresh))
	frames := pending(t, a.th, pm.ID)
	require.Len(t, frames, 1)
	a.exec(`INSERT INTO notifications (id, thread_id, kind, title, body, request_id, request, created_at) VALUES ('ntf_a', ?, 'input', 't', 'b', ?, ?, ?)`,
		pm.ID, fresh.ID, string(frames[0]), a.now)
	a.confirm(pm.ID, "probe", a.now-25*3_600_000)
	// 守门人卡（亮着）与排队的一张，都在专职 Bot 的主线上
	gate := a.confirm(bm.ID, actionGateReview, a.now-1_800_000)
	gateRV := a.review(b.ID, bm.ID, "carded", gate.ID, a.now-1_800_000)
	require.NoError(t, a.c.showConfirm(ctx, gate))
	queuedRV := a.review(b.ID, bm.ID, "queued", "", a.now-1_700_000)
	// 排除：已归档 Bot、Space 协调者、已归档对话、隐藏对话
	a.confirm(cm.ID, "probe", a.now-1000)
	a.confirm(sp.ID, "probe", a.now-1000)
	a.confirm(a.conv("", true, false), "probe", a.now-1000)
	a.confirm(a.conv(b.ID, false, true), "probe", a.now-1000)
	a.review(c.ID, cm.ID, "queued", "", a.now-1000)

	// ask：专职 Bot 主线上视图的阻塞作答（pendingUi 里控制面卡片之外的待答请求）
	ask, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "vwa_ask1", "method": "input", "title": "Which branch?"})
	require.NoError(t, a.th.RequestUI(ctx, bm.ID, ask))

	// desktop_ask：共享电脑（旧 orbd，只有 main 屏）上的待答请求只算给主 Bot
	askThread := a.worker(bots.PrimaryID, threads.StateIdle, a.now-500, true)
	a.c.SetMachines(&askMachines{orb: apigen.Orb{ID: "orb-x", State: apigen.OrbState(orbs.StateReady), Desktop: &apigen.OrbDesktop{
		Control: &apigen.OrbDesktopControl{State: apigen.OrbDesktopControlStateAsk, Ask: &apigen.OrbDesktopAsk{
			ThreadID: askThread, RequestID: "dsk_1", Kind: apigen.OrbDesktopAskKindSignIn, Reason: "Sign in to GitHub"}}}}})

	// worker：等你 / 出错进 waiting，在跑 / 准备中计数；空闲、已归档线程、已归档 Bot 的不算
	wWait := a.worker(bots.PrimaryID, threads.StateAwaitingInput, a.now-900, false)
	wErr := a.worker(b.ID, threads.StateError, a.now-800, false)
	a.worker(b.ID, threads.StateWorking, a.now, false)
	a.worker(bots.PrimaryID, threads.StateProvisioning, a.now, false)
	a.worker(b.ID, threads.StateWorking, a.now, false)
	a.worker(b.ID, threads.StateIdle, a.now, false)
	a.worker(bots.PrimaryID, threads.StateAwaitingInput, a.now, true)
	a.worker(c.ID, threads.StateAwaitingInput, a.now, false)

	// 定时谓词：交给助手 / 助手建的新线程定时（不在 Space）/ 带 bot_id 的 agent 定时 / Bot 主线上的提醒；其余不算
	sHand := a.schedule("new_thread", "", "", "user", true, true, a.now+300)
	sAgent := a.schedule("new_thread", "", b.ID, "agent", false, true, a.now+200)
	sMain := a.schedule("thread", bm.ID, b.ID, "user", false, true, a.now+400)
	sPrimary := a.schedule("new_thread", "", "", "agent", false, true, a.now+150)   // 主 Bot 的 set_schedule（bot_id 为空）
	sBotThread := a.schedule("thread", wErr, b.ID, "agent", false, true, a.now+250) // 专职 Bot 在别的线程上设的
	a.schedule("new_thread", "", "", "user", false, true, a.now+100)                // 主人建的普通定时
	a.schedule("thread", pm.ID, b.ID, "user", false, true, a.now+100)               // 别的 Bot 的主线
	a.schedule("thread", wWait, "", "agent", false, true, a.now+100)                // orb 内 schedule.*（工作线程，没有 bot_id）
	sSpace := a.schedule("new_thread", "", "", "agent", false, true, a.now+100)     // Space 协调者建的
	a.exec(`UPDATE schedules SET space_id = 'spc_x' WHERE id = ?`, sSpace)
	a.schedule("new_thread", "", "", "agent", false, false, a.now+100)  // 停用
	a.schedule("new_thread", "", "", "agent", false, true, nil)         // 不会再跑
	a.schedule("new_thread", "", c.ID, "agent", false, true, a.now+100) // 已归档 Bot

	// GitHub 触发：跨项目、交给助手且开着的才算
	p1, p2 := a.project("app"), a.project("other")
	a.exec(`UPDATE projects SET repo_url = 'https://github.com/acme/app' WHERE id = ?`, p1)
	a.exec(`UPDATE projects SET repo_url = 'https://gitlab.com/x/y' WHERE id = ?`, p2)
	tr1 := a.trigger(p1, "", true, true)
	tr2 := a.trigger(p2, b.ID, true, true)
	a.trigger(p1, "", false, true)
	a.trigger(p2, "", true, false)

	// 研究话题：只属于主 Bot，只要 active
	a.exec(`INSERT INTO research_topics (id, kind, title, question, origin, state, interval_s, next_run_at, created_at, updated_at)
		VALUES ('rtp_a', 'question', 'Rust 2027', 'q', 'manual', 'active', 3600, ?, 1, 1), ('rtp_b', 'question', 'Paused', 'q', 'manual', 'paused', 3600, 1, 1, 1)`,
		a.now+500)

	a.exec(`UPDATE bots SET archived_at = 1 WHERE id = ?`, c.ID)

	all, err := a.c.Attention(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, []apigen.AttentionWaitingKind{apigen.AttentionConfirm, apigen.AttentionGate, apigen.AttentionGateQueued,
		apigen.AttentionWorker, apigen.AttentionWorker}, kindsOf(all.Waiting[:5]), "按 createdAt 从旧到新")
	assert.ElementsMatch(t, []apigen.AttentionWaitingKind{apigen.AttentionConfirm, apigen.AttentionGate, apigen.AttentionGateQueued,
		apigen.AttentionAsk, apigen.AttentionDesktopAsk, apigen.AttentionWorker, apigen.AttentionWorker}, kindsOf(all.Waiting))

	cf := waitingOf(all.Waiting, apigen.AttentionConfirm)[0]
	assert.Equal(t, bots.PrimaryID, cf.BotID)
	assert.Equal(t, fresh.ID, deref(cf.ConfirmationID))
	assert.Equal(t, fresh.ID, deref(cf.RequestID))
	assert.Equal(t, `Delete "x"?`, cf.Title)
	assert.Equal(t, "sum probe", cf.Summary)
	require.NotNil(t, cf.Request)
	assert.Equal(t, "confirm", (*cf.Request)["method"])
	assert.Equal(t, "ntf_a", deref(cf.NotificationID))
	require.NotNil(t, cf.QuickAnswer)
	assert.Len(t, cf.QuickAnswer.Options, 2)

	g := waitingOf(all.Waiting, apigen.AttentionGate)[0]
	assert.Equal(t, b.ID, g.BotID)
	assert.Equal(t, gateRV, deref(g.ReviewID))
	assert.Equal(t, "Gate: delete", g.Title)
	assert.Equal(t, "looks risky", g.Summary)
	require.NotNil(t, g.Request)
	assert.Equal(t, "select", (*g.Request)["method"])
	q := waitingOf(all.Waiting, apigen.AttentionGateQueued)[0]
	assert.Equal(t, queuedRV, deref(q.ReviewID))
	assert.Nil(t, q.RequestID)
	assert.Nil(t, q.Request)

	k := waitingOf(all.Waiting, apigen.AttentionAsk)[0]
	assert.Equal(t, b.ID, k.BotID)
	assert.Equal(t, bm.ID, k.ThreadID)
	assert.Equal(t, "vwa_ask1", deref(k.RequestID))
	assert.Equal(t, "Which branch?", k.Title)
	require.NotNil(t, k.Request)

	d := waitingOf(all.Waiting, apigen.AttentionDesktopAsk)[0]
	assert.Equal(t, bots.PrimaryID, d.BotID, "旧 orbd 只有 main 屏，只算给主 Bot")
	assert.Equal(t, askThread, d.ThreadID)
	assert.Equal(t, "dsk_1", deref(d.RequestID))
	assert.Equal(t, "Sign in to GitHub", d.Title)
	assert.Equal(t, apigen.OrbDesktopAskKindSignIn, *d.AskKind)

	ws := waitingOf(all.Waiting, apigen.AttentionWorker)
	assert.Equal(t, []string{wWait, wErr}, []string{ws[0].ThreadID, ws[1].ThreadID})
	assert.Equal(t, apigen.ThreadState(threads.StateAwaitingInput), *ws[0].State)
	assert.Equal(t, b.ID, ws[1].BotID)
	assert.Equal(t, map[string]int{bots.PrimaryID: 1, b.ID: 2}, all.Running)

	var up []string
	for _, u := range all.Upcoming {
		up = append(up, string(u.Kind)+":"+u.ID)
	}
	assert.Equal(t, []string{"schedule:" + sPrimary, "schedule:" + sAgent, "schedule:" + sBotThread, "schedule:" + sHand, "schedule:" + sMain,
		"trigger:" + tr1, "trigger:" + tr2, "topic:rtp_a"}, up)
	assert.Equal(t, bots.PrimaryID, all.Upcoming[0].BotID, "主 Bot 的 set_schedule 不写 bot_id")
	assert.Equal(t, bm.ID, deref(all.Upcoming[4].ThreadID), "主线上的提醒带线程")
	t1, t2 := all.Upcoming[5], all.Upcoming[6]
	assert.Equal(t, "acme/app", deref(t1.Repo))
	assert.Nil(t, t1.NextRunAt)
	assert.Equal(t, apigen.GitHubTriggerEvent("issue_labeled"), *t1.Event)
	assert.Equal(t, "bug", deref(t1.Label))
	assert.EqualValues(t, 77, *t1.LastRunAt)
	assert.Equal(t, 3, *t1.RunCount)
	assert.Nil(t, t2.Repo, "不是 GitHub 仓库")
	assert.Equal(t, p2, *t2.ProjectID)
	assert.Equal(t, b.ID, t2.BotID)
	assert.EqualValues(t, a.now+500, *all.Upcoming[7].NextRunAt)

	// botId 过滤：只看专职 Bot 的；没有研究话题
	mine, err := a.c.Attention(ctx, b.ID)
	require.NoError(t, err)
	for _, w := range mine.Waiting {
		assert.Equal(t, b.ID, w.BotID, w.Kind)
	}
	assert.ElementsMatch(t, []apigen.AttentionWaitingKind{apigen.AttentionGate, apigen.AttentionGateQueued, apigen.AttentionAsk,
		apigen.AttentionWorker}, kindsOf(mine.Waiting))
	assert.Equal(t, map[string]int{b.ID: 2}, mine.Running)
	up = up[:0]
	for _, u := range mine.Upcoming {
		up = append(up, string(u.Kind)+":"+u.ID)
	}
	assert.Equal(t, []string{"schedule:" + sAgent, "schedule:" + sBotThread, "schedule:" + sMain, "trigger:" + tr2}, up)

	// 已归档的 Bot：空；不存在：not_found
	gone, err := a.c.Attention(ctx, c.ID)
	require.NoError(t, err)
	assert.Empty(t, gone.Waiting)
	assert.Empty(t, gone.Running)
	assert.Empty(t, gone.Upcoming)
	_, err = a.c.Attention(ctx, "bot_nope")
	assert.Equal(t, CodeNotFound, errCode(err))
}

// 审批不论轻重、长短都给一触作答，高风险与没显示全的标明（收件箱与 Bot 侧栏据此显示）。
func TestAttentionApprovalMarks(t *testing.T) {
	a := &attnEnv{env: newEnv(t, true)}
	a.now = a.clk.Now().UnixMilli()
	_, err := a.c.EnsureMain(a.ctx, "")
	require.NoError(t, err)
	type marks struct{ high, partial bool }
	want := map[string]marks{}
	for i, c := range []struct {
		title string
		marks marks
	}{
		{"Allow tool: bash\nCommand: git status", marks{}},
		{"Allow tool: bash\nReason: Critical pattern detected\nCommand: rm -rf /", marks{high: true}},
		{"Allow tool: edit\nFile: a.ts", marks{partial: true}},
	} {
		id := a.worker(bots.PrimaryID, threads.StateAwaitingInput, a.now-int64(i)-1, false)
		req, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "r", "method": "select", "title": c.title, "options": []string{"Approve", "Deny"}})
		a.exec(`INSERT INTO notifications (id, thread_id, kind, title, body, request_id, request, created_at) VALUES (?, ?, 'input', 't', 'b', 'r', ?, ?)`,
			"ntf_"+id, id, string(req), a.now)
		want[id] = c.marks
	}
	all, err := a.c.Attention(a.ctx, "")
	require.NoError(t, err)
	got := map[string]marks{}
	for _, w := range waitingOf(all.Waiting, apigen.AttentionWorker) {
		require.NotNil(t, w.QuickAnswer)
		got[w.ThreadID] = marks{w.QuickAnswer.High != nil, w.QuickAnswer.Partial != nil}
	}
	assert.Equal(t, want, got)
}

// M48：控制面重启后待答请求还没重放（不在内存里）时，awaiting_input 的对话给一项只有深链的 ask；只有确认卡的对话不给。
func TestAttentionAskFallback(t *testing.T) {
	a := &attnEnv{env: newEnv(t, true)}
	a.now = a.clk.Now().UnixMilli()
	waiting := a.conv("", false, false)
	carded := a.conv("", false, false)
	a.exec(`UPDATE threads SET state = 'awaiting_input', state_changed_at = 5 WHERE id IN (?, ?)`, waiting, carded)
	a.confirm(carded, "probe", a.now-1000)
	got, err := a.c.Attention(a.ctx, "")
	require.NoError(t, err)
	asks := waitingOf(got.Waiting, apigen.AttentionAsk)
	require.Len(t, asks, 1)
	assert.Equal(t, waiting, asks[0].ThreadID)
	assert.Nil(t, asks[0].RequestID)
	assert.Nil(t, asks[0].Request)
	assert.Len(t, waitingOf(got.Waiting, apigen.AttentionConfirm), 1, "确认卡照常（没有卡帧）")
}

// M48：attention.changed 的触发：待答请求挂出 / 解决（计划提案不算）、Bot 派出的线程进出 waiting / running、
// 电脑屏上的 desktop_ask_user 变化（镜像重复上报不算）、守门人排队。
func TestAttentionChangedTriggers(t *testing.T) {
	e := newEnv(t, true)
	var n atomic.Int32
	e.c.OnAttentionChanged(func() { n.Add(1) })
	step := func(name string, want int32, fn func()) {
		t.Helper()
		before := n.Load()
		fn()
		assert.Equal(t, want, n.Load()-before, name)
	}

	step("请求挂出", 1, func() { e.c.InputRequested(threads.InputEvent{ThreadID: "t", RequestID: "r"}) })
	step("计划提案不算", 0, func() {
		e.c.InputRequested(threads.InputEvent{ThreadID: "t", RequestID: threads.PlanRequestID, Plan: true})
	})
	step("请求解决", 1, func() { e.c.InputResolved("t", "r") })
	step("计划提案解决不算", 0, func() { e.c.InputResolved("t", threads.PlanRequestID) })
	for _, tc := range []struct {
		name, origin, prev, state string
		want                      int32
	}{
		{"进入等你", bots.PrimaryID, threads.StateWorking, threads.StateAwaitingInput, 1},
		{"开始跑", bots.PrimaryID, threads.StateIdle, threads.StateWorking, 1},
		{"跑完", bots.PrimaryID, threads.StateWorking, threads.StateIdle, 1},
		{"等你 → 出错（同属 waiting）", bots.PrimaryID, threads.StateAwaitingInput, threads.StateError, 0},
		{"准备中 → 在跑（同属 running）", bots.PrimaryID, threads.StateProvisioning, threads.StateWorking, 0},
		{"没有 Bot 来源", "", threads.StateWorking, threads.StateAwaitingInput, 0},
	} {
		step(tc.name, tc.want, func() {
			e.c.StateChanged(threads.StateEvent{ThreadID: "w", Prev: tc.prev, State: tc.state, OriginBot: tc.origin})
		})
	}

	// 电脑屏：写镜像后发 orb 事件
	orbID := e.newOrb()
	e.exec(t, `UPDATE orbs SET computer = 1, state = 'ready' WHERE id = ?`, orbID)
	setAsk := func(control string) {
		e.exec(t, `INSERT INTO orb_desktops (orb_id, screen, display_ready, browser, dirty, control, reported, updated_at)
			VALUES (?, 'main', 1, 'running', 0, ?, 1, 1)
			ON CONFLICT (orb_id, screen) DO UPDATE SET control = excluded.control`, orbID, control)
	}
	fire := func() {
		o, err := e.st.Q.GetOrb(e.ctx, orbID)
		require.NoError(t, err)
		e.c.OrbEvent(orbs.Event{OrbID: orbID, Kind: orbs.EventDesktop, Orb: o})
	}
	askCtl := `{"state":"ask","userHeld":false,"ask":{"threadId":"T-x","requestId":"dsk_1","kind":"other","reason":"r"}}`
	setAsk(`{"state":"idle","userHeld":false}`)
	step("没有 ask", 0, fire)
	setAsk(askCtl)
	step("出现 ask", 1, fire)
	step("同一个 ask 重复上报", 0, fire)
	setAsk(`{"state":"user","userHeld":true}`)
	step("ask 答完", 1, fire)
	step("不是电脑的 orb", 0, func() { e.c.OrbEvent(orbs.Event{OrbID: "orb-y", Kind: orbs.EventDesktop}) })
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := e.st.DB.ExecContext(e.ctx, q, args...)
	require.NoError(t, err)
}

// M48：支持多屏的共享电脑上，每个 Bot 的 desktop_ask_user 取它自己那块屏（主 Bot 是 main，专职 Bot 是 short_id）；
// 不用电脑的 Bot 没有。
func TestAttentionDesktopAskScreens(t *testing.T) {
	e := newEnv(t, true)
	b, _ := e.specialBot("Writer", bots.CreatedByOwner)
	n, _ := e.specialBot("Offline", bots.CreatedByOwner)
	e.exec(t, `UPDATE bots SET computer_binding = 'none' WHERE id = ?`, n.ID)
	ask := func(id string) *apigen.OrbDesktop {
		return &apigen.OrbDesktop{Control: &apigen.OrbDesktopControl{State: apigen.OrbDesktopControlStateAsk,
			Ask: &apigen.OrbDesktopAsk{ThreadID: "T-x", RequestID: id, Kind: apigen.OrbDesktopAskKindOther, Reason: id}}}
	}
	e.c.SetMachines(&askMachines{orb: apigen.Orb{ID: "orb-x", State: apigen.OrbState(orbs.StateReady),
		Features: []string{orbs.FeatureDesktopScreens}, Desktop: ask("dsk_main"),
		Screens: []apigen.OrbScreen{
			{ID: orbs.MainScreen, Desktop: ask("dsk_main")},
			{ID: strings.ToLower(bots.ShortID(b)), Desktop: ask("dsk_b")},
			{ID: strings.ToLower(bots.ShortID(n)), Desktop: ask("dsk_n")},
		}}})
	got, err := e.c.Attention(e.ctx, "")
	require.NoError(t, err)
	owners := map[string]string{}
	for _, w := range waitingOf(got.Waiting, apigen.AttentionDesktopAsk) {
		owners[deref(w.RequestID)] = w.BotID
	}
	assert.Equal(t, map[string]string{"dsk_main": bots.PrimaryID, "dsk_b": b.ID}, owners)
}
