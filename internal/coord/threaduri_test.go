package coord

import (
	"encoding/json"
	"strings"
	"time"

	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func (e *env) readURI(caller db.Thread, url string) threads.ThreadURIResult {
	e.t.Helper()
	return e.c.ReadThreadURI(e.ctx, threads.ThreadURIRequest{ThreadID: caller.ID, Kind: caller.Kind, SpaceID: derefStr(caller.SpaceID), URL: url})
}

// thread://：工作线程按 thread.pull 的范围读（同项目可读、别的项目不行），协调对话按 read_thread 的范围读；
// 结果是最近的消息（不可信包裹）与联系方式说明，`thread://` 列出可读的线程。
func TestReadThreadURI(t *testing.T) {
	e := newEnv(t, true)
	alpha, beta := e.project("alpha"), e.project("beta")
	caller := e.threadOn(e.newOrb(), "", alpha, "")
	sibling := e.threadOn(e.newOrb(), "", alpha, "")
	e.addMessages(sibling.ID, [2]string{"user", "修一下登录页"}, [2]string{"assistant", "登录页已修好"}, [2]string{"user", "再加个记住我"})
	other := e.threadOn(e.newOrb(), "", beta, "")

	r := e.readURI(caller, "thread://"+sibling.ID)
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "oryn thread send "+sibling.ID)
	assert.Contains(t, r.Content, `<untrusted-thread-content thread="`+sibling.ID+`">`)
	assert.Contains(t, r.Content, "再加个记住我")

	r = e.readURI(caller, "thread://"+sibling.ID+"?tail=1")
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "再加个记住我")
	assert.NotContains(t, r.Content, "登录页已修好", "tail=1 只取最后一条")

	// URL 主机部分被规范成小写时照样认得
	r = e.readURI(caller, "thread://t"+sibling.ID[1:]+"/")
	assert.False(t, r.IsError, r.Content)

	for name, u := range map[string]string{
		"别的项目": "thread://" + other.ID,
		"不存在":  "thread://T-00000000-0000-7000-8000-000000000000",
	} {
		r = e.readURI(caller, u)
		assert.True(t, r.IsError, name)
		assert.Contains(t, r.Content, CodeForbidden+":", name)
	}
	r = e.readURI(caller, "thread://"+sibling.ID+"?tail=-1")
	assert.True(t, r.IsError)
	assert.Contains(t, r.Content, CodeInvalid+":")
	r = e.readURI(caller, "thread://"+sibling.ID+"?beforeSeq=1&aroundSeq=2")
	assert.True(t, r.IsError)

	r = e.readURI(caller, "thread://")
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "thread://"+sibling.ID)
	assert.NotContains(t, r.Content, other.ID)

	// 全局助手：任一线程可读，列表列出全部工作线程，联系方式是 send_message
	asst := e.row(e.assistant().ID)
	r = e.readURI(asst, "thread://"+other.ID)
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, "send_message with threadId "+other.ID)
	r = e.readURI(asst, "thread://")
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, other.ID)
	assert.Contains(t, r.Content, sibling.ID)

	// Space 协调者：列表只列本 Space 的线程
	sp := e.space("S", "")
	inSpace := e.threadOn(e.newOrb(), "", beta, sp.ID)
	chat := e.row(sp.ThreadID)
	r = e.readURI(chat, "thread://")
	require.False(t, r.IsError, r.Content)
	assert.Contains(t, r.Content, inSpace.ID)
	assert.NotContains(t, r.Content, sibling.ID)
}

// orb 内 thread.send / thread.get：主人在调用方线程里提及过、且在读取范围内的线程也能联系；没提及、或提及了但不在
// 范围内（别的项目、全自动 orb 上的平级）的仍然不行。
func TestContactMentionedThread(t *testing.T) {
	e := newEnv(t, true)
	alpha, beta := e.project("alpha"), e.project("beta")
	x := e.newOrb()
	caller := e.threadOn(x, "", alpha, "")
	sibling := e.threadOn(e.newOrb(), "", alpha, "")
	other := e.threadOn(e.newOrb(), "", beta, "")
	auto := e.newOrb()
	require.NoError(t, e.st.Q.SetOrbAutomation(e.ctx, db.SetOrbAutomationParams{Automation: true, ID: auto}))
	autoSibling := e.threadOn(auto, "", alpha, "")

	send := func(to string) error {
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: caller.ID, Target: to, Message: "hello"}))
		return err
	}
	get := func(to string) error {
		_, err := e.c.onThreadGet(e.ctx, x, raw(apigen.LinkCtlThreadGetParams{ThreadID: caller.ID, Target: to}))
		return err
	}
	assert.Equal(t, CodeForbidden, ctlCode(t, send(sibling.ID)), "没提及")
	assert.Equal(t, CodeForbidden, ctlCode(t, get(sibling.ID)), "没提及")

	for _, id := range []string{sibling.ID, other.ID, autoSibling.ID} {
		require.NoError(t, e.st.Q.AddThreadMention(e.ctx, db.AddThreadMentionParams{ThreadID: caller.ID, TargetID: id, CreatedAt: 1}))
	}
	require.NoError(t, send(sibling.ID), "提及过的同项目线程")
	require.NoError(t, get(sibling.ID))
	assert.Equal(t, CodeForbidden, ctlCode(t, send(other.ID)), "提及了但在别的项目")
	assert.Equal(t, CodeForbidden, ctlCode(t, send(autoSibling.ID)), "提及了但在全自动 orb 上")
}

// 端到端（真实 fakeomp）：agent 启动时登记 thread://，模型读 thread://<同项目线程> 时控制面应答；主人这条消息同时记下提及。
func TestThreadURIEndToEnd(t *testing.T) {
	e := newEnv(t, false)
	alpha := e.project("alpha")
	caller := e.threadOn(e.newOrb(), "", alpha, "")
	sibling := e.threadOn(e.newOrb(), "", alpha, "")
	e.addMessages(sibling.ID, [2]string{"user", "旧需求"})

	msg, err := json.Marshal(map[string]string{"type": "prompt", "message": "readuri thread://" + sibling.ID})
	require.NoError(t, err)
	require.NoError(t, e.th.Command(e.ctx, caller.ID, msg, nil))
	var text string
	require.Eventually(t, func() bool {
		text, _ = e.c.lastAssistantText(e.ctx, e.row(caller.ID), 2000)
		return text != ""
	}, 30*time.Second, 50*time.Millisecond)
	assert.True(t, strings.HasPrefix(text, "uri:ok:Thread "+sibling.ID+"."), text)
	ok, err := e.st.Q.HasThreadMention(e.ctx, db.HasThreadMentionParams{ThreadID: caller.ID, TargetID: sibling.ID})
	require.NoError(t, err)
	assert.True(t, ok, "主人亲发的消息记下提及")
}

// 输入框的线程候选与读取 / 联系范围一致：列出来的线程提及后一定读得到、发得出（回归：全自动 orb 上的平级线程曾被列出，
// 选中后却被 thread.send 拒绝）；别的项目、全自动 orb 上的平级、runner 与已归档的线程不列。
func TestMentionableThreadsMatchContact(t *testing.T) {
	e := newEnv(t, true)
	alpha, beta := e.project("alpha"), e.project("beta")
	sp := e.space("S", "")
	x := e.newOrb()
	caller := e.threadOn(x, "", alpha, sp.ID)
	sibling := e.threadOn(e.newOrb(), "", alpha, "")
	inSpace := e.threadOn(e.newOrb(), "", beta, sp.ID)
	other := e.threadOn(e.newOrb(), "", beta, "")
	auto := e.newOrb()
	require.NoError(t, e.st.Q.SetOrbAutomation(e.ctx, db.SetOrbAutomationParams{Automation: true, ID: auto}))
	autoSibling := e.threadOn(auto, "", alpha, "")
	_, runnerOrb, err := e.orbs.AddRunner("laptop", []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}, nil)
	require.NoError(t, err)
	runner := e.threadOn(runnerOrb, "", alpha, sp.ID)
	archived := e.threadOn(e.newOrb(), "", alpha, "")
	require.NoError(t, e.th.Archive(e.ctx, archived.ID))

	ids, err := e.c.MentionableThreads(e.ctx, caller.ID, "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{sibling.ID, inSpace.ID}, ids)
	for _, id := range []string{other.ID, autoSibling.ID, runner.ID, archived.ID, caller.ID} {
		assert.NotContains(t, ids, id)
	}
	for _, id := range ids {
		require.NoError(t, e.st.Q.AddThreadMention(e.ctx, db.AddThreadMentionParams{ThreadID: caller.ID, TargetID: id, CreatedAt: 1}))
		_, err := e.c.onThreadSend(e.ctx, x, raw(apigen.LinkCtlThreadSendParams{ThreadID: caller.ID, Target: id, Message: "hi"}))
		require.NoError(t, err, id)
		r := e.readURI(caller, "thread://"+id)
		require.False(t, r.IsError, r.Content)
	}

	// Space 协调对话：本 Space 的非 runner 线程（含调用方所在线程），都读得到
	chat := e.row(sp.ThreadID)
	ids, err = e.c.MentionableThreads(e.ctx, chat.ID, "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{caller.ID, inSpace.ID}, ids)
	for _, id := range ids {
		r := e.readURI(chat, "thread://"+id)
		require.False(t, r.IsError, r.Content)
	}

	// 全局助手：全部未归档的工作线程
	ids, err = e.c.MentionableThreads(e.ctx, e.assistant().ID, "")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{caller.ID, sibling.ID, inSpace.ID, other.ID, autoSibling.ID, runner.ID}, ids)

	_, err = e.c.MentionableThreads(e.ctx, "T-00000000-0000-7000-8000-000000000000", "")
	assert.Equal(t, CodeNotFound, errCode(err))
}

// 候选先按标题过滤、按最近活动排序，再取前 maxThreadList 条：比前 100 条都旧的线程也能按标题搜到（回归：服务端先截
// 100 条、网页再搜标题时找不到）；协调对话的候选不按置顶排（threads.List 置顶在前）。
func TestMentionableThreadsFilterBeforeCap(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	sp := e.space("S", "")
	x := e.newOrb()
	caller := e.threadOn(x, "", alpha, sp.ID)
	set := func(id, title string, at int64, pinned bool) {
		t.Helper()
		_, err := e.st.DB.ExecContext(e.ctx, "UPDATE threads SET title = ?, updated_at = ?, pinned = ? WHERE id = ?", title, at, pinned, id)
		require.NoError(t, err)
	}
	old := e.threadOn(x, "", alpha, sp.ID)
	set(old.ID, "Ancient Login Bug", 1, false)
	for i := range maxThreadList + 5 {
		set(e.threadOn(x, "", alpha, sp.ID).ID, "newer", int64(100+i), false)
	}

	ids, err := e.c.MentionableThreads(e.ctx, caller.ID, "")
	require.NoError(t, err)
	assert.Len(t, ids, maxThreadList)
	assert.NotContains(t, ids, old.ID, "不过滤时最旧的被上限截掉")
	ids, err = e.c.MentionableThreads(e.ctx, caller.ID, " login ")
	require.NoError(t, err)
	assert.Equal(t, []string{old.ID}, ids, "工作线程：按标题（不区分大小写）在上限之前过滤")

	chat := e.row(sp.ThreadID)
	ids, err = e.c.MentionableThreads(e.ctx, chat.ID, "LOGIN")
	require.NoError(t, err)
	assert.Equal(t, []string{old.ID}, ids, "Space 对话：同样在上限之前过滤")

	// 置顶的旧线程不排到前面
	set(old.ID, "Ancient Login Bug", 1, true)
	ids, err = e.c.MentionableThreads(e.ctx, chat.ID, "")
	require.NoError(t, err)
	require.Len(t, ids, maxThreadList)
	assert.NotContains(t, ids, old.ID, "置顶不影响排序与截断")
	ids, err = e.c.MentionableThreads(e.ctx, e.assistant().ID, "")
	require.NoError(t, err)
	assert.NotEqual(t, old.ID, ids[0], "全局助手：最新的在前，不看置顶")
}
