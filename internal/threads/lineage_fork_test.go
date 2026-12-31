package threads

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"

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
	// a 之后打了码，源环境里那份还没删掉：快照里也有。头一次删除失败，接着重试
	src.redact("a-hidden", "a", "m1")
	ft, err := src.s.get(src.ctx, fork.scope)
	require.NoError(t, err)
	orb := src.orb("ready")
	src.exec(`UPDATE threads SET orb_id = ? WHERE id = ?`, orb, fork.scope)
	ft.mu.Lock()
	ft.orbID = orb
	ft.mu.Unlock()
	got := map[string][]string{}
	failed := false
	src.s.SetAttachments(&stubAttachments{revoke: func(orbID, threadID string, ids []string) error {
		assert.Equal(t, orb, orbID)
		if !failed {
			failed = true
			return errors.New("link lost")
		}
		got[threadID] = append(got[threadID], ids...)
		return nil
	}})
	src.s.dropCopiedAttachments(src.ctx, ft, src.scope, th.orbID, orb)
	assert.Equal(t, []string{attID("n")}, got[neighbour.scope])
	assert.ElementsMatch(t, []string{attID("a"), attID("later"), attID("a-hidden")}, got[src.scope])
	assert.Zero(t, src.count(`SELECT COUNT(*) FROM orb_attachment_copies WHERE state = 1`))
}

// 分支继承来的图可能在两处：分支自己投递的，和随环境复制过来、放在原线程目录里的。打码后两处都删。
func TestForkRevokesBothCopies(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	type target struct{ orb, dir, ref string }
	got := make(chan target, 4)
	src.s.SetAttachments(&stubAttachments{revoke: func(orb, dir string, ids []string) error {
		for _, id := range ids {
			got <- target{orb, dir, id}
		}
		return nil
	}})
	src.upload("a", "a.png")
	src.chat("m1", []string{"A"}, []string{attID("a")})
	th, err := src.s.get(src.ctx, src.scope)
	require.NoError(t, err)
	require.NoError(t, src.s.noteCopies(src.scope, th.orbID, []string{attID("a")}))

	fork := src.fork("m1")
	ft, err := src.s.get(src.ctx, fork.scope)
	require.NoError(t, err)
	src.exec(`UPDATE threads SET orb_id = ? WHERE id = ?`, ft.orbID, fork.scope)
	src.s.dropCopiedAttachments(src.ctx, ft, src.scope, th.orbID, ft.orbID)
	require.NoError(t, src.s.noteCopies(fork.scope, ft.orbID, []string{attID("a")}))

	// 打码会同时通知来源和分支。原线程目录在两台环境各有一份，不能只看最先到的两次删除。
	src.redact("a-hidden", "a", "m1")
	want := []target{
		{th.orbID, src.scope, attID("a")},
		{ft.orbID, src.scope, attID("a")},
		{ft.orbID, fork.scope, attID("a")},
	}
	var deleted []target
	timeout := time.After(5 * time.Second)
	for range want {
		select {
		case d := <-got:
			deleted = append(deleted, d)
		case <-timeout:
			t.Fatalf("只删了 %v", deleted)
		}
	}
	assert.ElementsMatch(t, want, deleted)
}

// 不再进记忆的线程，复制出来的也不进：标记在建副本的同一次提交里抄好，副本再复制、来源删掉之后仍然有效。没有标记的副本照常。
func TestForkInheritsMemoryExclusion(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	src.upload("a", "a.png")
	src.chat("m1", []string{"A"}, []string{attID("a")})
	plain := src.fork("m1")
	mark := func(target string) {
		require.NoError(t, src.st.Q.InsertOwnerMemoryExclusion(src.ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: target, CreatedAt: 1}))
	}
	marks := func(id string) (assistant, project bool) {
		err := src.st.DB.QueryRow(`SELECT EXISTS (SELECT 1 FROM owner_memory_exclusions WHERE target_id = ?)`, id).Scan(&assistant)
		require.NoError(t, err)
		project, err = src.st.Q.IsThreadForgotten(src.ctx, id)
		require.NoError(t, err)
		return assistant, project
	}
	mark(src.scope)
	only := src.fork("m1")
	a, p := marks(only.scope)
	assert.True(t, a)
	assert.False(t, p, "只设了不进助手记忆，副本的工程记忆照常")
	mark("forgotten:" + src.scope)
	fork := src.fork("m1")
	fork.chat("m1", []string{"A"}, []string{attID("a")})
	again := fork.fork("m1")
	_, err := src.st.DB.Exec(`DELETE FROM threads WHERE id = ?`, src.scope)
	require.NoError(t, err)
	for _, id := range []string{fork.scope, again.scope} {
		a, p = marks(id)
		assert.True(t, a && p, id)
	}
	a, p = marks(plain.scope)
	assert.False(t, a || p, "来源没有标记时复制的")
}
