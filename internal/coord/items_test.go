package coord

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// itemMailSink 替换自动消息的投递：fail 次之前都报错，之后记下正文并接受（ack nil）。
type itemMailSink struct {
	mu    sync.Mutex
	fail  int
	calls int
	got   []threads.AutoMessage
}

func (k *itemMailSink) deliver(_ context.Context, _ string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls++
	if k.calls <= k.fail {
		return nil, errors.New("queue_full")
	}
	k.got = append(k.got, m)
	if ack != nil {
		ack(nil)
	}
	return func() bool { return false }, nil
}

func (k *itemMailSink) messages() []threads.AutoMessage {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]threads.AutoMessage(nil), k.got...)
}

func (e *env) workThread(id, state string) {
	e.t.Helper()
	_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO threads (id, title_source, title, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES (?, 'auto', ?, ?, 0, 'd', 1, 1, 'work')`, id, "work "+id, state)
	require.NoError(e.t, err)
}

func (e *env) itemMail(action int64) string {
	e.t.Helper()
	var mail string
	require.NoError(e.t, e.st.DB.QueryRowContext(e.ctx, `SELECT COALESCE(MAX(mail), '') FROM work_item_events WHERE action = ?`, action).Scan(&mail))
	return mail
}

// 三个工具：item_add 取号、item_list 读列表与单个（不可信包裹）、item_update 一次写入；expectedVersion 不符 → item_changed；
// waiting 不带 note → invalid；评论在提问且把选项写在正文里时附 Tip；审计 add_item / update_item；items 组与意图分级。
func TestItemTools(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	// 图标未知 → invalid，不取号
	r := e.call(a, ToolItemAdd, `{"icon":"nf-md-zzqx","title":"Fix login"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)
	// 图标写错类按最接近的解析，返回规范名；事项存的是字形
	m := resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-spinner","title":"Fix login","doneMeans":"PR merged and deployed"}`, true))
	assert.EqualValues(t, 1, m["number"])
	assert.Equal(t, "nf-fa-spinner", m["icon"])
	assert.Equal(t, "/items/1", m["url"])
	assert.Equal(t, "[#1 Fix login](oryn://item/1)", m["markdown"])
	view, err := e.c.GetWorkItem(context.Background(), "1")
	require.NoError(t, err)
	wantIcon, _, _ := glyph.NerdByName("nf-fa-spinner")
	assert.Equal(t, wantIcon, view.Icon)

	r = e.call(a, ToolItemList, `{}`, true)

	require.False(t, r.IsError, r.Text)
	assert.True(t, strings.HasPrefix(r.Text, "<untrusted-thread-content>"), "标题可能引用外部文字")
	assert.Contains(t, r.Text, "Fix login")
	r = e.call(a, ToolItemList, `{"number":1}`, true)
	require.False(t, r.IsError, r.Text)
	assert.Contains(t, r.Text, `"recentEvents"`)

	r = e.call(a, ToolItemUpdate, `{"number":1,"expectedVersion":7,"comment":"x"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, workitems.CodeChanged+":"), r.Text)
	r = e.call(a, ToolItemUpdate, `{"number":1,"status":"waiting"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)
	m = resultMap(t, e.call(a, ToolItemUpdate, `{"number":1,"expectedVersion":1,"status":"waiting","note":"CI on main"}`, true))
	assert.EqualValues(t, 2, m["version"])
	assert.Equal(t, "CI on main", m["waitNote"])
	assert.Nil(t, m["tip"])
	m = resultMap(t, e.call(a, ToolItemUpdate, `{"number":1,"comment":"Two ways: A) merge now, B) wait for review. Which one?"}`, true))
	assert.Contains(t, m["tip"], "ask_owner", "评论在提问、选项写在正文里")
	r = e.call(a, ToolItemUpdate, `{"number":9,"comment":"x"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeNotFound+":"), r.Text)

	var acts []string
	for _, row := range e.actions() {
		acts = append(acts, row.Action)
	}
	assert.Contains(t, acts, string(apigen.ActionAddItem))
	assert.Contains(t, acts, string(apigen.ActionUpdateItem))
	g := groupOf(ToolItemUpdate)
	require.NotNil(t, g)
	assert.Equal(t, "items", g.name)
	assert.Equal(t, intentVerify, toolIntentClass[ToolItemAdd])
	assert.Equal(t, intentVerify, toolIntentClass[ToolItemUpdate])

	// 别的 Bot 的对话看不到、写不了这个事项
	_, conv := e.specialBot("Scout", "owner")
	r = e.call(conv, ToolItemUpdate, `{"number":1,"comment":"mine"}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeNotFound+":"), r.Text)
}

// 关闭守卫：在跑的线程、缓存里没读到的 PR（不当成没有 PR）、启用的定时都拦；缓存显示已合并的 PR 不拦；经线程现查出的
// open PR 拦；force 必须带 reason，带了就放行。
func TestItemCloseGuard(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	e.workThread("T-live", threads.StateWorking)
	e.workThread("T-idle", threads.StateIdle)
	_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO schedules (id, mode, name, kind, spec, timezone, prompt, enabled, created_by, created_at, updated_at)
		VALUES ('sch_on', 'new_thread', 'nightly', 'every', '1h0m0s', 'UTC', 'p', 1, 'agent', 1, 1)`)
	require.NoError(t, err)
	pull := func(repoID int64, name string, number int64, state string) {
		_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO github_pulls (repo_id, number, repo_full_name, title, state, draft, same_repo, head_ref,
			head_sha, base_ref, author_login, html_url, updated_at) VALUES (?, ?, ?, 'pr', ?, 0, 1, 'h', 's', 'main', 'u', 'https://x', 5)`,
			repoID, number, name, state)
		require.NoError(t, err)
	}
	pull(1, "acme/web", 7, "merged")
	pull(1, "acme/web", 8, "open")
	_, err = e.st.DB.ExecContext(e.ctx, `INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES ('T-idle', 1, 8, 1)`)
	require.NoError(t, err)

	add := func(links string) int64 {
		m := resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"x","links":`+links+`}`, true))
		return int64(m["number"].(float64))
	}
	closeIt := func(n int64, extra string) threads.HostToolResult {
		return e.call(a, ToolItemUpdate, `{"number":`+itoa(n)+`,"status":"done"`+extra+`}`, true)
	}
	for _, tc := range []struct{ links, want string }{
		{`[{"kind":"thread","ref":"T-live"}]`, "thread T-live (working)"},
		{`[{"kind":"pr","ref":"acme/api#3"}]`, "pr acme/api#3 (unread)"},
		{`[{"kind":"pr","ref":"acme/web#8"}]`, "pr acme/web#8 (open)"},
		{`[{"kind":"schedule","ref":"sch_on"}]`, "schedule sch_on (enabled)"},
		{`[{"kind":"thread","ref":"T-idle"}]`, "pr acme/web#8 (open)"},
	} {
		n := add(tc.links)
		r := closeIt(n, "")
		require.True(t, r.IsError, tc.links)
		assert.True(t, strings.HasPrefix(r.Text, workitems.CodeOpenWork+":"), r.Text)
		assert.Contains(t, r.Text, tc.want)
		r = closeIt(n, `,"force":true`)
		assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), "force 不带 reason："+r.Text)
		m := resultMap(t, closeIt(n, `,"force":true,"reason":"done by hand"`))
		assert.Equal(t, "done", m["status"])
	}
	r := e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"x","links":[{"kind":"thread","ref":"T-missing"}]}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), "不存在的线程不能链接："+r.Text)
	m := resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"merged","links":[{"kind":"pr","ref":"ACME/web#7"}]}`, true))
	n := int64(m["number"].(float64))
	assert.Equal(t, "done", resultMap(t, closeIt(n, ""))["status"], "已合并的 PR 不拦（仓库名不分大小写）")

	// 链接视图：线程、派生的 PR、在等你
	it, err := e.c.GetWorkItem(e.ctx, "1")
	require.NoError(t, err)
	assert.Equal(t, apigen.WorkItemLinkStateWorking, it.Links[0].State)
	v, err := e.c.GetWorkItem(e.ctx, "5")
	require.NoError(t, err)
	require.Len(t, v.Links, 2)
	assert.Equal(t, apigen.WorkItemLinkStateCompleted, v.Links[0].State)
	assert.True(t, *v.Links[1].Derived)
	assert.Equal(t, "T-idle", *v.Links[1].ViaThreadID)
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// 关闭守卫与写入之间加进来的链接：写入事务复核到守卫没看过的链接 → item_changed，事项不关闭。
func TestItemGuardLinkRace(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	e.workThread("T-late", threads.StateWorking)
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"x"}`, true))
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	// 模拟「守卫看过空的链接集合之后、写入之前」另一个写入挂上了在跑的线程
	_, _, err = e.c.items.Update(e.ctx, workitems.UpdateInput{ID: it.ID, AddLinks: []workitems.Link{{Kind: "thread", Ref: "T-late"}},
		Actor: workitems.Actor{Kind: workitems.ActorOwner}})
	require.NoError(t, err)
	_, _, err = e.c.items.Update(e.ctx, workitems.UpdateInput{ID: it.ID, Status: "done", CheckedLinks: []workitems.Link{},
		Actor: workitems.Actor{Kind: workitems.ActorBot, BotID: "bot_primary"}})
	assert.Equal(t, workitems.CodeChanged, errCode(itemErr(err)))
	got, _ := e.c.items.Get(e.ctx, it.ID)
	assert.Equal(t, "working", got.Status)
}

// 自动回合（!OwnerTurn）：force 关闭主人建的事项、取消主人建的事项、重开主人取消的事项出确认卡，批准前不改、批准后以 Bot
// 的名义执行；普通写入与 force 关闭 Bot 自己建的事项直接生效。
func TestItemAutoTurnCards(t *testing.T) {
	ce := newConfirmEnv(t)
	asst := ce.assistant()
	ce.workThread("T-run", threads.StateWorking)
	resultMap(t, ce.call(asst, ToolItemAdd, `{"icon":"nf-md-bug","title":"bot item","links":[{"kind":"thread","ref":"T-run"}]}`, false))
	m := resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":1,"comment":"progress"}`, false))
	assert.EqualValues(t, 2, m["version"], "普通写入在自动回合直接生效")

	m = resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":1,"status":"done","force":true,"reason":"abandoned upstream"}`, false))
	assert.Equal(t, "done", m["status"], "Bot 自己建的事项 force 关闭直接生效")
	got, _ := ce.c.items.Get(ce.ctx, "1")
	ev, _, _ := ce.c.items.LastStatus(ce.ctx, got.ID)
	assert.Equal(t, workitems.ActorBot, ev.ActorKind)

	// 主人建的事项：自动回合里 force 关闭要出卡，批准前不改、批准后以 Bot 的名义执行
	_, err := ce.c.CreateWorkItem(ce.ctx, apigen.WorkItemCreate{BotID: "bot_primary", Icon: "\U000F0093", Title: "owner item",
		Links: []apigen.WorkItemLinkRef{{Kind: "thread", Ref: "T-run"}}})
	require.NoError(t, err)
	m = resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":2,"status":"done","force":true,"reason":"abandoned upstream"}`, false))
	assert.Equal(t, "awaiting_owner", m["status"])
	card := m["confirmationId"].(string)
	got, _ = ce.c.items.Get(ce.ctx, "2")
	assert.NotEqual(t, "done", got.Status, "批准前不改")
	require.Eventually(t, func() bool { return len(pending(t, ce.th, asst.ID)) == 1 }, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, ce.th.UIResponse(ce.ctx, asst.ID, answer(card, true)))
	assert.Contains(t, ce.result(), "update_item")
	got, _ = ce.c.items.Get(ce.ctx, "2")
	assert.Equal(t, "done", got.Status)
	ev, _, _ = ce.c.items.LastStatus(ce.ctx, got.ID)
	assert.Equal(t, workitems.ActorBot, ev.ActorKind)

	// 主人建的事项：自动回合里取消要出卡
	_, err = ce.c.CreateWorkItem(ce.ctx, apigen.WorkItemCreate{BotID: "bot_primary", Icon: "\U000F0093", Title: "owner item 2"})
	require.NoError(t, err)
	m = resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":3,"status":"canceled","reason":"not needed"}`, false))
	assert.Equal(t, "awaiting_owner", m["status"])
	m = resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":3,"status":"canceled","reason":"not needed"}`, true))
	assert.Equal(t, "canceled", m["status"], "主人回合直接生效")

	// 主人取消的事项：自动回合里重开要出卡
	resultMap(t, ce.call(asst, ToolItemAdd, `{"icon":"nf-md-bug","title":"fourth"}`, true))
	_, err = ce.c.UpdateWorkItem(ce.ctx, "4", apigen.WorkItemPatch{ExpectedVersion: 1, Status: new(apigen.WorkItemStatusCanceled), Reason: new("drop it")})
	require.NoError(t, err)
	m = resultMap(t, ce.call(asst, ToolItemUpdate, `{"number":4,"status":"working"}`, false))
	assert.Equal(t, "awaiting_owner", m["status"])
	got, _ = ce.c.items.Get(ce.ctx, "4")
	assert.Equal(t, "canceled", got.Status)
}

// 主人的写入记 owed，合成一条 [Oryn item · automatic] 通知投进 Bot 主线（标签 itm_<action>、记为自动回合）；投递失败
// 退避后重投同一封，接受后记 sent，不再投。
func TestItemOwnerMailRedelivered(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
	sink := &itemMailSink{fail: 1}
	e.c.autoDeliver = sink.deliver
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	_, evs, err := e.c.items.Comment(e.ctx, it.ID, "Please also update the docs", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	action := evs[0].Action
	assert.Equal(t, "owed", e.itemMail(action))

	e.c.flushItemMail(e.ctx)
	assert.Empty(t, sink.messages(), "第一次投递失败")
	e.c.flushItemMail(e.ctx)
	assert.Empty(t, sink.messages(), "退避中不重投")
	e.clk.Add(time.Minute)
	e.c.flushItemMail(e.ctx)
	msgs := sink.messages()
	require.Len(t, msgs, 1)
	assert.Equal(t, "itm_"+itoa(action), msgs[0].Tag)
	assert.True(t, strings.HasPrefix(msgs[0].Text, "[Oryn item · automatic] The owner changed item #1 (itm_"), msgs[0].Text)
	assert.Contains(t, msgs[0].Text, "Please also update the docs")
	require.Eventually(t, func() bool { return e.itemMail(action) == "sent" }, 5*time.Second, 10*time.Millisecond)
	e.c.flushItemMail(e.ctx)
	assert.Len(t, sink.messages(), 1, "已投递的不再投")

	// Bot 自己的写入不通知
	resultMap(t, e.call(a, ToolItemUpdate, `{"number":1,"comment":"on it"}`, true))
	e.c.flushItemMail(e.ctx)
	assert.Len(t, sink.messages(), 1)

	// 受限的一段在跑时不投，结束后再投
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, evs, err = e.c.items.Comment(e.ctx, it.ID, "one more", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	bm := e.c.botMain("bot_primary")
	e.c.mu.Lock()
	bm.restrict.want = true
	e.c.mu.Unlock()
	require.True(t, e.c.mainRestricted(main.ID))
	e.c.flushItemMail(e.ctx)
	assert.Len(t, sink.messages(), 1, "受限的一段里不投")
	e.c.mu.Lock()
	bm.restrict.want = false
	e.c.mu.Unlock()
	e.c.flushItemMail(e.ctx)
	assert.Len(t, sink.messages(), 2)
	require.Eventually(t, func() bool { return e.itemMail(evs[0].Action) == "sent" }, 5*time.Second, 10*time.Millisecond)
}

// create_thread 带 item：派出的线程挂上事项（同一事务）；线程回报的 JSON 带 linkedItems；关闭的事项不能再派线程。
func TestItemCreateThreadAndReport(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship it"}`, true))
	m := resultMap(t, e.call(a, ToolCreateThread, `{"prompt":"do the work","item":1}`, true))
	assert.EqualValues(t, 1, m["item"])
	tid := m["threadId"].(string)
	items, err := e.c.items.ByLink(e.ctx, workitems.LinkThread, tid)
	require.NoError(t, err)
	require.Len(t, items, 1)

	e.c.autoDeliver = (&itemMailSink{}).deliver
	e.c.repMu.Lock()
	e.c.deliverReport(e.ctx, e.report(tid), threads.StateIdle, reportBody{Outcome: "ok", Reply: "done"}, false)
	e.c.repMu.Unlock()
	select {
	case text := <-e.texts:
		assert.Contains(t, text, `"linkedItems":[1]`)
	case <-time.After(5 * time.Second):
		t.Fatal("没有回报")
	}

	resultMap(t, e.call(a, ToolItemUpdate, `{"number":1,"status":"canceled","reason":"dropped","force":true}`, true))
	r := e.call(a, ToolCreateThread, `{"prompt":"more","item":1}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeInvalid+":"), r.Text)
	r = e.call(a, ToolCreateThread, `{"prompt":"more","item":42}`, true)
	assert.True(t, strings.HasPrefix(r.Text, CodeNotFound+":"), r.Text)
}

// 受限的一段只放行 item_list；tell_owner 在提问且把选项写在正文里时附 Tip；主线近况带「在做的事项」。
func TestItemRestrictedTellAndBrief(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	call := func(name, args, variant string) threads.HostToolResult {
		return e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, ToolCallID: name + variant + args,
			Name: name, Args: json.RawMessage(args), OwnerTurn: true, Variant: variant})
	}
	r := call(ToolItemAdd, `{"icon":"nf-md-bug","title":"x"}`, research.VariantMainRestricted)
	assert.True(t, strings.HasPrefix(r.Text, CodeNotAvailable+":"), r.Text)
	assert.False(t, call(ToolItemList, `{}`, research.VariantMainRestricted).IsError)

	resultMap(t, call(ToolItemAdd, `{"icon":"nf-md-bug","title":"Ship the release","doneMeans":"tag pushed"}`, ""))
	resultMap(t, call(ToolItemAdd, `{"icon":"nf-md-bug","title":"Later","status":"planned"}`, ""))
	resultMap(t, call(ToolItemUpdate, `{"number":1,"status":"waiting","note":"CI on the tag"}`, ""))
	brief := e.c.itemsBrief(e.ctx, "bot_primary")
	assert.Contains(t, brief, "### 在做的事项")
	assert.Less(t, strings.Index(brief, "#1 Ship the release · waiting（在等：CI on the tag） · 完成标准：tag pushed"), strings.Index(brief, "#2 Later · planned"))
	full, err := e.c.mainBrief(e.ctx, main.ID)
	require.NoError(t, err)
	assert.Contains(t, full, "### 在做的事项")
	assert.Contains(t, mainGuide, "Work items")

	m := resultMap(t, call(ToolTellOwner, `{"text":"Should I merge now? Reply A or B."}`, ""))
	assert.Contains(t, m["tip"], "Posted. Tip:")
	m = resultMap(t, call(ToolTellOwner, `{"text":"Merged and deployed."}`, ""))
	assert.Nil(t, m["tip"])
}

// 事项通知里主人评论中的密钥引用照常生效；标题与完成标准 Bot 也能写，其中的不算主人授权。
func TestItemMailSecretMentions(t *testing.T) {
	e := newEnv(t, true)
	a := e.assistant()
	resultMap(t, e.call(a, ToolItemAdd, `{"icon":"nf-md-bug","title":"ship @s:title","doneMeans":"with @s:done"}`, true))
	sink := &itemMailSink{}
	e.c.autoDeliver = sink.deliver
	it, err := e.c.items.Get(e.ctx, "1")
	require.NoError(t, err)
	_, _, err = e.c.items.Comment(e.ctx, it.ID, "deploy with @s:mine", workitems.Actor{Kind: workitems.ActorOwner})
	require.NoError(t, err)
	e.c.flushItemMail(e.ctx)
	msgs := sink.messages()
	require.Len(t, msgs, 1)
	assert.True(t, msgs[0].OwnerRefs)
	assert.Equal(t, []string{"mine"}, secrets.ChatMentions(msgs[0].Text))
	assert.Contains(t, msgs[0].Text, "ship @ s:title")
}
