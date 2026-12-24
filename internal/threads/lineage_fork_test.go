package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// fork 在 entry 处复制环境地 fork；副本 orb 不会真的建出来，换成一台现成的。
func (l lineageScene) fork(entry string) lineageScene {
	l.t.Helper()
	c, err := l.s.Fork(l.ctx, l.scope, &entry, "copy")
	require.NoError(l.t, err)
	th, err := l.s.get(l.ctx, c.ID)
	require.NoError(l.t, err)
	// 后台建好 orb 才写 orbID：不等它，下面换上的会被它盖掉
	require.Eventually(l.t, func() bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		return th.orbID != "" && !th.forkRunning
	}, 10*time.Second, time.Millisecond)
	orb := l.orb("ready")
	th.mu.Lock()
	th.orbID = orb
	th.mu.Unlock()
	return lineageScene{l.fixture, c.ID}
}

func (l lineageScene) listed() []string {
	l.t.Helper()
	rows, err := l.st.Q.ListUsableAttachments(l.ctx, l.scope)
	require.NoError(l.t, err)
	var out []string
	for _, a := range rows {
		out = append(out, a.ID)
	}
	return out
}

// 在早期消息处 fork：分叉点之前的附件照常可用；之后发的、草稿里的对它来说不存在，标记也不列给它。哪一边打码，两边、各层都是同一份。
func TestForkSharesRedactionsNotAccess(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	for _, n := range []string{"a", "b", "later", "draft"} {
		src.upload(n, n+".png")
	}
	src.chat("m1", []string{"A", "B"}, []string{attID("a"), attID("b")})
	src.chat("m2", []string{"L"}, []string{attID("later")})
	src.annotate("ax", "a", true) // 副本只在原线程的草稿里
	fork := src.fork("m1")
	fork.chat("m1", []string{"A", "B"}, []string{attID("a"), attID("b")})
	grand := fork.fork("m1")
	grand.chat("m1", []string{"A", "B"}, []string{attID("a"), attID("b")})
	src.redact("dx", "draft", "m9")

	for _, l := range []lineageScene{fork, grand} {
		assert.Equal(t, []string{attID("a"), attID("b")}, l.listed())
		requireCode(t, CheckWithheld(l.ctx, l.st.Q, l.scope, []string{attID("a")}), CodeAttachmentWithheld)
		assert.NoError(t, CheckWithheld(l.ctx, l.st.Q, l.scope, []string{attID("b")}))
		// 与不存在的附件一样：不点名、不透露打过码
		for _, id := range []string{attID("later"), attID("draft"), attID("ax"), attID("nothing")} {
			assert.NoError(t, CheckWithheld(l.ctx, l.st.Q, l.scope, []string{id}))
			_, err := l.setWithheld(l.scope, false, []string{id}, []string{"m8"})
			requireCode(t, err, "attachment_not_found")
			require.NoError(t, l.inline("prompt", "X", id))
			_, err = l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: "c-" + id[len(id)-8:], Image: sumOf(id), Near: []string{id}, Name: "x.png", Redacted: true, Device: "d"})
			require.NoError(t, err)
		}
		rec, err := getWithheld(l.ctx, l.st.Q, l.scope)
		require.NoError(t, err)
		var refs []string
		for _, it := range rec.Items {
			if isAttachmentRef(it.Ref) {
				refs = append(refs, it.Ref)
			}
		}
		assert.Equal(t, []string{attID("a")}, refs)
		for _, r := range rec.Redactions {
			if r.Mark == copyMark+itemKey("ax") {
				require.NotNil(t, r.Elsewhere)
				assert.Nil(t, r.Ref)
				assert.Empty(t, r.Name, "不透露副本的名字")
			}
		}
	}

	// 最里层从聊天大图打码：两边的原图都不再发送
	out, err := grand.fromChat("bx", "B", true)
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceMatched, *out.Source)
	for _, l := range []lineageScene{src, fork, grand} {
		requireCode(t, CheckWithheld(l.ctx, l.st.Q, l.scope, []string{attID("b")}), CodeAttachmentWithheld)
		requireCode(t, l.inline("prompt", "B", ""), CodeAttachmentWithheld)
	}

	// 原线程删掉：附件没有了，记录还在，从聊天里放回的原图照样不发送
	require.NoError(t, src.s.Delete(src.ctx, src.scope))
	_, err = src.st.Q.DeleteAttachment(src.ctx, attID("a"))
	require.NoError(t, err)
	assert.NotContains(t, fork.listed(), attID("a"))
	for _, l := range []lineageScene{fork, grand} {
		requireCode(t, l.inline("prompt", "A", ""), CodeAttachmentWithheld)
		_, err = l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: "back", Image: sumOf("A"), Near: []string{attID("a")}, Name: "image-1.png", Device: "d"})
		require.NoError(t, err)
		requireCode(t, l.inline("prompt", "A", "back"), CodeAttachmentWithheld)
	}
}

// 放回输入框的图，消息里列着的附件都查不到（删掉了、不属于这个线程）：无从知道打没打过码，先不发送，由主人确认。
func TestRestoredImageWithUnknownSource(t *testing.T) {
	l := newFixture(t, Config{}).scene()
	restore := func(child string, near ...string) (apigen.WithheldAttachments, error) {
		return l.s.RecordDerivation(l.ctx, l.scope, DerivationInput{Child: itemKey(child), Image: sumOf(child), Near: near, Name: "image-1.png", Device: "d"})
	}
	out, err := restore("gone", attID("gone"))
	require.NoError(t, err)
	assert.Equal(t, apigen.SourceAmbiguous, *out.Source)
	require.Equal(t, []string{itemKey("gone")}, l.withheldAmong(itemKey("gone")))
	requireCode(t, l.inline("prompt", "gone", itemKey("gone")), CodeAttachmentWithheld)
	_, err = l.s.SetWithheld(l.ctx, l.scope, WithheldInput{Refs: []string{itemKey("gone")}, Marks: out.Items[0].Marks, SeenRev: out.Rev, Device: "d", Release: true})
	require.NoError(t, err)
	require.NoError(t, l.inline("prompt", "gone", itemKey("gone")), "看过之后确认")

	// 助手对话的图片本来就没有附件：照常
	_, err = restore("chat")
	require.NoError(t, err)
	assert.Empty(t, l.withheldAmong(itemKey("chat")))
}

// 复制环境的 fork：快照里带着的附件文件，不属于它继承的消息的（包括同一台 orb 上别的线程的）在 agent 启动前删掉。
func TestForkDropsCopiedAttachments(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	for _, n := range []string{"a", "later"} {
		src.upload(n, n+".png")
	}
	src.chat("m1", []string{"A"}, []string{attID("a")})
	th, err := src.s.get(src.ctx, src.scope)
	require.NoError(t, err)
	neighbour := lineageScene{src.fixture, src.thread(th.orbID, StateIdle).id}
	neighbour.upload("n", "n.png")
	elsewhere := src.scene()
	elsewhere.upload("e", "e.png")
	fork := src.fork("m1")
	got := map[string][]string{}
	src.s.SetAttachments(&stubAttachments{revoke: func(orbID, threadID string, ids []string) error {
		assert.Equal(t, "orb-new", orbID)
		got[threadID] = ids
		return nil
	}})
	src.s.dropCopiedAttachments(src.ctx, fork.scope, src.scope, th.orbID, "orb-new")
	assert.Equal(t, map[string][]string{src.scope: {attID("later")}, neighbour.scope: {attID("n")}}, got)
}
