package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	histSent  = apigen.ComposerImageHistoryHistorySent
	histMaybe = apigen.ComposerImageHistoryHistoryMaybe
	histNone  = apigen.ComposerImageHistoryHistoryNone
)

func (l lineageScene) history(in ImageHistoryInput) apigen.ComposerImageHistory {
	l.t.Helper()
	out, err := l.s.ImageHistory(l.ctx, l.scope, in)
	require.NoError(l.t, err)
	return out
}

func (l lineageScene) mask(child string, parents ...string) {
	l.t.Helper()
	_, err := l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey(child), Parents: parents, Redacted: true, Name: child + annotatedSuffix, Device: "devA"})
	require.NoError(l.t, err)
}

// 打码前后要说清这张图是不是已经在对话历史里：同一个附件、放回来的那份、由它标注来的副本都算发过；刚选的没发过。
func TestImageHistorySent(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.upload("a", "a.png")
	l.upload("b", "b.png")
	b := ImageHistoryInput{Refs: []string{itemKey("b"), attID("b")}, Image: sumOf("B")}
	assert.Equal(t, histNone, l.history(b).History, "刚选的图不说它发过")
	l.chat("m1", []string{"A"}, []string{attID("a")})
	assert.Equal(t, histNone, l.history(b).History, "别的图发过不算它")
	for name, in := range map[string]ImageHistoryInput{
		"原附件":         {Refs: []string{attID("a")}},
		"放回输入框换了条目":   {Refs: []string{"back-1", attID("a")}},
		"字节相同的重新选了一次": {Refs: []string{"again-1"}, Image: sumOf("A")},
	} {
		got := l.history(in)
		assert.Equal(t, histSent, got.History, name)
		assert.False(t, got.FileKept, name)
	}

	// 遮好之后：历史里的是没遮的原图；遮好的那份自己发过不算
	l.mask("ax", attID("a"))
	l.upload("ax", "a-annotated.png")
	masked := ImageHistoryInput{Refs: []string{itemKey("ax"), attID("ax")}, Masked: true}
	assert.Equal(t, histSent, l.history(masked).History)
	l.mask("bx", itemKey("b"), attID("b"))
	l.upload("bx", "b-annotated.png")
	l.chat("m2", []string{"BX"}, []string{attID("bx")})
	sentCopy := ImageHistoryInput{Refs: []string{itemKey("bx"), attID("bx")}, Image: sumOf("BX")}
	assert.Equal(t, histSent, l.history(sentCopy).History, "再遮一处时，之前那份算发过")
	sentCopy.Masked = true
	assert.Equal(t, histNone, l.history(sentCopy).History, "发出去的一直是遮好的那份")
}

// 聊天里没有附件 id 的图（助手对话）标注后放进输入框：内容在转录里就是发过；来自环境的文件说不准，原文件还在。
func TestImageHistoryFromChatContent(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	l.chat("m1", []string{"A"}, nil)
	for child, data := range map[string]string{"arrow": "A", "envshot": "E"} {
		_, err := l.fromChat(child, data, false)
		require.NoError(t, err)
	}
	assert.Equal(t, apigen.ComposerImageHistory{History: histSent}, l.history(ImageHistoryInput{Refs: []string{itemKey("arrow")}}))
	assert.Equal(t, apigen.ComposerImageHistory{History: histMaybe, FileKept: true}, l.history(ImageHistoryInput{Refs: []string{itemKey("envshot")}}))
}

// 还在路上的也算发出；结果不明、写进过环境、别的对话用过的只说可能，不说明是哪条。
func TestImageHistoryQueuedAndMaybe(t *testing.T) {
	q := newQueueScene(t)
	ask := func(ref string) apigen.ComposerImageHistoryHistory {
		out, err := q.s.ImageHistory(q.ctx, q.th.id, ImageHistoryInput{Refs: []string{ref}})
		require.NoError(t, err)
		return out.History
	}
	require.NoError(t, q.st.Q.InsertAttachment(q.ctx, db.InsertAttachmentParams{ID: attPlain, ThreadID: &q.th.id, Name: "p.png", Mime: "image/png", CreatedAt: 1}))
	require.Equal(t, histNone, ask(attShot))
	q.th.mu.Lock()
	q.th.agentStatus = apigen.AgentStatusStarting
	q.th.mu.Unlock()
	q.sendKeyed(q.th.id, "hist-key-0001", `{"type":"prompt","message":"look","orynAttachments":["`+attPlain+`"]}`, noReply)
	assert.Equal(t, histSent, ask(attPlain), "还没写给 agent 也算")
	q.th.mu.Lock()
	q.th.agentStatus = apigen.AgentStatusReady
	q.th.mu.Unlock()
	q.send("prompt", "look", attShot)
	q.recv()
	q.recv()
	assert.Equal(t, histSent, ask(attShot), "还没读到也算")
	assert.Equal(t, histNone, ask(attCat))

	other := q.thread(q.orb("ready"), StateIdle)
	require.NoError(t, q.st.Q.GrantAttachment(q.ctx, db.GrantAttachmentParams{ThreadID: other.id, AttachmentID: attCat}))
	assert.Equal(t, histMaybe, ask(attCat))
	out, err := q.s.ImageHistory(q.ctx, other.id, ImageHistoryInput{Refs: []string{attShot}})
	require.NoError(t, err)
	gone, err := q.s.ImageHistory(q.ctx, other.id, ImageHistoryInput{Refs: []string{attID("GONE")}})
	require.NoError(t, err)
	assert.Equal(t, gone, out, "别的对话的附件与不存在的一样")
	assert.Equal(t, histMaybe, out.History)
}

// 首页还没有对话：刚选的图（线程附件、给助手的文件库文件）没有依据；别的对话用过同一张图时只说可能。
func TestImageHistoryHome(t *testing.T) {
	f := newFixture(t, Config{})
	home := lineageScene{f, HomeComposerID}
	home.upload("a", "a.png")
	require.NoError(t, f.st.Q.InsertAssistantFile(f.ctx, db.InsertAssistantFileParams{ID: aflCat, Name: "cat.png", Sha256: "c", Scope: "conversation", Source: "upload", CreatedAt: 1}))
	for _, ref := range []string{attID("a"), aflCat} {
		assert.Equal(t, apigen.ComposerImageHistory{History: histNone}, home.history(ImageHistoryInput{Refs: []string{ref}, Image: sumOf("A")}), ref)
	}

	th := f.thread(f.orb("ready"), StateIdle).id
	require.NoError(t, f.st.Q.InsertAttachment(f.ctx, db.InsertAttachmentParams{ID: attID("b"), ThreadID: &th, Name: "b.png", Mime: "image/png", Sha256: sumOf("B"), CreatedAt: 1}))
	again := ImageHistoryInput{Refs: []string{itemKey("again")}, Image: sumOf("B")}
	assert.Equal(t, histMaybe, home.history(again).History, "同一张图在别的对话里用过")
}

// 文件库里的图：原文件还在；为这份草稿上传的随草稿删除，不算。
func TestImageHistoryLibrary(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	require.NoError(t, l.st.Q.InsertAssistantFile(l.ctx, db.InsertAssistantFileParams{ID: aflShot, Name: "shot.png", Sha256: "s", Scope: "shared", Source: "upload", CreatedAt: 1}))
	require.NoError(t, l.st.Q.InsertAssistantFile(l.ctx, db.InsertAssistantFileParams{ID: aflCat, Name: "cat.png", Sha256: "c", Scope: "conversation", ThreadID: &l.scope, Source: "upload", CreatedAt: 1}))
	assert.Equal(t, apigen.ComposerImageHistory{History: histMaybe, FileKept: true}, l.history(ImageHistoryInput{Refs: []string{aflShot}}))
	assert.Equal(t, apigen.ComposerImageHistory{History: histNone}, l.history(ImageHistoryInput{Refs: []string{aflCat}}))
	l.chat("m1", nil, []string{aflShot})
	assert.Equal(t, apigen.ComposerImageHistory{History: histSent, FileKept: true}, l.history(ImageHistoryInput{Refs: []string{aflShot}}))
}

// 同一条里内容相同的两张图只遮一张：另一张作为同一来源登记，两张没遮的都不发送，遮好的那份能发；主人看过后可以只恢复那一张。
func TestTwinWithheldWithRedaction(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	for _, n := range []string{"a", "twin", "cat"} {
		l.upload(n, n+".png")
	}
	l.mask("ax", itemKey("a"), attID("a"), itemKey("twin"), attID("twin"))
	l.upload("ax", "a-annotated.png")
	assert.Equal(t, []string{attID("a"), attID("twin")}, l.withheldAmong(attID("a"), attID("twin"), attID("cat"), attID("ax")))
	// 接着补遮：仍然只有最新的那份能发，不需要确认
	l.mask("axx", itemKey("ax"), attID("ax"))
	l.upload("axx", "a-annotated-annotated.png")
	assert.Empty(t, l.withheldAmong(attID("axx")))

	l.restore("twin")
	assert.Equal(t, []string{attID("a"), attID("ax")}, l.withheldAmong(attID("a"), attID("twin"), attID("ax"), attID("axx")), "只恢复点的那一张")
}
