package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M48 端到端（计划步骤 S8）：真实的 orynd、协调宿主（沙箱里的 fakeomp）、注入的定时时钟。
// 专职 Bot 的主线用 create_thread 派出两个工作线程 → originBotId、listThreads?originBot=、fork 继承 → 待答的 worker 进
// 该 Bot 的「等你的」、主 Bot 的没有 → Bot 主线回合进行中出确认卡：立即出现（带 request 原文）、WS attention.changed，
// 作答后消失、再来一次事件 → 守门人卡与排队的卡在该 Bot 名下，拒绝后排队的亮出 → 定时口径：主 Bot 用 set_schedule 建的
// new_thread 定时进主 Bot 的「接下来」、到点跑出的线程归主 Bot；主人建的不进、跑出的线程没有归属 → 交给专职 Bot 的
// GitHub 触发进它的「接下来」 → reach：有电脑与不用电脑的 Bot 各一次，响应里没有任何密钥值，主线已加载的工具组不变 →
// Bot 经 oryn 调这两个端点被拒。
//
// fakeomp 的默认回合在提示词含 "ask"（不分大小写）时先问一个 select（id 以 ui- 开头）：工作线程靠它进 awaiting_input；
// Bot 主线收到的自动消息（回报、确认结果）里若碰巧带 "ask"（例如随机 id），calm 替它答掉，免得主线停在 fakeomp 自己的提问上。

const m48Primary = "bot_primary"

type m48Env struct {
	*stack
	clk   *schedClock
	marks string // waitfile 标记目录（协调 orb 的 HOME 内：沙箱里的 agent 读得到）

	mainA        string // 主 Bot 的主线
	botB, mainB  string // 专职 Bot（共享电脑）
	botC, mainC  string // 不用电脑的 Bot（reach 步骤建）
	w1, w2, fork string // B 派出的两个工作线程（w1 待答、w2 静止）与 w2 的 fork
}

func TestE2EM48(t *testing.T) {
	t.Setenv("FAKEOMP_FORK", "1") // 工作线程的 fakeomp 实现 fork_from
	clk := useSchedClock(t)
	s, coordDir := newM9Stack(t)
	e := &m48Env{stack: s, clk: clk}
	e.setup(t, coordDir)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"Bot派出线程的归属", e.stepOrigin},
		{"待答worker进等你的", e.stepWorker},
		{"回合中确认卡与WS事件", e.stepConfirm},
		{"守门人卡与排队", e.stepGate},
		{"定时口径", e.stepSchedules},
		{"GitHub触发", e.stepTriggers},
		{"reach不含秘密且不动工具组", e.stepReach},
		{"Bot调用被拒", e.stepDeny},
	}
	for _, st := range steps {
		ok := t.Run(st.name, func(sub *testing.T) {
			e.stack.t = sub
			defer func() { e.stack.t = t }()
			st.fn(sub)
		})
		if !ok {
			t.Fatalf("%s 失败，后续步骤依赖它，停止", st.name)
		}
	}
}

// setup：取主 Bot 的主线与协调 orb 的 HOME，在 HOME 下建 waitfile 标记目录；建专职 Bot B（缺省共享电脑）。
func (e *m48Env) setup(t *testing.T, coordDir string) {
	var main apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/assistant/main", nil, &main, 200)
	e.mainA = main.Thread.ID
	row := e.threadRow(e.mainA)
	require.NotNil(t, row.OrbID)
	home := filepath.Join(coordDir, "homes", *row.OrbID)
	require.Eventually(t, func() bool {
		fi, err := os.Stat(home)
		return err == nil && fi.IsDir()
	}, 60*time.Second, 50*time.Millisecond, "协调 orb 的 HOME 出现")
	e.marks = filepath.Join(home, ".m48-marks")
	require.NoError(t, os.Mkdir(e.marks, 0o777))
	require.NoError(t, os.Chmod(e.marks, 0o777))

	e.botB, e.mainB = e.createBot(t, "侦察兵")
	var b apigen.Bot
	e.rest("GET", "/api/v1/bots/"+e.botB, nil, &b, 200)
	assert.Equal(t, "shared", b.ComputerBinding, "专职 Bot 缺省用共享电脑")
}

// ---------------------------------------------------------------- 步骤

// 1. B 的主线（主人回合）用 create_thread 派出两个工作线程：GET /threads/{id} 的 originBotId 是 B；
// listThreads?originBot=B 只列它们，originBot=bot_primary 不列；fork 静止的那个，fork 也归 B。
func (e *m48Env) stepOrigin(t *testing.T) {
	e.prompt(e.mainB, m47HostLine("create_thread", map[string]any{"prompt": "m48 worker one: please ask me first", "title": "m48 worker one"})+"\n"+
		m47HostLine("create_thread", map[string]any{"prompt": "m48 worker two: just say hello", "title": "m48 worker two"}))
	reply := e.hostReply(t, e.mainB, "host:create_thread:")
	lines := strings.Split(reply, "\n")
	require.Len(t, lines, 2, reply)
	re := regexp.MustCompile(`"threadId":"([^"]+)"`)
	for i, l := range lines {
		require.True(t, strings.HasPrefix(l, "host:create_thread:ok:"), l)
		m := re.FindStringSubmatch(l)
		require.Len(t, m, 2, l)
		if i == 0 {
			e.w1 = m[1]
		} else {
			e.w2 = m[1]
		}
	}

	for _, id := range []string{e.w1, e.w2} {
		th := e.thread(t, id)
		require.NotNil(t, th.OriginBotID, "Bot 派出的线程记下归属：%s", id)
		assert.Equal(t, e.botB, *th.OriginBotID)
	}
	e.waitThread(e.w1, 120*time.Second, func(v threadView) bool { return v.State == threads.StateAwaitingInput })
	e.idle(e.w2)

	assert.ElementsMatch(t, []string{e.w1, e.w2}, e.listOrigin(t, e.botB), "originBot 过滤只列 B 派出的")
	for _, id := range e.listOrigin(t, m48Primary) {
		assert.NotContains(t, []string{e.w1, e.w2}, id, "主 Bot 的过滤不含 B 派出的")
	}

	var forked apigen.ThreadEnvelope
	e.rest("POST", "/api/v1/threads/"+e.w2+"/fork", map[string]any{"env": "share"}, &forked, 201)
	e.fork = forked.Thread.ID
	require.NotNil(t, forked.Thread.OriginBotID, "fork 继承源线程的归属")
	assert.Equal(t, e.botB, *forked.Thread.OriginBotID)
	require.NotNil(t, e.thread(t, e.fork).OriginBotID)
	assert.ElementsMatch(t, []string{e.w1, e.w2, e.fork}, e.listOrigin(t, e.botB))
	e.idle(e.fork)

	// 两个工作线程的回报（等你 / 静止）进 B 的主线，各开一个自动回合
	e.waitEntry(e.mainB, "[Oryn thread report · automatic] "+e.w1+" is now awaiting_input", 60*time.Second)
	e.waitEntry(e.mainB, "[Oryn thread report · automatic] "+e.w2+" is now idle", 60*time.Second)
	e.calm(t, e.mainB)
}

// 2. 待答的 w1 在 attention?botId=B 的 waiting 里（kind = worker、state = awaiting_input），主 Bot 的结果里没有；
// 静止的 w2 与 fork 不在；全部 Bot 的结果里也有它。不存在的 Bot → 404。
func (e *m48Env) stepWorker(t *testing.T) {
	var w apigen.AttentionWaiting
	require.Eventually(t, func() bool {
		ws := e.waiting(t, e.botB, apigen.AttentionWorker)
		if len(ws) == 1 {
			w = ws[0]
			return true
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "B 的等你的里出现 worker")
	assert.Equal(t, e.w1, w.ThreadID)
	assert.Equal(t, e.botB, w.BotID)
	require.NotNil(t, w.State)
	assert.Equal(t, apigen.ThreadStateAwaitingInput, *w.State)
	assert.Equal(t, "m48 worker one", w.Title)

	for _, x := range e.attention(t, m48Primary).Waiting {
		assert.NotEqual(t, e.w1, x.ThreadID, "主 Bot 的等你的里没有 B 派出的 worker")
	}
	all := e.attention(t, "")
	assert.True(t, slices.ContainsFunc(all.Waiting, func(x apigen.AttentionWaiting) bool {
		return x.Kind == apigen.AttentionWorker && x.ThreadID == e.w1 && x.BotID == e.botB
	}), "全部 Bot 的结果里有它")
	for _, x := range all.Waiting {
		assert.NotContains(t, []string{e.w2, e.fork}, x.ThreadID, "静止的线程不进等你的")
	}
	assert.Zero(t, e.attention(t, e.botB).Running[e.botB], "B 派出的都不在跑")
	assert.Equal(t, "not_found", e.restErr("GET", "/api/v1/assistant/attention?botId=bot_m48nope", nil, 404))
}

// 3. B 的主线（主人回合）调演示来源的 write_skill：出确认卡，回合停在 waitfile 上仍在进行（线程 working）。卡立即出现在
// attention?botId=B 的 waiting 里（kind = confirm、带 request 原文），WS 收到 attention.changed；主 Bot 的结果里没有。
// 主人拒绝后卡消失、再收到一次 attention.changed。
func (e *m48Env) stepConfirm(t *testing.T) {
	const name = "m48-notes"
	mark := filepath.Join(e.marks, "confirm")
	e.quietThrottle()
	ws := e.dial()
	e.send(e.mainB, m47HostLine("write_skill", map[string]any{
		"name": name, "description": "整理会议纪要", "content": "# 会议纪要\n\n按议题列出结论与负责人。", "source": "demonstration",
	})+"\nprobe waitfile "+mark)

	var w apigen.AttentionWaiting
	require.Eventually(t, func() bool {
		ws := e.waiting(t, e.botB, apigen.AttentionConfirm)
		if len(ws) == 1 && ws[0].Request != nil {
			w = ws[0]
			return true
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "确认卡出现在 B 的等你的里")
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "attention.changed" })

	assert.Equal(t, e.botB, w.BotID)
	assert.Equal(t, e.mainB, w.ThreadID)
	require.NotNil(t, w.ConfirmationID)
	require.NotNil(t, w.RequestID)
	cfm := *w.ConfirmationID
	assert.Regexp(t, `^cfm_`, cfm)
	assert.Equal(t, cfm, *w.RequestID)
	assert.NotEmpty(t, w.Title)
	req := *w.Request
	assert.Equal(t, cfm, req["id"], "request 是卡帧原文")
	assert.Equal(t, "confirm", req["method"])
	oryn, _ := req["oryn"].(map[string]any)
	assert.Equal(t, "write_skill", oryn["action"])
	assert.Equal(t, name, oryn["targetLabel"])
	msg, _ := req["message"].(string)
	assert.Contains(t, msg, "# 会议纪要", "卡面全文在 request 里")
	assert.Equal(t, apigen.ThreadStateWorking, e.thread(t, e.mainB).State, "回合还在进行：卡不靠 awaiting_input 才出现")

	for _, x := range e.attention(t, m48Primary).Waiting {
		assert.NotEqual(t, cfm, derefOr(x.ConfirmationID), "主 Bot 的等你的里没有 B 的卡")
	}
	assert.True(t, slices.ContainsFunc(e.attention(t, "").Waiting, func(x apigen.AttentionWaiting) bool {
		return derefOr(x.ConfirmationID) == cfm
	}), "全部 Bot 的结果里有它")

	// 作答（拒绝）：卡消失、再来一次事件
	_ = ws.c.CloseNow()
	e.quietThrottle()
	ws2 := e.dial()
	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": cfm, "confirmed": false})
	require.NoError(t, e.srv.Threads.UIResponse(context.Background(), e.mainB, frame))
	ws2.until(10*time.Second, func(m wsMsg) bool { return m.Type == "attention.changed" })
	require.Eventually(t, func() bool {
		return len(e.waiting(t, e.botB, apigen.AttentionConfirm)) == 0
	}, 30*time.Second, 50*time.Millisecond, "作答后卡离开等你的")
	_ = ws2.c.CloseNow()

	require.NoError(t, os.WriteFile(mark, nil, 0o644))
	require.NoError(t, os.Chmod(mark, 0o644))
	e.waitEntry(e.mainB, "[Oryn confirmation · automatic] write_skill", 30*time.Second)
	e.calm(t, e.mainB)
	var list apigen.BotSkillList
	e.rest("GET", "/api/v1/bots/"+e.botB+"/skills", nil, &list, 200)
	for _, s := range list.Skills {
		assert.NotEqual(t, name, s.Name, "拒绝了不落地")
	}
}

// 4. 守门人卡：oryn 的 testNotificationChannel 设成每次出卡（工具级 ask）。B 的主线一回合里调两次：第一张亮卡（gate，带
// select 帧原文与 reviewId），第二张排在它后面（gate_queued，只有 reviewId）；都在 B 名下，主 Bot 的结果里没有。
// 拒绝第一张 → 排队的亮成卡；再拒绝 → B 名下没有守门人项。
func (e *m48Env) stepGate(t *testing.T) {
	ctx := context.Background()
	m42 := &m42Env{stack: e.stack}
	m42.putGate(t, gate.ModeAuto, []gate.ToolRule{{Surface: gate.SurfaceOryn, Target: "testNotificationChannel", Decision: gate.ToolAsk}})

	e.send(e.mainB, m47HostLine("oryn", map[string]any{"op": "testNotificationChannel", "args": map[string]any{"id": "nch_m48first"}})+"\n"+
		m47HostLine("oryn", map[string]any{"op": "testNotificationChannel", "args": map[string]any{"id": "nch_m48second"}}))
	e.waitThread(e.mainB, 60*time.Second, func(v threadView) bool {
		text, final := lastAssistantMsg(t, e.stack, e.mainB)
		return v.State == threads.StateAwaitingInput && final && strings.HasPrefix(text, "host:oryn:")
	})
	for _, l := range strings.Split(e.hostReply(t, e.mainB, "host:oryn:"), "\n") {
		assert.True(t, strings.HasPrefix(l, "host:oryn:ok:"), "出卡或排队都只是等主人：%s", l)
	}

	var lit, queued apigen.AttentionWaiting
	require.Eventually(t, func() bool {
		g, q := e.waiting(t, e.botB, apigen.AttentionGate), e.waiting(t, e.botB, apigen.AttentionGateQueued)
		if len(g) == 1 && len(q) == 1 && g[0].Request != nil {
			lit, queued = g[0], q[0]
			return true
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "守门人卡与排队的卡出现在 B 名下")
	for _, w := range []apigen.AttentionWaiting{lit, queued} {
		assert.Equal(t, e.botB, w.BotID)
		assert.Equal(t, e.mainB, w.ThreadID)
		require.NotNil(t, w.ReviewID)
		assert.NotEmpty(t, w.Title)
		rv := m42.review(t, *w.ReviewID)
		assert.Equal(t, "testNotificationChannel", rv.Target)
		assert.Equal(t, e.botB, rv.BotID)
	}
	assert.Equal(t, "carded", m42.review(t, *lit.ReviewID).Outcome)
	assert.Equal(t, "queued", m42.review(t, *queued.ReviewID).Outcome)
	assert.Nil(t, queued.Request, "排队的卡还没有卡帧")
	require.NotNil(t, lit.RequestID)
	req := *lit.Request
	assert.Equal(t, *lit.RequestID, req["id"])
	assert.Equal(t, "select", req["method"])
	oryn, _ := req["oryn"].(map[string]any)
	assert.Equal(t, "gate_review", oryn["action"])
	assert.Equal(t, *lit.ReviewID, oryn["reviewId"])
	for _, x := range e.attention(t, m48Primary).Waiting {
		assert.NotContains(t, []apigen.AttentionWaitingKind{apigen.AttentionGate, apigen.AttentionGateQueued}, x.Kind, "主 Bot 名下没有守门人项")
	}

	// 拒绝亮着的卡：排队的亮出
	m42.answer(t, e.mainB, *lit.RequestID, "Deny")
	var next apigen.AttentionWaiting
	require.Eventually(t, func() bool {
		g, q := e.waiting(t, e.botB, apigen.AttentionGate), e.waiting(t, e.botB, apigen.AttentionGateQueued)
		if len(g) == 1 && len(q) == 0 && g[0].Request != nil && derefOr(g[0].ReviewID) == *queued.ReviewID {
			next = g[0]
			return true
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "拒绝后排队的卡亮出")
	require.NotNil(t, next.RequestID)
	m42.answer(t, e.mainB, *next.RequestID, "Deny")
	require.Eventually(t, func() bool {
		return len(e.waiting(t, e.botB, apigen.AttentionGate))+len(e.waiting(t, e.botB, apigen.AttentionGateQueued)) == 0
	}, 30*time.Second, 50*time.Millisecond, "两张都答完后 B 名下没有守门人项")

	for _, id := range []string{*lit.ReviewID, *queued.ReviewID} {
		e.waitEntry(e.mainB, "("+id+"); it was not run.", 30*time.Second)
		rv, err := e.srv.Store.Q.GetGateReview(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, "denied", rv.Outcome)
	}
	e.calm(t, e.mainB)
}

// 5. 定时口径：主 Bot 在主线用 set_schedule 建 new_thread 定时（不交给助手）→ 出现在主 Bot 的「接下来」，不在 B 的；
// 主人经 REST 建的同样定时不出现。到点（拨动注入的时钟）两个都跑：主 Bot 那个跑出的线程 originBotId = bot_primary，
// 主人那个跑出的线程没有归属。
func (e *m48Env) stepSchedules(t *testing.T) {
	const agentName, ownerName = "m48 agent digest", "m48 owner digest"
	e.prompt(e.mainA, m47HostLine("set_schedule", map[string]any{
		"action": "set", "mode": "new_thread", "name": agentName, "kind": "every", "every": "1h", "prompt": "m48 digest from the bot",
	}))
	reply := e.hostReply(t, e.mainA, "host:set_schedule:")
	require.True(t, strings.HasPrefix(reply, "host:set_schedule:ok:"), reply)
	var owner apigen.Schedule
	e.rest("POST", "/api/v1/schedules", map[string]any{
		"mode": "new_thread", "name": ownerName, "kind": "every", "every": "1h", "prompt": "m48 digest from the owner",
	}, &owner, 201)

	var agent apigen.Schedule
	var list apigen.ScheduleList
	e.rest("GET", "/api/v1/schedules", nil, &list, 200)
	for _, sc := range list.Schedules {
		if sc.Name == agentName {
			agent = sc
		}
	}
	require.NotEmpty(t, agent.ID, "set_schedule 建出了定时")
	assert.Equal(t, apigen.ScheduleCreatedByAgent, agent.CreatedBy)
	assert.False(t, agent.HandToAssistant)
	assert.Equal(t, m48Primary, agent.BotID)
	assert.Equal(t, apigen.ScheduleCreatedByUser, owner.CreatedBy)
	assert.False(t, owner.HandToAssistant)

	up := e.upcoming(t, m48Primary, apigen.AttentionSchedule)
	ids := upcomingIDs(up)
	assert.Contains(t, ids, agent.ID, "主 Bot 用 set_schedule 建的进主 Bot 的接下来")
	assert.NotContains(t, ids, owner.ID, "主人建的、没交给助手的不进")
	for _, u := range up {
		if u.ID == agent.ID {
			assert.Equal(t, m48Primary, u.BotID)
			assert.Equal(t, agentName, u.Name)
			require.NotNil(t, u.NextRunAt)
			assert.Nil(t, u.ThreadID, "new_thread 定时没有线程")
		}
	}
	assert.NotContains(t, upcomingIDs(e.upcoming(t, e.botB, apigen.AttentionSchedule)), agent.ID, "不在 B 的接下来")
	assert.NotContains(t, upcomingIDs(e.upcoming(t, "", apigen.AttentionSchedule)), owner.ID)

	e.clk.Advance(time.Hour)
	ra := e.waitRun(agent.ID, 1, "completed")
	ro := e.waitRun(owner.ID, 1, "completed")
	assert.Equal(t, "schedule", ra.Trigger, "到点跑的")
	require.NotNil(t, ra.ThreadID)
	require.NotNil(t, ro.ThreadID)
	ta := e.thread(t, *ra.ThreadID)
	require.NotNil(t, ta.OriginBotID, "主 Bot 建的定时跑出的线程归主 Bot")
	assert.Equal(t, m48Primary, *ta.OriginBotID)
	assert.Nil(t, e.thread(t, *ro.ThreadID).OriginBotID, "主人建的定时跑出的线程没有 Bot 归属")
	prim := e.listOrigin(t, m48Primary)
	assert.Contains(t, prim, *ra.ThreadID)
	assert.NotContains(t, prim, *ro.ThreadID)
}

// 6. GitHub 触发（项目直接在库里绑定一个仓库 id，不接 fakegithub，只验列表）：交给 B 的触发进 B 的「接下来」（事件、repo、
// 运行次数）；不交给助手的哪里都不进；交给主 Bot 的只在主 Bot 名下。
func (e *m48Env) stepTriggers(t *testing.T) {
	ctx := context.Background()
	var prj apigen.Project
	e.rest("POST", "/api/v1/projects", map[string]any{"name": "m48-gh"}, &prj, 201)
	_, err := e.srv.Store.DB.ExecContext(ctx, `UPDATE projects SET github_repo_id = ?, repo_url = ? WHERE id = ?`,
		48048, "https://github.com/m48/demo", prj.ID)
	require.NoError(t, err)

	mk := func(name string, hand bool, bot string) apigen.GitHubTrigger {
		body := map[string]any{"name": name, "event": "pull_request_opened", "prompt": "review the pull request", "handToAssistant": hand}
		if bot != "" {
			body["botId"] = bot
		}
		var tr apigen.GitHubTrigger
		e.rest("POST", "/api/v1/projects/"+prj.ID+"/github/triggers", body, &tr, 201)
		return tr
	}
	toB := mk("m48 pr to B", true, e.botB)
	notHanded := mk("m48 pr not handed", false, e.botB)
	toA := mk("m48 pr to primary", true, "")

	up := e.upcoming(t, e.botB, apigen.AttentionTrigger)
	require.Len(t, up, 1, "B 名下只有交给它的触发")
	u := up[0]
	assert.Equal(t, toB.ID, u.ID)
	assert.Equal(t, e.botB, u.BotID)
	assert.Equal(t, "m48 pr to B", u.Name)
	require.NotNil(t, u.Event)
	assert.Equal(t, apigen.GitHubTriggerEvent("pull_request_opened"), *u.Event)
	require.NotNil(t, u.Repo)
	assert.Equal(t, "m48/demo", *u.Repo)
	require.NotNil(t, u.ProjectID)
	assert.Equal(t, prj.ID, *u.ProjectID)
	require.NotNil(t, u.RunCount)
	assert.Zero(t, *u.RunCount)
	assert.Nil(t, u.NextRunAt, "触发没有下次运行时间")

	prim := upcomingIDs(e.upcoming(t, m48Primary, apigen.AttentionTrigger))
	assert.Equal(t, []string{toA.ID}, prim, "交给主 Bot 的只在主 Bot 名下")
	assert.NotContains(t, upcomingIDs(e.upcoming(t, "", apigen.AttentionTrigger)), notHanded.ID, "没交给助手的不进")
}

// 7. reach：B（共享电脑）与 C（不用电脑）各请求一次。先种两个密钥（env 与 proxy），整个响应里没有它们的值、只有名字；
// B 有 computer 组、C 没有任何 computer_* 且两栏说明里有 no_computer；守门人只给条数。请求前后两条主线已加载的工具组不变。
func (e *m48Env) stepReach(t *testing.T) {
	const envVal, proxyVal = "m48-env-s3cr3t-9f1c2b", "m48-proxy-s3cr3t-77ad04"
	e.rest("PUT", "/api/v1/secrets/M48_ENV_TOKEN", map[string]any{"value": envVal, "mode": "env"}, nil, 200)
	e.rest("PUT", "/api/v1/secrets/M48_PROXY_KEY", map[string]any{"value": proxyVal, "mode": "proxy", "hosts": []string{"api.m48.example"}}, nil, 200)

	e.botC, e.mainC = e.createBot(t, "写手")
	e.rest("PUT", "/api/v1/bots/"+e.botC+"/computer/binding", map[string]any{"binding": "none"}, nil, 200)

	// 两条主线各加载工具组（主人回合）
	groups := map[string]string{}
	for _, id := range []string{e.mainB, e.mainC} {
		e.calm(t, id)
		e.prompt(id, m47HostLine("load_tools", map[string]any{"groups": []string{"schedules", "files"}}))
		reply := e.hostReply(t, id, "host:load_tools:")
		require.True(t, strings.HasPrefix(reply, "host:load_tools:ok:"), reply)
		row := e.threadRow(id)
		require.NotNil(t, row.ToolGroups, "load_tools 记下了组")
		require.Contains(t, *row.ToolGroups, "schedules")
		groups[id] = *row.ToolGroups
	}

	reach := func(bot string) (apigen.BotReach, string) {
		var raw json.RawMessage
		e.rest("GET", "/api/v1/bots/"+bot+"/reach", nil, &raw, 200)
		var r apigen.BotReach
		require.NoError(t, json.Unmarshal(raw, &r))
		return r, string(raw)
	}
	rb, rawB := reach(e.botB)
	rc, rawC := reach(e.botC)

	for _, raw := range []string{rawB, rawC} {
		assert.NotContains(t, raw, envVal, "响应里没有密钥值")
		assert.NotContains(t, raw, proxyVal, "响应里没有密钥值")
	}
	for _, r := range []apigen.BotReach{rb, rc} {
		assert.Contains(t, r.Secrets.EnvNames, "M48_ENV_TOKEN")
		assert.Contains(t, r.Secrets.Names, "M48_PROXY_KEY")
		assert.Equal(t, apigen.AssistantGateMode("auto"), r.Gate.Mode)
		assert.Equal(t, 1, r.Gate.RuleCounts.Ask, "守门人只给条数")
		require.NotEmpty(t, r.ToolGroups)
		assert.Equal(t, "core", r.ToolGroups[0].Name)
		assert.True(t, r.ToolGroups[0].LoadedByDefault)
		for _, g := range r.ToolGroups[1:] {
			assert.False(t, g.LoadedByDefault, "按需组 %s 不是缺省加载的", g.Name)
		}
	}
	assert.NotContains(t, rawB, "testNotificationChannel", "不给规则明细")

	assert.Equal(t, e.botB, rb.BotID)
	require.NotNil(t, rb.Computer.Binding)
	assert.Equal(t, "shared", *rb.Computer.Binding)
	assert.Contains(t, reachGroupNames(rb), "computer", "有电脑的 Bot 有 computer 组")
	assert.NotContains(t, reachRuleKeys(rb.Enforced), apigen.ReachNoComputer)
	assert.Contains(t, reachRuleKeys(rb.Advisory), apigen.ReachComputerActions)

	assert.Equal(t, e.botC, rc.BotID)
	require.NotNil(t, rc.Computer.Binding)
	assert.Equal(t, "none", *rc.Computer.Binding)
	assert.NotContains(t, reachGroupNames(rc), "computer")
	for _, g := range rc.ToolGroups {
		for _, n := range g.Tools {
			assert.False(t, strings.HasPrefix(n, "computer_"), "不用电脑的 Bot 没有 %s", n)
		}
	}
	assert.Contains(t, reachRuleKeys(rc.Enforced), apigen.ReachNoComputer)
	assert.NotContains(t, reachRuleKeys(rc.Advisory), apigen.ReachComputerActions)

	for id, before := range groups {
		row := e.threadRow(id)
		require.NotNil(t, row.ToolGroups, "reach 不清空主线已加载的组：%s", id)
		assert.Equal(t, before, *row.ToolGroups, "reach 前后主线已加载的组不变：%s", id)
	}
}

// 8. Bot 经 oryn 调 getAssistantAttention 与 getBotReach：都被拒（not available），主人照常读得到。
func (e *m48Env) stepDeny(t *testing.T) {
	e.calm(t, e.mainB)
	e.prompt(e.mainB, m47HostLine("oryn", map[string]any{"op": "getAssistantAttention", "args": map[string]any{"botId": e.botB}})+"\n"+
		m47HostLine("oryn", map[string]any{"op": "getBotReach", "args": map[string]any{"id": e.botB}}))
	lines := strings.Split(e.hostReply(t, e.mainB, "host:oryn:error:"), "\n")
	require.Len(t, lines, 2, lines)
	for i, op := range []string{"getAssistantAttention", "getBotReach"} {
		assert.True(t, strings.HasPrefix(lines[i], "host:oryn:error:"), lines[i])
		assert.Contains(t, lines[i], op+" is not available to you", lines[i])
	}
	e.rest("GET", "/api/v1/assistant/attention?botId="+e.botB, nil, nil, 200)
	e.rest("GET", "/api/v1/bots/"+e.botB+"/reach", nil, nil, 200)
}

// ---------------------------------------------------------------- 辅助

// createBot 经 REST 建专职 Bot，返回它的 id 与主线。
func (e *m48Env) createBot(t *testing.T, name string) (string, string) {
	t.Helper()
	var created apigen.BotCreated
	e.rest("POST", "/api/v1/bots", map[string]any{"name": name, "persona": name + "。"}, &created, 201)
	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+created.Bot.ID+"/main", nil, &mb, 200)
	return created.Bot.ID, mb.Thread.ID
}

func (e *m48Env) thread(t *testing.T, id string) apigen.Thread {
	t.Helper()
	var th apigen.Thread
	e.rest("GET", "/api/v1/threads/"+id, nil, &th, 200)
	return th
}

// listOrigin 返回 listThreads?originBot=bot 的线程 id。
func (e *m48Env) listOrigin(t *testing.T, bot string) []string {
	t.Helper()
	var list apigen.ThreadList
	e.rest("GET", "/api/v1/threads?originBot="+bot, nil, &list, 200)
	out := []string{}
	for _, th := range list.Threads {
		require.NotNil(t, th.OriginBotID, "过滤结果都带归属：%s", th.ID)
		assert.Equal(t, bot, *th.OriginBotID)
		out = append(out, th.ID)
	}
	return out
}

func (e *m48Env) attention(t *testing.T, bot string) apigen.AssistantAttention {
	t.Helper()
	p := "/api/v1/assistant/attention"
	if bot != "" {
		p += "?botId=" + bot
	}
	var a apigen.AssistantAttention
	e.rest("GET", p, nil, &a, 200)
	return a
}

// waiting 返回 bot 名下 kind 类的「等你的」项（bot 为空 = 全部 Bot）。
func (e *m48Env) waiting(t *testing.T, bot string, kind apigen.AttentionWaitingKind) []apigen.AttentionWaiting {
	t.Helper()
	var out []apigen.AttentionWaiting
	for _, w := range e.attention(t, bot).Waiting {
		if w.Kind == kind {
			out = append(out, w)
		}
	}
	return out
}

// upcoming 返回 bot 名下 kind 类的「接下来」项（bot 为空 = 全部 Bot）。
func (e *m48Env) upcoming(t *testing.T, bot string, kind apigen.AttentionUpcomingKind) []apigen.AttentionUpcoming {
	t.Helper()
	var out []apigen.AttentionUpcoming
	for _, u := range e.attention(t, bot).Upcoming {
		if u.Kind == kind {
			out = append(out, u)
		}
	}
	return out
}

func upcomingIDs(us []apigen.AttentionUpcoming) []string {
	out := []string{}
	for _, u := range us {
		out = append(out, u.ID)
	}
	return out
}

func reachGroupNames(r apigen.BotReach) []string {
	var out []string
	for _, g := range r.ToolGroups {
		out = append(out, g.Name)
	}
	return out
}

func reachRuleKeys(rs []apigen.BotReachRule) []apigen.BotReachRuleKey {
	var out []apigen.BotReachRuleKey
	for _, r := range rs {
		out = append(out, r.Key)
	}
	return out
}

func derefOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// quietThrottle 等过 attention.changed 的一个节流间隔：此前排下的补发已经发出，之后新连上的连接收到的事件只来自之后的变化。
func (e *m48Env) quietThrottle() {
	time.Sleep(1200 * time.Millisecond)
}

// hostReply 返回线程里最后一条以 prefix 开头的 assistant 文本（剧本回合的结果）：回报等自动消息可能紧接着另起回合，
// 所以不取最后一条回复。
func (e *m48Env) hostReply(t *testing.T, threadID, prefix string) string {
	t.Helper()
	rows, err := e.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: threadID, AfterSeq: 0, Limit: 5000})
	require.NoError(t, err)
	out := ""
	for _, r := range rows {
		var p struct {
			Message *struct {
				Role    string `json:"role"`
				Content []struct {
					Type, Text string
				} `json:"content"`
			} `json:"message"`
		}
		if r.Type != "message" || json.Unmarshal(r.Payload, &p) != nil || p.Message == nil || p.Message.Role != "assistant" {
			continue
		}
		var parts []string
		for _, c := range p.Message.Content {
			if c.Type == "text" {
				parts = append(parts, c.Text)
			}
		}
		if text := strings.Join(parts, "\n"); strings.HasPrefix(text, prefix) {
			out = text
		}
	}
	require.NotEmpty(t, out, "线程 %s 没有以 %q 开头的回复", threadID, prefix)
	return out
}

// calm 等线程静止：回合结束、结束回合的回复已入库、且是对最后一条 user 消息的回复（自动消息排队时另起回合，只看 idle
// 会落在它开始之前）。途中 fakeomp 自己的提问（id 以 ui- 开头）替它答掉；控制面的卡不碰。
func (e *m48Env) calm(t *testing.T, threadID string) {
	t.Helper()
	m42 := &m42Env{stack: e.stack}
	deadline := time.Now().Add(90 * time.Second)
	for {
		for _, f := range m42.pendingUI(t, threadID) {
			var req struct{ ID, Method string }
			if json.Unmarshal(f, &req) == nil && req.Method == "select" && strings.HasPrefix(req.ID, "ui-") {
				m42.answer(t, threadID, req.ID, "alpha")
			}
		}
		var v threadView
		e.rest("GET", "/api/v1/threads/"+threadID, nil, &v, 200)
		reply, final := lastAssistantMsg(t, e.stack, threadID)
		users := e.userTexts(threadID)
		answered := false
		if len(users) > 0 {
			last := users[len(users)-1]
			if strings.Contains(last, "hosttool ") || strings.Contains(last, "probe ") {
				// 剧本回合的回复每步一行 host:… / probe:…
				answered = strings.HasPrefix(reply, "host:") || strings.HasPrefix(reply, "probe:")
			} else {
				answered = strings.Contains(reply, "You said: "+firstLine(last))
			}
		}
		if v.State == threads.StateIdle && (len(users) == 0 || final && answered) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("线程 %s 没有静下来（%+v，回复 %q，user 消息 %q）", threadID, v, reply, users)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}
