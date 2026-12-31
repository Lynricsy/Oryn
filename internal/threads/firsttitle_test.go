package threads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 没有标题的线程先用第一条消息的开头顶上，omp 的标题到了照常取代；主人起的名字不动。
func TestFirstMessageStandsInForTitle(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "\n  修一下登录页在窄屏上错位的问题，顺便看看注册页是不是也这样，都要截图\n细节如下"})
	require.NoError(t, err)
	assert.Equal(t, "修一下登录页在窄屏上错位的问题，顺便看看注册页是不是也这样，…", out.Title)
	assert.True(t, f.s.TitlePending(out.ID))
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	f.frame(th, `{"type":"session_info_update","sessionId":"s","title":"修复登录页窄屏布局"}`)
	got, err := f.s.Get(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Equal(t, "修复登录页窄屏布局", got.Title)
	assert.False(t, f.s.TitlePending(out.ID))

	// 建好时没有内容的线程：第一条消息送出时补上；自动消息的来源头行不算内容
	bare := f.thread(f.orb("ready"), StateIdle)
	_, err = f.st.DB.ExecContext(f.ctx, `UPDATE threads SET title = '' WHERE id = ?`, bare.id)
	require.NoError(t, err)
	attach(bare, fakeAgent(8), apigen.AgentStatusReady)
	require.NoError(t, f.s.Command(f.ctx, bare.id, json.RawMessage(`{"type":"prompt","message":"","images":[{"type":"image","data":"aGk=","mimeType":"image/png"}]}`), func(json.RawMessage) {}))
	got, err = f.s.Get(f.ctx, bare.id)
	require.NoError(t, err)
	assert.Equal(t, "图片", got.Title)
	assert.Equal(t, "查一下", f.s.standInText(f.ctx, "[Oryn schedule \"x\" · run #1 · automatic]\n查一下", 0, nil))
}

// 主人在已归档的线程里接着聊，线程回到列表；自动消息不会。
func TestOwnerMessageUnarchives(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	require.NoError(t, f.s.Archive(f.ctx, th.id))
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "回报"}, nil)
	require.Error(t, err)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"get_state"}`), func(json.RawMessage) {}))
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, got.ArchivedAt, "自动消息与只读查询不动归档")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"接着改"}`), func(json.RawMessage) {}))
	got, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.Nil(t, got.ArchivedAt)
}

// 首页直接向助手发的第一条消息不经过普通命令：新建与认领备用对话都要顶上标题。
func TestFirstAssistantMessageStandsInForTitle(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	out, err := f.s.CreateCoordinator(f.ctx, CoordinatorParams{Kind: KindAssistant, OrbID: orb, Prompt: "明早提醒我交周报"})
	require.NoError(t, err)
	assert.Equal(t, "明早提醒我交周报", out.Title)
	f.waitCoordinatorWake(orb) // 先收下新建对话的唤醒，不能把它当成备用对话的。
	out, err = f.s.ClaimSpare(f.ctx, f.readySpare(orb, fakeAgent(16)).id, CoordinatorParams{Prompt: "查一下天气"})
	require.NoError(t, err)
	got, err := f.s.Get(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Equal(t, "查一下天气", got.Title)
	assert.Equal(t, apigen.ThreadTitleSourceAuto, got.TitleSource)
}

// 顶替的标题是第一条消息的原文或附件名：公开分享从建好那一刻起就不带它，不依赖消息有没有落进会话记录；分叉也一样。
// 正式标题与主人起的照常显示。
func TestPublicTitleOmitsStandIn(t *testing.T) {
	f := newFixture(t, Config{})
	public := func(id string) string {
		row, err := f.st.Q.GetThread(f.ctx, id)
		require.NoError(t, err)
		return PublicTitle(row)
	}
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "我的住址是某某路"})
	require.NoError(t, err)
	require.Equal(t, "我的住址是某某路", out.Title, "主人看到的不带标记")
	var n int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT count(*) FROM entries WHERE thread_id = ?`, out.ID).Scan(&n))
	require.Zero(t, n, "首条消息还没落进会话记录")
	assert.Empty(t, public(out.ID))

	// 只有附件：文件名同样不公开
	_, err = f.st.DB.ExecContext(f.ctx, `INSERT INTO attachments (id, name, mime, size, sha256, created_at) VALUES ('att_x', '张三体检报告.pdf', 'application/pdf', 1, 'x', 1)`)
	require.NoError(t, err)
	bare := f.thread(f.orb("ready"), StateIdle)
	_, err = f.st.DB.ExecContext(f.ctx, `UPDATE threads SET title = '' WHERE id = ?`, bare.id)
	require.NoError(t, err)
	f.s.standIn(f.ctx, bare, "", 0, []string{"att_x"})
	got, err := f.s.Get(f.ctx, bare.id)
	require.NoError(t, err)
	assert.Equal(t, "张三体检报告.pdf", got.Title)
	assert.Empty(t, public(bare.id))

	// 主人改别的（置顶）不会让它变成公开标题；正式标题到了、主人改名之后才显示
	pin := true
	_, err = f.s.Patch(f.ctx, out.ID, apigen.ThreadPatch{Pinned: &pin})
	require.NoError(t, err)
	assert.Empty(t, public(out.ID))
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	f.frame(th, `{"type":"session_info_update","sessionId":"s","title":"整理收件地址"}`)
	assert.Equal(t, "整理收件地址", public(out.ID))
	name := "体检"
	_, err = f.s.Patch(f.ctx, bare.id, apigen.ThreadPatch{Title: &name})
	require.NoError(t, err)
	assert.Equal(t, "体检", public(bare.id))
}
