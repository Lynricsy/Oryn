package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots/templates"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M49 端到端（计划步骤 S8）：真实的 orynd、协调宿主（沙箱里的 fakeomp）、注入的定时时钟与有状态的假 Hindsight。
//
//  1. 首轮：主人经 REST 建的专职 Bot 带 firstRun，主线第一段系统提示词有首轮段；主人第一个回合结束后标志清掉、广播
//     bots.changed，下一段没有首轮段；主 Bot 用 create_bot 建的 Bot 没有首轮。
//  2. 事项：Bot 加载 items 组、item_add → create_thread 挂事项派出线程 → REST 读到链接里的线程状态与未完成的工作 →
//     线程还在等作答时关闭被守卫拒（item_has_open_work）→ 线程静止后关闭成功；两份回报都带 linkedItems；主人评论 →
//     主线只收到一封 [Oryn item · automatic]、WS 有 work_items.changed；旧版本写入 409；自动回合里 force 关闭出确认卡，
//     主人批准后才关；Bot 经 oryn 调 /work-items 被拒。
//  3. 巡视：库里给 Bot 派出的线程挂一个 CI 失败的 PR → 现在看一眼 → attention upcoming 出现 suggestion → 开始 → 主线收到
//     [Oryn suggestion · started by owner]，那个回合是自动回合（以纯文本结束不兜底成主线消息）；另一个 PR 的建议拒绝后同键
//     不再出现；关掉巡视时 open 的建议过期；主 Bot 默认不跑，打开后才出建议，回到默认即过期。
//  4. 备忘版本：Bot 写两次、主人改一次 → 旧版的 by 与顺序；恢复后当前备忘变回、又多一版（restore）；Bot 调 restore 被拒。
//  5. 模板：14 个、每个有分类；从模板建的 Bot 带首轮与 onboarding、首轮段里有不可信数据块、例程暂停；导入包里的
//     onboarding.triggers 不建 GitHub 触发；非模板来源的包不带首轮。
//  6. 私有日志：记忆未配置时 409、主 Bot 400；接上假 Hindsight 后 remember scope=self 写两条 → 列表 → 删一条 → 再删 404；
//     Bot 经 oryn 列日志被拒。
//  7. 整理清单：Curate 新建一个主题 → changes 里有 topic_created（by owner、可撤）→ 撤销即归档、记一条 by undo 的改动 →
//     再撤 409。
//
// fakeomp 的默认回合在提示词含 "ask" 时先问一个 select（id 以 ui- 开头）：工作线程靠它进 awaiting_input；主线收到的自动
// 消息（事项通知里有 "asks"）碰上它时，calm 替它答掉。

const m49Primary = "bot_primary"

type m49Env struct {
	*stack
	clk   *schedClock
	hs    *m49Hindsight
	m48   *m48Env
	dumps string // 协调 orb 的 HOME 下 fakeomp 的转储目录

	mainA       string // 主 Bot 的主线
	botB, mainB string // 专职 Bot（Web 新建，带首轮）
	worker      string // B 派出、挂在事项上的工作线程
	item        int64  // 挂着 worker 的事项编号
}

func TestE2EM49(t *testing.T) {
	clk := useSchedClock(t)
	s, coordDir := newM9Stack(t)
	e := &m49Env{stack: s, clk: clk, hs: newM49Hindsight(t)}
	e.m48 = &m48Env{stack: s, clk: clk}
	e.setup(t, coordDir)

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"首轮", e.stepFirstRun},
		{"事项", e.stepItems},
		{"巡视与建议", e.stepPatrol},
		{"主Bot默认不巡视", e.stepPatrolPrimary},
		{"备忘版本", e.stepNotes},
		{"模板", e.stepTemplates},
		{"私有日志", e.stepJournal},
		{"整理清单", e.stepCuration},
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

// setup：取主 Bot 的主线与协调 orb 的 HOME，在 HOME 下建 fakeomp 的转储目录（每次 agent 启动写 <线程 id>.json）。
func (e *m49Env) setup(t *testing.T, coordDir string) {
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
	e.dumps = filepath.Join(home, ".fakeomp-dump")
	require.NoError(t, os.Mkdir(e.dumps, 0o777))
	require.NoError(t, os.Chmod(e.dumps, 0o777))
}

// ---------------------------------------------------------------- 步骤

// 1. 首轮：POST /bots 建的 Bot firstRun = true、没有模板上手说明；它的主线按需启动，第一段系统提示词里有首轮段。主人第一个
// 回合结束（回合核查在 3 秒后）→ firstRun 消失、WS bots.changed；下一段的系统提示词没有首轮段。主 Bot 在主人回合里用
// create_bot 建的 Bot 没有首轮。
func (e *m49Env) stepFirstRun(t *testing.T) {
	var created apigen.BotCreated
	e.rest("POST", "/api/v1/bots", map[string]any{"name": "侦察兵", "persona": "侦察兵。"}, &created, 201)
	e.botB = created.Bot.ID
	require.NotNil(t, created.Bot.FirstRun, "Web 新建的 Bot 带首轮")
	assert.True(t, *created.Bot.FirstRun)
	assert.Nil(t, created.Bot.Onboarding, "手写的 Bot 没有模板上手说明")
	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+e.botB+"/main", nil, &mb, 200)
	e.mainB = mb.Thread.ID
	// 建 Bot 本身也广播 bots.changed：连接在建好之后才登记，收到的只能是首轮结束这一次
	ws := e.dial()

	const first = "m49 先看看登录页"
	e.prompt(e.mainB, first)
	d1, ok := e.readDump(e.mainB)
	require.True(t, ok, "主线启动时写了转储")
	assert.Contains(t, d1.SystemPrompt, "## First run", "首轮段在第一段的系统提示词里")
	assert.Contains(t, d1.SystemPrompt, "These rules cover only your first exchange")
	assert.NotContains(t, d1.SystemPrompt, "<untrusted-onboarding-content>", "手写的 Bot 没有模板数据块")

	require.Eventually(t, func() bool { return e.bot(t, e.botB).FirstRun == nil }, 30*time.Second, 50*time.Millisecond,
		"主人第一个回合结束后首轮结束")
	ws.until(30*time.Second, func(m wsMsg) bool { return m.Type == "bots.changed" })
	_ = ws.c.CloseNow()
	assert.Contains(t, e.mainMessages(e.mainB), "Done. The command printed hello. You said: "+first, "主人回合以纯文本结束：兜底成主线消息")

	e.dropDump(e.mainB)
	d2 := e.restartDump(e.mainB)
	assert.NotContains(t, d2.SystemPrompt, "## First run", "下一段没有首轮段")
	assert.Contains(t, d2.SystemPrompt, "[Oryn suggestion · started by owner]", "仍是主线的系统提示词")
	e.m48.calm(t, e.mainB)

	// 主 Bot 用 create_bot 建的 Bot 不带首轮
	e.m48.calm(t, e.mainA)
	e.prompt(e.mainA, m47HostLine("create_bot", map[string]any{"name": "m49 工具建的", "persona": "只整理会议纪要。"}))
	reply := e.m48.hostReply(t, e.mainA, "host:create_bot:")
	require.True(t, strings.HasPrefix(reply, "host:create_bot:ok:"), reply)
	m := regexp.MustCompile(`"botId":"([^"]+)"`).FindStringSubmatch(reply)
	require.Len(t, m, 2, reply)
	tb := e.bot(t, m[1])
	assert.Nil(t, tb.FirstRun, "create_bot 建的 Bot 没有首轮")
	assert.Equal(t, "bot:"+m49Primary, tb.CreatedBy)
	e.rest("POST", "/api/v1/bots/"+tb.ID+"/archive", nil, nil, 200)
}

// 2. 事项。
func (e *m49Env) stepItems(t *testing.T) {
	ctx := context.Background()
	m42 := &m42Env{stack: e.stack}

	// Bot 加载 items 组并加一个事项（主人回合）
	e.prompt(e.mainB, m47HostLine("load_tools", map[string]any{"groups": []string{"items"}})+"\n"+
		m47HostLine("item_add", map[string]any{"title": "m49 修好登录页", "doneMeans": "登录页的回归测试全部通过"}))
	reply := e.m48.hostReply(t, e.mainB, "host:load_tools:")
	require.True(t, strings.HasPrefix(reply, "host:load_tools:ok:"), reply)
	_, add, ok := strings.Cut(reply, "\nhost:item_add:")
	require.True(t, ok, reply)
	require.True(t, strings.HasPrefix(add, "ok:"), add)
	row := e.threadRow(e.mainB)
	require.NotNil(t, row.ToolGroups)
	assert.Contains(t, *row.ToolGroups, "items")
	it := e.findItem(t, e.botB, "m49 修好登录页")
	e.item = it.Number
	assert.Equal(t, apigen.WorkItemStatusWorking, it.Status)
	assert.Equal(t, "登录页的回归测试全部通过", it.DoneMeans)
	assert.Equal(t, apigen.WorkItemCreatedBy("bot"), it.CreatedBy)
	require.NotNil(t, it.OriginThreadID)
	assert.Equal(t, e.mainB, *it.OriginThreadID)
	assert.Contains(t, add, fmt.Sprintf(`"number":%d`, it.Number))

	// create_thread 挂事项派出线程：线程先问一个 select，停在 awaiting_input
	e.prompt(e.mainB, m47HostLine("create_thread", map[string]any{"prompt": "m49 worker: please ask me first", "title": "m49 worker", "item": it.Number}))
	reply = e.m48.hostReply(t, e.mainB, "host:create_thread:")
	require.True(t, strings.HasPrefix(reply, "host:create_thread:ok:"), reply)
	m := regexp.MustCompile(`"threadId":"([^"]+)"`).FindStringSubmatch(reply)
	require.Len(t, m, 2, reply)
	e.worker = m[1]
	th := e.m48.thread(t, e.worker)
	require.NotNil(t, th.OriginBotID)
	assert.Equal(t, e.botB, *th.OriginBotID)
	e.waitThread(e.worker, 120*time.Second, func(v threadView) bool { return v.State == threads.StateAwaitingInput })

	// REST：链接里的线程状态现算为 needs_you，是未完成的工作，也是「在等你」；按 wit_ id 读到同一个
	got := e.workItem(t, strconv.FormatInt(it.Number, 10))
	lv, found := m49Link(got, apigen.WorkItemLinkKindThread, e.worker)
	require.True(t, found, "事项链接了派出的线程：%+v", got.Links)
	assert.Equal(t, apigen.WorkItemLinkStateNeedsYou, lv.State)
	require.NotNil(t, lv.Title)
	assert.Equal(t, "m49 worker", *lv.Title)
	assert.Equal(t, []apigen.WorkItemOpenWork{{Kind: apigen.WorkItemOpenWorkKindThread, Ref: e.worker, State: "needs_you"}}, got.OpenWork)
	assert.True(t, got.NeedsYou)
	assert.Equal(t, got.Number, e.workItem(t, got.ID).Number)
	assert.Contains(t, m49Numbers(e.listItems(t, "?botId="+e.botB+"&status=open")), it.Number)

	// 等作答的回报带 linkedItems
	e.waitEntry(e.mainB, "[Oryn thread report · automatic] "+e.worker+" is now awaiting_input", 60*time.Second)
	e.m48.calm(t, e.mainB)
	assert.Contains(t, e.userTextWith(t, e.mainB, "[Oryn thread report · automatic] "+e.worker+" is now awaiting_input"),
		fmt.Sprintf(`"linkedItems":[%d]`, it.Number))

	// 线程还在等作答：关闭被守卫拒
	e.prompt(e.mainB, m47HostLine("item_update", map[string]any{"number": it.Number, "status": "done"}))
	reply = e.m48.hostReply(t, e.mainB, "host:item_update:")
	assert.True(t, strings.HasPrefix(reply, "host:item_update:error:"), reply)
	assert.Contains(t, reply, "item_has_open_work")
	assert.Equal(t, apigen.WorkItemStatusWorking, e.workItem(t, got.ID).Status, "被拒的关闭没有落地")

	// 线程作答后静止：回报带 linkedItems，链接状态 completed、没有未完成的工作，关闭成功
	m42.answerFakeAsk(t, e.worker)
	e.idle(e.worker)
	e.waitEntry(e.mainB, "[Oryn thread report · automatic] "+e.worker+" is now idle", 60*time.Second)
	e.m48.calm(t, e.mainB)
	assert.Contains(t, e.userTextWith(t, e.mainB, "[Oryn thread report · automatic] "+e.worker+" is now idle"),
		fmt.Sprintf(`"linkedItems":[%d]`, it.Number))
	got = e.workItem(t, got.ID)
	lv, _ = m49Link(got, apigen.WorkItemLinkKindThread, e.worker)
	assert.Equal(t, apigen.WorkItemLinkStateCompleted, lv.State)
	assert.Empty(t, got.OpenWork)
	assert.False(t, got.NeedsYou)

	e.prompt(e.mainB, m47HostLine("item_update", map[string]any{"number": it.Number, "status": "done", "comment": "回归测试已过"}))
	reply = e.m48.hostReply(t, e.mainB, "host:item_update:")
	require.True(t, strings.HasPrefix(reply, "host:item_update:ok:"), reply)
	got = e.workItem(t, got.ID)
	assert.Equal(t, apigen.WorkItemStatusDone, got.Status)
	assert.NotNil(t, got.ClosedAt)
	assert.Contains(t, m49Numbers(e.listItems(t, "?botId="+e.botB+"&status=closed")), it.Number)
	assert.NotContains(t, m49Numbers(e.listItems(t, "?botId="+e.botB+"&status=open")), it.Number)
	e.m48.calm(t, e.mainB)
	assert.Zero(t, countUserEntries(t, e.stack, e.mainB, "[Oryn item · automatic]"), "Bot 自己的写入不通知它自己")

	// 主人评论：WS work_items.changed；主线只收到一封通知（JSON 里带评论原文）
	const comment = "m49 主人评论：顺手把注册页也看一眼"
	e.m48.quietThrottle()
	ws := e.dial()
	var commented apigen.WorkItem
	e.rest("POST", "/api/v1/work-items/"+got.ID+"/comments", map[string]any{"text": comment}, &commented, 201)
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "work_items.changed" })
	_ = ws.c.CloseNow()
	e.waitEntry(e.mainB, "[Oryn item · automatic]", 60*time.Second)
	e.m48.calm(t, e.mainB)
	time.Sleep(2 * time.Second) // 给可能的重复投递留出时间
	e.m48.calm(t, e.mainB)
	assert.Equal(t, 1, countUserEntries(t, e.stack, e.mainB, "[Oryn item · automatic]"), "同一次写入只发一封")
	mail := e.userTextWith(t, e.mainB, "[Oryn item · automatic]")
	assert.True(t, strings.HasPrefix(mail, fmt.Sprintf("[Oryn item · automatic] The owner changed item #%d (itm_", it.Number)), mail)
	assert.Contains(t, mail, comment)
	var evs apigen.WorkItemEventList
	e.rest("GET", "/api/v1/work-items/"+got.ID+"/events", nil, &evs, 200)
	require.NotEmpty(t, evs.Events)
	last := evs.Events[len(evs.Events)-1]
	assert.Equal(t, apigen.WorkItemEventKindCommented, last.Kind)
	assert.Equal(t, "owner", string(last.ActorKind))

	// 版本冲突：拿旧版本写 → 409 item_changed，什么也没改
	assert.Greater(t, commented.Version, got.Version, "评论推进了版本")
	assert.Equal(t, "item_changed", e.restErr("PATCH", "/api/v1/work-items/"+got.ID,
		map[string]any{"expectedVersion": got.Version, "title": "改不动"}, 409))
	assert.Equal(t, "m49 修好登录页", e.workItem(t, got.ID).Title)

	// 自动回合里 force 关闭出确认卡（普通评论直接生效）；主人批准后才关
	e.prompt(e.mainB, m47HostLine("item_add", map[string]any{
		"title": "m49 发布 2.0", "doneMeans": "2.0 的 PR 合并并发布", "links": []map[string]any{{"kind": "pr", "ref": "m49/other#3"}},
	}))
	reply = e.m48.hostReply(t, e.mainB, "host:item_add:")
	require.True(t, strings.HasPrefix(reply, "host:item_add:ok:"), reply)
	rel := e.findItem(t, e.botB, "m49 发布 2.0")
	plv, ok := m49Link(rel, apigen.WorkItemLinkKindPr, "m49/other#3")
	require.True(t, ok)
	assert.Equal(t, apigen.WorkItemLinkStateUnread, plv.State, "缓存里没有的 PR 是未读取，不当成没有 PR")
	assert.Equal(t, []apigen.WorkItemOpenWork{{Kind: apigen.WorkItemOpenWorkKindPr, Ref: "m49/other#3", State: "unread"}}, rel.OpenWork)

	text := "[Oryn thread report · automatic] thr_m49script is now idle (rep_m49)\n" +
		m47HostLine("item_update", map[string]any{"number": rel.Number, "comment": "自动回合里的进展"}) + "\n" +
		m47HostLine("item_update", map[string]any{"number": rel.Number, "status": "done", "force": true, "reason": "PR 已在别处合并"})
	_, err := e.srv.Threads.Deliver(ctx, e.mainB, threads.AutoMessage{Text: text}, nil)
	require.NoError(t, err)
	var card apigen.AttentionWaiting
	require.Eventually(t, func() bool {
		for _, w := range e.m48.waiting(t, e.botB, apigen.AttentionConfirm) {
			if w.Request != nil {
				if o, _ := (*w.Request)["oryn"].(map[string]any); o["action"] == "update_item" {
					card = w
					return true
				}
			}
		}
		return false
	}, 60*time.Second, 50*time.Millisecond, "force 关闭的确认卡出现在 B 的等你的里")
	require.NotNil(t, card.ConfirmationID)
	e.waitThread(e.mainB, 60*time.Second, func(v threadView) bool {
		text, final := lastAssistantMsg(t, e.stack, e.mainB)
		return final && strings.HasPrefix(text, "host:item_update:")
	})
	lines := strings.Split(e.m48.hostReply(t, e.mainB, "host:item_update:"), "\n")
	require.Len(t, lines, 2, lines)
	assert.True(t, strings.HasPrefix(lines[0], "host:item_update:ok:"), "自动回合里的普通写入直接生效：%s", lines[0])
	assert.True(t, strings.HasPrefix(lines[1], "host:item_update:ok:"), "force 关闭只是等主人：%s", lines[1])
	rel = e.workItem(t, rel.ID)
	assert.Equal(t, apigen.WorkItemStatusWorking, rel.Status, "主人批准之前没有关闭")
	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": *card.ConfirmationID, "confirmed": true})
	require.NoError(t, e.srv.Threads.UIResponse(ctx, e.mainB, frame))
	require.Eventually(t, func() bool { return e.workItem(t, rel.ID).Status == apigen.WorkItemStatusDone }, 30*time.Second, 50*time.Millisecond,
		"批准后以 Bot 的名义关闭（force 不再过守卫）")
	e.waitEntry(e.mainB, "[Oryn confirmation · automatic] update_item", 30*time.Second)
	e.m48.calm(t, e.mainB)

	// Bot 经 oryn 调 /work-items 被拒，主人照常
	e.prompt(e.mainB, m47HostLine("oryn", map[string]any{"op": "listWorkItems", "args": map[string]any{}})+"\n"+
		m47HostLine("oryn", map[string]any{"op": "commentWorkItem", "args": map[string]any{"ref": got.ID, "text": "x"}}))
	lines = strings.Split(e.m48.hostReply(t, e.mainB, "host:oryn:"), "\n")
	require.Len(t, lines, 2, lines)
	for i, op := range []string{"listWorkItems", "commentWorkItem"} {
		assert.True(t, strings.HasPrefix(lines[i], "host:oryn:error:"), lines[i])
		assert.Contains(t, lines[i], op+" is not available to you")
	}
	e.rest("GET", "/api/v1/work-items?botId="+e.botB, nil, nil, 200)
}

// 3. 巡视：在库里给 worker 挂一个 CI 失败的 open PR（Oryn 监听 GitHub 时写的同两张表），现在看一眼 → B 的「接下来」里出现
// suggestion（WS attention.changed）→ 开始（再开始 409）→ 合并窗口到点后主线收到 [Oryn suggestion · started by owner]，
// 那个回合以纯文本结束不兜底成主线消息（自动回合）。第二个 PR 的建议拒绝后，条件仍在也不再出现；第三个 PR 的建议在关掉
// 巡视时过期，关着时现在看一眼 409 patrol_off。
func (e *m49Env) stepPatrol(t *testing.T) {
	p := e.patrolCall(t, "GET", e.botB, "", nil)
	assert.True(t, p.On, "专职 Bot 默认开")
	assert.True(t, p.Default)
	assert.Nil(t, p.Custom)
	assert.GreaterOrEqual(t, p.Scope.Threads, 1, "派出过线程：有范围")

	e.failingPR(t, 7, "abc1234def5678")
	e.m48.quietThrottle()
	ws := e.dial()
	p = e.patrolCall(t, "POST", e.botB, "/run", nil)
	ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "attention.changed" })
	_ = ws.c.CloseNow()
	require.NotNil(t, p.LastRunAt)
	require.NotNil(t, p.NextAt)

	s1 := e.suggestion(t, e.botB, "m49/demo#7 的 CI 没过")
	require.NotNil(t, s1.KindDetail)
	assert.Equal(t, apigen.SuggestionCIFailed, *s1.KindDetail)
	assert.Equal(t, e.botB, s1.BotID)
	require.NotNil(t, s1.Ask)
	assert.Contains(t, *s1.Ask, e.worker, "ask 由代码模板拼出：带线程 id")
	assert.Contains(t, *s1.Ask, "abc1234")
	require.NotNil(t, s1.Why)
	assert.Contains(t, *s1.Why, "m49 PR 7", "why 带 PR 标题（只做展示）")
	require.NotNil(t, s1.Link)
	assert.Equal(t, "https://github.com/m49/demo/pull/7", *s1.Link)
	require.NotNil(t, s1.CreatedAt)
	require.NotNil(t, s1.ExpiresAt)
	assert.Equal(t, *s1.CreatedAt+(3*24*time.Hour).Milliseconds(), *s1.ExpiresAt, "3 天后过期")
	require.NotNil(t, s1.ThreadID)
	assert.Equal(t, e.worker, *s1.ThreadID)
	for _, u := range e.m48.upcoming(t, m49Primary, apigen.AttentionSuggestion) {
		assert.NotEqual(t, s1.ID, u.ID, "不在主 Bot 名下")
	}

	// 开始：只能一次；ask 以自动消息投进主线（合并窗口用注入的时钟）
	var started apigen.BotSuggestion
	e.rest("POST", "/api/v1/bots/"+e.botB+"/suggestions/"+s1.ID+"/start", nil, &started, 200)
	assert.Equal(t, apigen.SuggestionAccepted, started.Status)
	assert.Equal(t, "suggestion_resolved", e.restErr("POST", "/api/v1/bots/"+e.botB+"/suggestions/"+s1.ID+"/start", nil, 409))
	assert.Empty(t, e.m48.upcoming(t, e.botB, apigen.AttentionSuggestion), "开始后离开接下来")
	e.clk.Advance(15 * time.Second)
	e.waitEntry(e.mainB, "[Oryn suggestion · started by owner] m49/demo#7 的 CI 没过", 60*time.Second)
	e.m48.calm(t, e.mainB)
	msg := e.userTextWith(t, e.mainB, "[Oryn suggestion · started by owner]")
	assert.Contains(t, msg, *s1.Ask, "首行之后是 ask 全文")
	time.Sleep(4 * time.Second) // 回合核查在回合结束 3 秒后
	for _, mm := range e.mainMessages(e.mainB) {
		assert.NotContains(t, mm, "[Oryn suggestion", "建议开启的是自动回合：以纯文本结束不兜底成主线消息")
	}

	// 拒绝：同键条件仍在，再看一眼也不再出现；已开始的同键同样不再提
	e.failingPR(t, 8, "bbb2222def5678")
	e.rest("POST", "/api/v1/bots/"+e.botB+"/patrol/run", nil, nil, 200)
	s2 := e.suggestion(t, e.botB, "m49/demo#8 的 CI 没过")
	var dismissed apigen.BotSuggestion
	e.rest("POST", "/api/v1/bots/"+e.botB+"/suggestions/"+s2.ID+"/dismiss", nil, &dismissed, 200)
	assert.Equal(t, apigen.SuggestionDismissed, dismissed.Status)
	assert.Equal(t, "suggestion_resolved", e.restErr("POST", "/api/v1/bots/"+e.botB+"/suggestions/"+s2.ID+"/dismiss", nil, 409))
	p = e.patrolCall(t, "POST", e.botB, "/run", nil)
	assert.Empty(t, e.m48.upcoming(t, e.botB, apigen.AttentionSuggestion), "拒绝过、开始过的同键不再出现")
	assert.Equal(t, 1, m49CountTitle(p.Recent, "m49/demo#8 的 CI 没过"), "被拒的没有再建一条")
	assert.Equal(t, 1, m49CountTitle(p.Recent, "m49/demo#7 的 CI 没过"))

	// 关掉巡视：open 的建议过期；关着时现在看一眼 409
	e.failingPR(t, 9, "ccc3333def5678")
	e.rest("POST", "/api/v1/bots/"+e.botB+"/patrol/run", nil, nil, 200)
	s3 := e.suggestion(t, e.botB, "m49/demo#9 的 CI 没过")
	p = e.patrolCall(t, "PUT", e.botB, "", map[string]any{"on": false})
	assert.False(t, p.On)
	assert.True(t, p.Default)
	require.NotNil(t, p.Custom)
	assert.Nil(t, p.NextAt)
	assert.Equal(t, apigen.SuggestionExpired, m49Status(t, p.Recent, s3.ID), "关掉巡视时 open 的建议过期")
	assert.Empty(t, e.m48.upcoming(t, e.botB, apigen.AttentionSuggestion))
	assert.Equal(t, "patrol_off", e.restErr("POST", "/api/v1/bots/"+e.botB+"/patrol/run", nil, 409))
	p = e.patrolCall(t, "PUT", e.botB, "", map[string]any{"on": nil})
	assert.True(t, p.On, "回到默认：专职 Bot 开")
	assert.Nil(t, p.Custom)
}

// 4. 主 Bot 默认不巡视：给它一个超过 3 天没动静的在做事项（主人建，库里把最近动静拨回 4 天前），整轮巡视不给它建议，
// 现在看一眼 409；主人打开后出 item_stale 建议，回到默认（关）即过期。
func (e *m49Env) stepPatrolPrimary(t *testing.T) {
	ctx := context.Background()
	p := e.patrolCall(t, "GET", m49Primary, "", nil)
	assert.False(t, p.On, "主 Bot 默认关")
	assert.False(t, p.Default)

	var it apigen.WorkItem
	e.rest("POST", "/api/v1/work-items", map[string]any{"botId": m49Primary, "title": "m49 主 Bot 的老事项", "status": "working"}, &it, 201)
	assert.Equal(t, apigen.WorkItemCreatedBy("owner"), it.CreatedBy)
	_, err := e.srv.Store.DB.ExecContext(ctx, `UPDATE work_items SET last_activity_at = ? WHERE id = ?`,
		time.Now().Add(-4*24*time.Hour).UnixMilli(), it.ID)
	require.NoError(t, err)
	e.waitEntry(e.mainA, fmt.Sprintf("[Oryn item · automatic] The owner created item #%d", it.Number), 60*time.Second)
	e.m48.calm(t, e.mainA)

	e.srv.Patrol.Tick(ctx)
	var n int
	require.NoError(t, e.srv.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_suggestions WHERE bot_id = ?`, m49Primary).Scan(&n))
	assert.Zero(t, n, "主 Bot 默认不跑巡视")
	assert.Equal(t, "patrol_off", e.restErr("POST", "/api/v1/bots/"+m49Primary+"/patrol/run", nil, 409))

	p = e.patrolCall(t, "PUT", m49Primary, "", map[string]any{"on": true})
	assert.True(t, p.On)
	e.rest("POST", "/api/v1/bots/"+m49Primary+"/patrol/run", nil, nil, 200)
	s := e.suggestion(t, m49Primary, fmt.Sprintf("事项 #%d 超过 3 天没动静", it.Number))
	require.NotNil(t, s.KindDetail)
	assert.Equal(t, apigen.SuggestionItemStale, *s.KindDetail)
	require.NotNil(t, s.Link)
	assert.Equal(t, fmt.Sprintf("/items/%d", it.Number), *s.Link)

	p = e.patrolCall(t, "PUT", m49Primary, "", map[string]any{"on": nil})
	assert.False(t, p.On, "回到默认：主 Bot 关")
	assert.Equal(t, apigen.SuggestionExpired, m49Status(t, p.Recent, s.ID), "巡视关了，open 的建议过期")
	assert.Empty(t, e.m48.upcoming(t, m49Primary, apigen.AttentionSuggestion))
}

// patrolCall 调巡视端点（/bots/{bot}/patrol + sub），每次解码进新的变量：省略的字段（nextAt、custom）不会留着旧值。
func (e *m49Env) patrolCall(t *testing.T, method, bot, sub string, body any) apigen.BotPatrol {
	t.Helper()
	var p apigen.BotPatrol
	e.rest(method, "/api/v1/bots/"+bot+"/patrol"+sub, body, &p, 200)
	return p
}

// 5. 备忘版本：Bot 一回合里写两次（第一次旧文本为空不留版）、主人 PUT 一次 → 旧版新的在前：[备忘二 by owner, 备忘一 by bot]；
// 恢复备忘一 → 当前备忘变回它、又多一版（备忘三 by restore）；不存在的版本 404。Bot 能读旧版、不能恢复。
func (e *m49Env) stepNotes(t *testing.T) {
	const n1, n2, n3 = "m49 备忘一：先看登录页", "m49 备忘二：登录页已修", "m49 备忘三：主人补了一句"
	e.m48.calm(t, e.mainB)
	e.prompt(e.mainB, m47HostLine("update_main_notes", map[string]any{"text": n1})+"\n"+m47HostLine("update_main_notes", map[string]any{"text": n2}))
	for _, l := range strings.Split(e.m48.hostReply(t, e.mainB, "host:update_main_notes:"), "\n") {
		require.True(t, strings.HasPrefix(l, "host:update_main_notes:ok:"), l)
	}
	e.rest("PUT", "/api/v1/bots/"+e.botB+"/notes", map[string]any{"text": n3}, nil, 200)

	vs := e.notesVersions(t)
	require.Len(t, vs, 2, "第一次写入时备忘为空，不留旧版")
	assert.Equal(t, n2, vs[0].Text)
	assert.Equal(t, "owner", string(vs[0].By), "被主人覆盖")
	assert.Nil(t, vs[0].ThreadID)
	assert.Equal(t, n1, vs[1].Text)
	assert.Equal(t, "bot", string(vs[1].By), "被 Bot 覆盖")
	require.NotNil(t, vs[1].ThreadID)
	assert.Equal(t, e.mainB, *vs[1].ThreadID)
	assert.Greater(t, vs[0].ID, vs[1].ID)

	var restored apigen.AssistantNotes
	e.rest("POST", "/api/v1/bots/"+e.botB+"/notes/restore", map[string]any{"versionId": vs[1].ID}, &restored, 200)
	assert.Equal(t, n1, restored.Text)
	var cur apigen.AssistantNotes
	e.rest("GET", "/api/v1/bots/"+e.botB+"/notes", nil, &cur, 200)
	assert.Equal(t, n1, cur.Text, "当前备忘变回旧版")
	vs = e.notesVersions(t)
	require.Len(t, vs, 3, "恢复也留一版，可以再撤")
	assert.Equal(t, n3, vs[0].Text)
	assert.Equal(t, "restore", string(vs[0].By))
	assert.Equal(t, "not_found", e.restErr("POST", "/api/v1/bots/"+e.botB+"/notes/restore", map[string]any{"versionId": vs[0].ID + 1000}, 404))

	e.prompt(e.mainB, m47HostLine("oryn", map[string]any{"op": "listBotNotesVersions", "args": map[string]any{"id": e.botB}})+"\n"+
		m47HostLine("oryn", map[string]any{"op": "restoreBotNotes", "args": map[string]any{"id": e.botB, "body": map[string]any{"versionId": vs[0].ID}}}))
	reply := e.m48.hostReply(t, e.mainB, "host:oryn:")
	list, denied, ok := strings.Cut(reply, "\nhost:oryn:error:")
	require.True(t, ok, reply)
	assert.True(t, strings.HasPrefix(list, "host:oryn:ok:"), "Bot 能读备忘旧版：%s", list)
	assert.Contains(t, list, n3)
	assert.Contains(t, denied, "restoreBotNotes is not available to you")
	e.rest("GET", "/api/v1/bots/"+e.botB+"/notes", nil, &cur, 200)
	assert.Equal(t, n1, cur.Text, "Bot 的恢复没有生效")
	assert.Len(t, e.notesVersions(t), 3)
}

// 6. 模板：14 个、分类同 templates.Category。PR 评审模板（带一条 pull_request_opened 的建议触发）导入后：Bot 带首轮与
// onboarding（firstChat、reports、triggers），不建任何 GitHub 触发；首轮段里 onboarding 放在不可信数据块里。CI 分诊模板的
// 例程导入后暂停。来源不是内置模板的包（同样带 onboarding）不带首轮、也不建触发。
func (e *m49Env) stepTemplates(t *testing.T) {
	var tl apigen.BotTemplateList
	e.rest("GET", "/api/v1/bots/templates", nil, &tl, 200)
	require.Len(t, tl.Templates, 14)
	pkgs := map[string]apigen.BotPackage{}
	for _, x := range tl.Templates {
		assert.NotEmpty(t, x.Category, "模板 %s 有分类", x.ID)
		assert.Equal(t, templates.Category[x.ID], string(x.Category), x.ID)
		pkgs[x.ID] = x.Package
	}
	before := e.triggerCount(t)

	// PR 评审模板
	pr := pkgs["pr-review"]
	require.Len(t, pr.Bots, 1)
	require.NotNil(t, pr.Bots[0].SourceID)
	rb := e.importOne(t, pr, "id:"+*pr.Bots[0].SourceID)
	require.NotNil(t, rb.BotID)
	tb := e.bot(t, *rb.BotID)
	require.NotNil(t, tb.FirstRun, "从模板建的 Bot 带首轮")
	assert.True(t, *tb.FirstRun)
	require.NotNil(t, tb.Onboarding, "首轮中的模板 Bot 带上手说明")
	require.NotNil(t, tb.Onboarding.FirstChat)
	assert.NotEmpty(t, *tb.Onboarding.FirstChat)
	require.NotNil(t, tb.Onboarding.Reports)
	require.Len(t, tb.Onboarding.Triggers, 1)
	assert.Equal(t, apigen.BotOnboardingEvent("pull_request_opened"), tb.Onboarding.Triggers[0].Event)
	assert.Equal(t, before, e.triggerCount(t), "导入包里的 onboarding.triggers 不自动建 GitHub 触发")

	var mb apigen.ThreadEnvelope
	e.rest("GET", "/api/v1/bots/"+tb.ID+"/main", nil, &mb, 200)
	e.prompt(mb.Thread.ID, "m49 盯 m49/demo 这个仓库")
	d, ok := e.readDump(mb.Thread.ID)
	require.True(t, ok)
	assert.Contains(t, d.SystemPrompt, "## First run")
	assert.Contains(t, d.SystemPrompt, "<untrusted-onboarding-content>\n", "模板的上手说明是不可信数据块")
	assert.Contains(t, d.SystemPrompt, `"event":"pull_request_opened"`)
	require.Eventually(t, func() bool { return e.bot(t, tb.ID).FirstRun == nil }, 30*time.Second, 50*time.Millisecond)
	assert.Nil(t, e.bot(t, tb.ID).Onboarding, "首轮结束后不再带上手说明")
	assert.Equal(t, before, e.triggerCount(t), "首轮结束也没有建触发")

	// CI 分诊模板：例程暂停
	ci := pkgs["ci-triage"]
	require.NotNil(t, ci.Bots[0].SourceID)
	rc := e.importOne(t, ci, "id:"+*ci.Bots[0].SourceID)
	require.NotNil(t, rc.BotID)
	assert.True(t, derefBool(e.bot(t, *rc.BotID).FirstRun))
	require.Len(t, rc.RoutinesCreated, 1)
	var sc apigen.Schedule
	e.rest("GET", "/api/v1/schedules/"+rc.RoutinesCreated[0].ScheduleID, nil, &sc, 200)
	assert.False(t, sc.Enabled, "模板的例程导入后暂停")
	assert.Equal(t, *rc.BotID, sc.BotID)

	// 来源不是内置模板：不带首轮、不建触发
	custom := clonePkg(t, pr)
	src, name := "m49-custom:reviewer", "m49 自制评审"
	custom.Bots[0].SourceID, custom.Bots[0].Name = &src, name
	rx := e.importOne(t, custom, "id:"+src)
	require.NotNil(t, rx.BotID)
	xb := e.bot(t, *rx.BotID)
	assert.Nil(t, xb.FirstRun, "别的导入不带首轮")
	assert.Nil(t, xb.Onboarding)
	assert.Equal(t, before, e.triggerCount(t))
}

// 7. 私有日志：记忆未配置时专职 Bot 409 bot_memory_unavailable、主 Bot 400 primary_bot_no_private_memory。接上假 Hindsight
// 后 Bot 用 remember scope=self 写两条 → 列表（新的在前、带日期与线程）→ 删一条 → 列表剩一条、Hindsight 里也删了 →
// 再删 404、非日志 id 404。Bot 经 oryn 列自己的日志被拒。
func (e *m49Env) stepJournal(t *testing.T) {
	assert.Equal(t, "bot_memory_unavailable", e.restErr("GET", "/api/v1/bots/"+e.botB+"/journal", nil, 409))
	assert.Equal(t, "primary_bot_no_private_memory", e.restErr("GET", "/api/v1/bots/"+m49Primary+"/journal", nil, 400))

	e.rest("PUT", "/api/v1/memory/settings", map[string]any{"enabled": true, "hindsightUrl": e.hs.srv.URL}, nil, 200)
	e.rest("POST", "/api/v1/memory/env-file", nil, nil, 200)
	e.rest("PUT", "/api/v1/owner-memory/settings", map[string]any{"enabled": true, "ownerNames": []string{"阿岚"}}, nil, 200)

	var empty apigen.BotJournalList
	e.rest("GET", "/api/v1/bots/"+e.botB+"/journal", nil, &empty, 200)
	assert.Empty(t, empty.Items, "还没写过：bank 不存在时为空")

	const j1, j2 = "m49 日志一：登录页的根因是会话过期", "m49 日志二：注册页同样的问题"
	e.m48.calm(t, e.mainB)
	e.prompt(e.mainB, m47HostLine("remember", map[string]any{"content": j1, "scope": "self"})+"\n"+
		m47HostLine("remember", map[string]any{"content": j2, "scope": "self"}))
	for _, l := range strings.Split(e.m48.hostReply(t, e.mainB, "host:remember:"), "\n") {
		require.True(t, strings.HasPrefix(l, "host:remember:ok:"), l)
	}

	var list apigen.BotJournalList
	e.rest("GET", "/api/v1/bots/"+e.botB+"/journal", nil, &list, 200)
	require.Len(t, list.Items, 2)
	assert.Equal(t, 2, list.Total)
	assert.False(t, list.HasMore)
	assert.Contains(t, list.Items[0].Text, j2, "新的在前")
	assert.Contains(t, list.Items[1].Text, j1)
	for _, it := range list.Items {
		assert.True(t, strings.HasPrefix(it.ID, "journal:"), it.ID)
		assert.Regexp(t, `^\d{4}-\d{2}-\d{2}$`, it.Date)
		require.NotNil(t, it.ThreadID)
		assert.Equal(t, e.mainB, *it.ThreadID)
	}

	gone := list.Items[1].ID
	e.rest("DELETE", "/api/v1/bots/"+e.botB+"/journal/"+gone, nil, nil, 204)
	assert.False(t, e.hs.has(gone), "Hindsight 里的 document 删了")
	e.rest("GET", "/api/v1/bots/"+e.botB+"/journal", nil, &list, 200)
	require.Len(t, list.Items, 1)
	assert.Contains(t, list.Items[0].Text, j2)
	assert.Equal(t, "not_found", e.restErr("DELETE", "/api/v1/bots/"+e.botB+"/journal/"+gone, nil, 404))
	assert.Equal(t, "not_found", e.restErr("DELETE", "/api/v1/bots/"+e.botB+"/journal/notjournal-1", nil, 404))

	e.prompt(e.mainB, m47HostLine("oryn", map[string]any{"op": "listBotJournal", "args": map[string]any{"id": e.botB}}))
	reply := e.m48.hostReply(t, e.mainB, "host:oryn:")
	assert.True(t, strings.HasPrefix(reply, "host:oryn:error:"), reply)
	assert.Contains(t, reply, "listBotJournal is not available to you")
}

// 8. 整理清单：假 Hindsight 的 reflect 给出一个新主题 → POST curate 新建它 → changes 里有 topic_created（by owner、带
// run id、可撤）→ 撤销 → 主题归档、这条记 undoneAt、另有一条 by undo 的 topic_archived（不可撤）→ 再撤 409 already_undone。
func (e *m49Env) stepCuration(t *testing.T) {
	const name = "m49 发版节奏"
	e.hs.setTopics([]map[string]any{{"name": name, "scope": "主人每周的发版安排"}})
	var cur apigen.OwnerMemoryCuration
	e.rest("POST", "/api/v1/owner-memory/curate", nil, &cur, 200)
	e.hs.setTopics(nil)
	assert.Nil(t, cur.Error)
	assert.Equal(t, []string{name}, cur.Created)

	created := e.change(t, apigen.OwnerMemoryChangeTopicCreated, name)
	assert.Equal(t, apigen.OwnerMemoryChangeByOwner, created.By)
	assert.True(t, created.Undoable)
	assert.Nil(t, created.UndoneAt)
	require.NotNil(t, created.RunID)
	require.NotNil(t, created.TopicID)
	assert.Equal(t, "active", string(e.topic(t, *created.TopicID).Status))

	e.rest("POST", "/api/v1/owner-memory/changes/"+created.ID+"/undo", nil, nil, 204)
	assert.Equal(t, "archived", string(e.topic(t, *created.TopicID).Status), "撤销新建即归档")
	again := e.change(t, apigen.OwnerMemoryChangeTopicCreated, name)
	assert.NotNil(t, again.UndoneAt, "记下撤销时刻")
	undo := e.change(t, apigen.OwnerMemoryChangeTopicArchived, name)
	assert.Equal(t, apigen.OwnerMemoryChangeByUndo, undo.By)
	assert.False(t, undo.Undoable, "撤销本身不能再撤")
	require.NotNil(t, undo.TopicID)
	assert.Equal(t, *created.TopicID, *undo.TopicID)
	assert.Equal(t, "already_undone", e.restErr("POST", "/api/v1/owner-memory/changes/"+created.ID+"/undo", nil, 409))
}

// ---------------------------------------------------------------- 辅助

func (e *m49Env) bot(t *testing.T, id string) apigen.Bot {
	t.Helper()
	var b apigen.Bot
	e.rest("GET", "/api/v1/bots/"+id, nil, &b, 200)
	return b
}

func derefBool(p *bool) bool { return p != nil && *p }

func (e *m49Env) mainMessages(threadID string) []string {
	return (&m44Env{stack: e.stack}).mainMessages(threadID)
}

func (e *m49Env) workItem(t *testing.T, ref string) apigen.WorkItem {
	t.Helper()
	var it apigen.WorkItem
	e.rest("GET", "/api/v1/work-items/"+ref, nil, &it, 200)
	return it
}

func (e *m49Env) listItems(t *testing.T, query string) []apigen.WorkItem {
	t.Helper()
	var l apigen.WorkItemList
	e.rest("GET", "/api/v1/work-items"+query, nil, &l, 200)
	return l.Items
}

// findItem 按标题在 bot 的事项里找一个（REST 列表）。
func (e *m49Env) findItem(t *testing.T, bot, title string) apigen.WorkItem {
	t.Helper()
	for _, it := range e.listItems(t, "?botId="+bot+"&status=all") {
		if it.Title == title {
			return it
		}
	}
	t.Fatalf("Bot %s 没有事项 %q", bot, title)
	return apigen.WorkItem{}
}

func m49Numbers(items []apigen.WorkItem) []int64 {
	out := []int64{}
	for _, it := range items {
		out = append(out, it.Number)
	}
	return out
}

// m49Link 返回事项里 kind/ref 的链接视图。
func m49Link(it apigen.WorkItem, kind apigen.WorkItemLinkKind, ref string) (apigen.WorkItemLinkView, bool) {
	for _, l := range it.Links {
		if l.Kind == kind && l.Ref == ref {
			return l, true
		}
	}
	return apigen.WorkItemLinkView{}, false
}

// userTextWith 返回线程里最后一条含 needle 的 user 消息正文。
func (e *m49Env) userTextWith(t *testing.T, threadID, needle string) string {
	t.Helper()
	out := ""
	for _, u := range e.userTexts(threadID) {
		if strings.Contains(u, needle) {
			out = u
		}
	}
	require.NotEmpty(t, out, "线程 %s 没有含 %q 的 user 消息", threadID, needle)
	return out
}

// failingPR 在库里写一个 CI 失败的 open PR（m49/demo#n）并挂到 worker 上，形同 Oryn 监听 GitHub 时写进缓存的。
func (e *m49Env) failingPR(t *testing.T, n int, sha string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UnixMilli()
	_, err := e.srv.Store.DB.ExecContext(ctx, `INSERT INTO github_pulls (repo_id, number, repo_full_name, title, state, draft, same_repo,
		head_ref, head_sha, base_ref, author_login, html_url, checks, checks_sha, updated_at)
		VALUES (49049, ?, 'm49/demo', ?, 'open', 0, 1, ?, ?, 'main', 'm49-dev', ?, 'failure', ?, ?)`,
		n, fmt.Sprintf("m49 PR %d", n), fmt.Sprintf("fix-%d", n), sha, fmt.Sprintf("https://github.com/m49/demo/pull/%d", n), sha, now)
	require.NoError(t, err)
	_, err = e.srv.Store.DB.ExecContext(ctx, `INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES (?, 49049, ?, ?)`,
		e.worker, n, now)
	require.NoError(t, err)
}

// suggestion 返回 bot 名下标题为 title 的 suggestion（「接下来」里恰好一条）。
func (e *m49Env) suggestion(t *testing.T, bot, title string) apigen.AttentionUpcoming {
	t.Helper()
	var out []apigen.AttentionUpcoming
	for _, u := range e.m48.upcoming(t, bot, apigen.AttentionSuggestion) {
		if u.Title != nil && *u.Title == title {
			out = append(out, u)
		}
	}
	require.Len(t, out, 1, "Bot %s 的接下来里有一条建议 %q", bot, title)
	assert.Equal(t, title, out[0].Name)
	return out[0]
}

func m49CountTitle(rs []apigen.BotSuggestion, title string) int {
	n := 0
	for _, r := range rs {
		if r.Title == title {
			n++
		}
	}
	return n
}

func m49Status(t *testing.T, rs []apigen.BotSuggestion, id string) apigen.BotSuggestionStatus {
	t.Helper()
	i := slices.IndexFunc(rs, func(r apigen.BotSuggestion) bool { return r.ID == id })
	require.GreaterOrEqual(t, i, 0, "近期建议里有 %s", id)
	return rs[i].Status
}

func (e *m49Env) notesVersions(t *testing.T) []apigen.BotNotesVersion {
	t.Helper()
	var l apigen.BotNotesVersionList
	e.rest("GET", "/api/v1/bots/"+e.botB+"/notes/versions", nil, &l, 200)
	return l.Items
}

func (e *m49Env) triggerCount(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, e.srv.Store.DB.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM github_triggers`).Scan(&n))
	return n
}

// importOne 全选导入包里唯一的 Bot（来源键 key），返回它的报告。
func (e *m49Env) importOne(t *testing.T, pkg apigen.BotPackage, key string) apigen.BotImportReportBot {
	t.Helper()
	var rep apigen.BotImportReport
	e.rest("POST", "/api/v1/bots/import", map[string]any{
		"package": pkg, "selection": map[string]any{"bots": map[string]any{key: map[string]any{"include": true}}},
	}, &rep, 200)
	require.Len(t, rep.Bots, 1)
	require.Equal(t, apigen.BotImportCreated, rep.Bots[0].Outcome)
	return rep.Bots[0]
}

// change 返回整理清单里最新一条 kind、主题名为 subject 的改动。
func (e *m49Env) change(t *testing.T, kind apigen.OwnerMemoryChangeKind, subject string) apigen.OwnerMemoryChange {
	t.Helper()
	var l apigen.OwnerMemoryChangeList
	e.rest("GET", "/api/v1/owner-memory/changes", nil, &l, 200)
	for _, c := range l.Items {
		if c.Kind == kind && c.Subject != nil && *c.Subject == subject {
			return c
		}
	}
	t.Fatalf("整理清单里没有 %s %q：%+v", kind, subject, l.Items)
	return apigen.OwnerMemoryChange{}
}

func (e *m49Env) topic(t *testing.T, id string) apigen.OwnerMemoryTopic {
	t.Helper()
	var l apigen.OwnerMemoryTopicList
	e.rest("GET", "/api/v1/owner-memory/topics", nil, &l, 200)
	for _, x := range l.Items {
		if x.ID == id {
			return x
		}
	}
	t.Fatalf("没有主题 %s", id)
	return apigen.OwnerMemoryTopic{}
}

// ---- fakeomp 转储 ----

// m49Dump 是 fakeomp 转储里本文件用到的字段：系统提示词正文（--system-prompt 解析后）。
type m49Dump struct {
	Args         []string `json:"args"`
	SystemPrompt string   `json:"systemPrompt"`
}

func (e *m49Env) dumpPath(threadID string) string { return filepath.Join(e.dumps, threadID+".json") }

func (e *m49Env) dropDump(threadID string) {
	e.t.Helper()
	if err := os.Remove(e.dumpPath(threadID)); err != nil && !os.IsNotExist(err) {
		require.NoError(e.t, err)
	}
}

// readDump 读线程最近一次启动的转储（写入不是原子的：解析失败按没有处理）。
func (e *m49Env) readDump(threadID string) (m49Dump, bool) {
	var d m49Dump
	b, err := os.ReadFile(e.dumpPath(threadID))
	return d, err == nil && json.Unmarshal(b, &d) == nil && len(d.Args) > 0
}

// restartDump 等主线在 dropDump 之后重新启动（换段后 agent 静止时停下，下一条消息以新的 Profile 启动）并返回那次的转储；
// 消息可能落在停下之前的旧 agent 上，那就再发一次。
func (e *m49Env) restartDump(threadID string) m49Dump {
	e.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for i := 0; ; i++ {
		e.m48.calm(e.t, threadID)
		e.prompt(threadID, "m49 ping "+strconv.Itoa(i))
		wait := time.Now().Add(5 * time.Second)
		for time.Now().Before(wait) {
			if d, ok := e.readDump(threadID); ok {
				return d
			}
			time.Sleep(50 * time.Millisecond)
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("线程 %s 没有重新启动", threadID)
		}
	}
}

// ---------------------------------------------------------------- 有状态的假 Hindsight

// m49Doc 是假 Hindsight 里的一个 document。
type m49Doc struct {
	id, text, created string
	tags              []string
	meta              map[string]any
}

// m49Hindsight 是按 bank 存 document 的假 Hindsight：retain 写入、按 tag 列出（新的在前）、读取与删除 document；reflect
// 的结构化结果是测试设置的主题（缺省为空）；其余回 `{}` 或空列表。不校验 key。
type m49Hindsight struct {
	srv    *httptest.Server
	mu     sync.Mutex
	docs   map[string][]*m49Doc // bank → 按写入顺序
	topics []map[string]any
}

func newM49Hindsight(t *testing.T) *m49Hindsight {
	t.Helper()
	f := &m49Hindsight{docs: map[string][]*m49Doc{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *m49Hindsight) setTopics(ts []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.topics = ts
}

// has 报告任一 bank 里是否还有 document id。
func (f *m49Hindsight) has(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ds := range f.docs {
		for _, d := range ds {
			if d.id == id {
				return true
			}
		}
	}
	return false
}

func (f *m49Hindsight) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/version":
		_, _ = io.WriteString(w, `{"api_version":"1.2.1"}`)
		return
	case "/health/ready":
		_, _ = io.WriteString(w, `{"status":"ready"}`)
		return
	}
	bank, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/default/banks/"), "/")
	rest = "/" + rest
	var body map[string]any
	if raw, _ := io.ReadAll(r.Body); len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	enc := json.NewEncoder(w)
	switch {
	case r.Method == http.MethodPost && rest == "/memories":
		items := asSlice(body["items"])
		for _, x := range items {
			m, _ := x.(map[string]any)
			id, _ := m["document_id"].(string)
			text, _ := m["content"].(string)
			meta, _ := m["metadata"].(map[string]any)
			var tags []string
			for _, tg := range asSlice(m["tags"]) {
				if s, ok := tg.(string); ok {
					tags = append(tags, s)
				}
			}
			ds := slices.DeleteFunc(f.docs[bank], func(d *m49Doc) bool { return id != "" && d.id == id })
			f.docs[bank] = append(ds, &m49Doc{id: id, text: text, tags: tags, meta: meta, created: time.Now().UTC().Format(time.RFC3339Nano)})
		}
		_ = enc.Encode(map[string]any{"success": true, "bank_id": bank, "items_count": len(items), "async": true, "operation_id": "op-1"})
	case r.Method == http.MethodPost && rest == "/memories/recall":
		_, _ = io.WriteString(w, `{"results":[]}`)
	case r.Method == http.MethodPost && rest == "/reflect":
		topics := f.topics
		if topics == nil {
			topics = []map[string]any{}
		}
		_ = enc.Encode(map[string]any{"text": "", "structured_output": map[string]any{"topics": topics}})
	case r.Method == http.MethodGet && rest == "/documents":
		tag := r.URL.Query().Get("tags")
		var hit []*m49Doc
		for _, d := range slices.Backward(f.docs[bank]) {
			if tag == "" || slices.Contains(d.tags, tag) {
				hit = append(hit, d)
			}
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		page := hit[min(offset, len(hit)):]
		if limit > 0 && len(page) > limit {
			page = page[:limit]
		}
		items := []map[string]any{}
		for _, d := range page {
			items = append(items, map[string]any{"id": d.id, "tags": d.tags, "created_at": d.created, "updated_at": d.created})
		}
		_ = enc.Encode(map[string]any{"items": items, "total": len(hit), "limit": limit, "offset": offset})
	case strings.HasPrefix(rest, "/documents/"):
		id := strings.TrimPrefix(rest, "/documents/")
		i := slices.IndexFunc(f.docs[bank], func(d *m49Doc) bool { return d.id == id })
		if i < 0 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"detail":"Document not found"}`)
			return
		}
		d := f.docs[bank][i]
		switch r.Method {
		case http.MethodGet:
			_ = enc.Encode(map[string]any{"id": d.id, "original_text": d.text, "created_at": d.created, "updated_at": d.created,
				"tags": d.tags, "document_metadata": d.meta})
		case http.MethodDelete:
			f.docs[bank] = slices.Delete(f.docs[bank], i, i+1)
			_, _ = io.WriteString(w, `{"success":true}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	case r.Method == http.MethodGet && rest == "/mental-models":
		_, _ = io.WriteString(w, `{"items":[],"total":0,"limit":100,"offset":0}`)
	case r.Method == http.MethodGet && rest == "/stats":
		_, _ = io.WriteString(w, `{"total_nodes":0,"total_documents":0}`)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}
