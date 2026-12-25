package threads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// owed 是还欠主人一条通知的消息数。
func (f *fixture) owed() int {
	f.t.Helper()
	rows, err := f.st.Q.ListOwedThreadSendNotices(f.ctx)
	require.NoError(f.t, err)
	return len(rows)
}

// told 等到恰好 n 条结局回告，并像 notify 那样在通知落库时清掉标记。
func (r *outcomeRec) told(t *testing.T, f *fixture, n int) []SendOutcome {
	t.Helper()
	got := func() []SendOutcome { r.mu.Lock(); defer r.mu.Unlock(); return append([]SendOutcome{}, r.got...) }
	require.Eventually(t, func() bool { return len(got()) >= n }, 10*time.Second, 5*time.Millisecond)
	out := got()
	require.Len(t, out, n)
	for _, o := range out {
		require.NoError(t, f.st.Q.ClearThreadSendNotice(f.ctx, db.ClearThreadSendNoticeParams{ThreadID: o.ThreadID, Key: o.Key}))
	}
	return out
}

func reboot(t *testing.T, f *fixture) (*fixture, *outcomeRec) {
	t.Helper()
	g, rec := f.killed(), &outcomeRec{}
	g.s.SetSendOutcomes(rec.add)
	return g, rec
}

// 副本已经落库、通知还没发出，控制面就被强杀：重启后补上，恰好一条；发出之后再重启不再发；主人已经丢弃副本的不再补。补通知的行没有
// 正文，不会再送给 agent、再还一份，也不算没送达的消息。
func TestOwedNoticeSurvivesKill(t *testing.T) {
	for name, send := range map[string]func(f *fixture, th *thread){
		"命令行": func(f *fixture, th *thread) { f.sendKeyed(th.id, "", promptText("甲"), noReply) },
		"自动消息": func(f *fixture, th *thread) {
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "甲"}, nil)
			require.NoError(f.t, err)
		},
	} {
		for _, discard := range []bool{false, true} {
			t.Run(name+map[bool]string{true: "/已丢弃"}[discard], func(t *testing.T) {
				f, th := startingThread(t)
				a := onProc(th, "bootA.1", f.s)
				send(f, th)
				require.Equal(t, 1, f.accept(th, a))
				g, _, _, _ := again(t, f, th.id, "bootA.2", true)
				g.waitCopies(th.id, "甲")
				require.Eventually(t, func() bool { return g.owed() == 1 }, 10*time.Second, 5*time.Millisecond)
				if discard {
					_, err := g.st.DB.ExecContext(g.ctx, `DELETE FROM thread_composer_conflicts`)
					require.NoError(t, err)
				}

				h, rec := reboot(t, g)
				assert.Zero(t, h.openSends(th.id))
				h.s.ResumeSends()
				if discard {
					time.Sleep(outcomeWait + 200*time.Millisecond)
					assert.Empty(t, rec.got)
					return
				}
				out := rec.told(t, h, 1)
				assert.Equal(t, name == "自动消息", out[0].Auto)
				i, rec2 := reboot(t, h)
				i.s.ResumeSends()
				b := onProc(must(i.s.get(i.ctx, th.id)), "bootA.3", i.s)
				time.Sleep(outcomeWait + 200*time.Millisecond)
				assert.Empty(t, rec2.got)
				assert.Zero(t, countText(sent(b), "甲"))
				assert.Len(t, i.copies(th.id), 1)
			})
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// 发起方不再投的消息留给主人：副本、销账与「还欠通知」在同一个事务里；销账失败就什么也不留。
func TestKeepAuto(t *testing.T) {
	f, th := startingThread(t)
	rec := &outcomeRec{}
	f.s.SetSendOutcomes(rec.add)
	settled := 0
	ok := func(*db.Queries) error { settled++; return nil }
	require.ErrorIs(t, f.s.KeepAuto(f.ctx, th.id, "坏", false, func(*db.Queries) error { return context.Canceled }), context.Canceled)
	assert.Empty(t, f.copies(th.id))
	assert.Zero(t, f.owed())
	require.NoError(t, f.s.KeepAuto(f.ctx, th.id, "归档时的", true, ok))
	assert.Zero(t, f.owed(), "只留不通知")
	require.NoError(t, f.s.KeepAuto(f.ctx, th.id, "投不出的", false, ok))
	assert.Equal(t, 1, f.owed())
	assert.ElementsMatch(t, []string{"归档时的", "投不出的"}, f.copies(th.id))
	assert.True(t, rec.told(t, f, 1)[0].Auto)
	assert.ErrorIs(t, f.s.KeepAuto(f.ctx, "T-none", "x", false, ok), ErrNotFound)
	assert.Equal(t, 2, settled)
	assert.Zero(t, f.openSends(th.id))
}

// 不留副本的发起方：没有确认读到时标在它自己的记录上，按它说的通知或不通知。
func TestAutoRefsUncopied(t *testing.T) {
	for name, tell := range map[string]bool{"要通知": true, "不通知": false} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			newAutoSender(f)
			marked := make(chan []string, 4)
			uncopied := func(g *fixture) {
				src := g.s.autoSources["test"]
				src.Unconfirmed = func(_ context.Context, _ *db.Queries, ids []string) (bool, error) {
					marked <- ids
					return tell, nil
				}
				g.s.SetAutoSource("test", src)
			}
			uncopied(f)
			rec := &outcomeRec{}
			f.s.SetSendOutcomes(rec.add)
			a := onProc(th, "bootA.1", f.s)
			acks := make(chan error, 2)
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: autoText, Tag: "x_1", Refs: AutoRefs{Source: "test", IDs: []string{srcID}}}, func(err error) { acks <- err })
			require.NoError(t, err)
			require.Equal(t, 1, f.accept(th, a))
			require.NoError(t, <-acks)
			f.s.sendCheck = 5 * time.Millisecond
			th.mu.Lock() // 控制面没重启，agent 换了进程
			f.s.endProcLocked(th, "agent_exited")
			th.mu.Unlock()
			onProc(th, "bootA.2", f.s)
			select {
			case got := <-marked:
				assert.Equal(t, []string{srcID}, got)
			case <-time.After(10 * time.Second):
				t.Fatal("没有标在发起方的记录上")
			}
			if tell {
				assert.True(t, rec.told(t, f, 1)[0].NoCopy)
			}
			assert.Empty(t, f.copies(th.id))
			assert.Zero(t, f.openSends(th.id))
		})
	}
}

// 同一进程、应答丢了：用同一个键再写一次，从不先问（问过的键 Core 只会重放那次查询，这条就永远不执行）；前后各断线一次也一样。
func TestAutoRefsNeverAsked(t *testing.T) {
	f, th := startingThread(t)
	src := newAutoSender(f)
	a := onProc(th, "bootA.1", f.s)
	require.True(t, src.send(th.id, autoText, nil))
	first := sent(a)
	g, b, _, _ := again(t, f, th.id, "bootA.1", true)
	th2 := must(g.s.get(g.ctx, th.id))
	second := sent(b)
	g.s.reaskSends(th2)
	c := onProc(th2, "bootA.1", g.s)
	g.s.reaskSends(th2)
	third := sent(c)
	keys := map[string]bool{}
	for _, fr := range append(append(first, second...), third...) {
		assert.Empty(t, framesOfType(t, []string{fr}, "get_queue"))
		if countText([]string{fr}, autoText) == 1 {
			keys[frameKey([]byte(fr))] = true
		}
	}
	assert.Len(t, keys, 1)
	assert.Equal(t, 1, countText(second, autoText))
}

// 换环境期间暂持的自动投递，控制面重启后只由发起方再投；撤回还没写出的，记录也不留。
func TestAutoRefsHeldAndCancelled(t *testing.T) {
	bothRestarts(t, func(t *testing.T, kill bool) {
		f, th := startingThread(t)
		op := f.startSwap(th.orbID)
		require.True(t, newAutoSender(f).send(th.id, autoText, nil))
		g, a, _, _ := again(t, f, th.id, "bootA.1", kill)
		th2 := must(g.s.get(g.ctx, th.id))
		g.releaseNow(th2, op)
		assert.Zero(t, countText(sent(a), autoText))
		src := newAutoSender(g)
		require.True(t, src.send(th.id, autoText, nil))
		assert.Equal(t, 1, countText(sent(a), autoText))
	})
	f, th := startingThread(t)
	newAutoSender(f)
	cancel, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: autoText, Refs: AutoRefs{Source: "test", IDs: []string{srcID}}}, func(error) {})
	require.NoError(t, err)
	require.True(t, cancel())
	assert.Zero(t, f.openSends(th.id))
	assert.Zero(t, countText(sent(onProc(th, "bootA.1", f.s)), autoText))
}
