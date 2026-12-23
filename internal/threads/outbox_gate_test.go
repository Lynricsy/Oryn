package threads

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 控制面重启后的续投要按轮到它、写出它那一刻的状态决定，不按启动时的快照（resumeVerdict）。

// resumeQueue 是重启后的一队线程：前 resumeParallel 条占满名额，target 排在其后，after 再后一条（轮到它就说明 target 已经处理过）。
type resumeQueue struct {
	*fixture
	blockers      []*thread
	target, after *thread // 重启前的，只取 id 与 orbID
	seq           int64
}

const gatedText = "排着的"

func newResumeQueue(t *testing.T, frame string) *resumeQueue {
	t.Helper()
	f := newFixture(t, Config{})
	f.s.recallWait = 0
	f.attachment(attShot, nil)
	f.attachment(attPlain, nil)
	add := func(i int, frame string) *thread {
		th := f.thread(f.orb("ready"), StateIdle)
		th.mu.Lock()
		th.agentStatus, th.starting = apigen.AgentStatusStarting, true
		th.mu.Unlock()
		f.sendKeyed(th.id, fmt.Sprintf("gate-key-%d", i), frame, noReply)
		_, err := f.st.DB.Exec(`UPDATE thread_sends SET created_at = ? WHERE thread_id = ?`, time.Now().Add(-time.Minute).UnixMilli()+int64(i), th.id)
		require.NoError(t, err)
		f.setOrbState(th.orbID, "stopped")
		return th
	}
	q := &resumeQueue{seq: 1 << 40}
	for i := range resumeParallel {
		q.blockers = append(q.blockers, add(i, promptText("占位")))
	}
	q.target = add(resumeParallel, frame)
	q.after = add(resumeParallel+1, promptText("后一条"))
	q.fixture = f.restart()
	q.s.recallWait = 0
	for len(q.orbs.wakes) > 0 {
		<-q.orbs.wakes
	}
	q.s.cfg.ProvisionTimeout = time.Minute
	q.s.ResumeSends()
	var first []string
	for range resumeParallel {
		first = append(first, q.nextWake())
	}
	for _, b := range q.blockers {
		require.Contains(t, first, b.orbID)
	}
	return q
}

func (q *resumeQueue) nextWake() string {
	q.t.Helper()
	select {
	case id := <-q.orbs.wakes:
		return id
	case <-time.After(10 * time.Second):
		q.t.Fatal("没有轮到下一个")
		return ""
	}
}

// ready 让一条线程的 orb 与 agent 就绪，返回 agent 的流。
func (q *resumeQueue) ready(id, orb string) *agentConn {
	q.t.Helper()
	th, err := q.s.get(q.ctx, id)
	require.NoError(q.t, err)
	q.setOrbState(orb, "ready")
	q.seq++
	q.s.applyOrbState(orb, orbStateReady, q.seq, false)
	return onProc(th, "bootA.1", q.s)
}

// release 空出一个名额。
func (q *resumeQueue) release() {
	q.t.Helper()
	b := q.blockers[0]
	q.blockers = q.blockers[1:]
	q.ready(b.id, b.orbID)
}

// ownerPauses 是主人停机 / 冻结：状态、事件与通知。
func (q *resumeQueue) ownerPauses(orb, to, state string) {
	q.t.Helper()
	_, err := q.st.DB.Exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, ?, 'ready', ?, '{"reason":"manual"}')`, orb, time.Now().UnixMilli(), to)
	require.NoError(q.t, err)
	for _, st := range []string{to, state} {
		q.setOrbState(orb, st)
		q.seq++
		q.s.handleOrbEvent(q.ctx, OrbEvent{OrbID: orb, Kind: OrbEventState, From: "ready", To: st, Seq: q.seq})
	}
}

// withdraw 把那条记成已撤回（界面上现在没有这个入口）。
func (q *resumeQueue) withdraw() {
	q.t.Helper()
	n, err := q.st.Q.SettleThreadSend(q.ctx, db.SettleThreadSendParams{State: sendDone, ThreadID: q.target.id, Key: fmt.Sprintf("gate-key-%d", resumeParallel)})
	require.NoError(q.t, err)
	require.EqualValues(q.t, 1, n)
}

func (q *resumeQueue) archive() {
	q.t.Helper()
	yes := true
	_, err := q.s.Patch(q.ctx, q.target.id, apigen.ThreadPatch{Archived: &yes})
	require.NoError(q.t, err)
}

// delivered 收 agent 实际收到的消息，直到 marker 也到了（它排在所有续投的后面）。答复途中的排队区查询。
func (q *resumeQueue) delivered(a *agentConn) []string {
	q.t.Helper()
	th, err := q.s.get(q.ctx, q.target.id)
	require.NoError(q.t, err)
	q.sendKeyed(q.target.id, "gate-marker", promptText("压轴"), noReply)
	var got []string
	require.Eventually(q.t, func() bool {
		for _, fr := range sent(a) {
			if strings.Contains(fr, `"get_queue"`) {
				q.respond(th, fr, true, `{"steering":[],"followUp":[]}`)
			}
			got = append(got, fr)
		}
		return countText(got, "压轴") == 1
	}, 10*time.Second, 2*time.Millisecond, "%v", got)
	return got
}

func (q *resumeQueue) reason() string {
	q.t.Helper()
	d, err := q.s.GetComposerDraft(q.ctx, q.target.id)
	require.NoError(q.t, err)
	require.Len(q.t, d.Conflicts, 1)
	return d.Conflicts[0].Device[strings.LastIndex(d.Conflicts[0].Device, "-")+1:]
}

const gatedImages = `{"type":"prompt","message":"` + gatedText + `","images":[{"type":"image","mimeType":"image/png","data":"aGk=","orynRef":"` + attShot +
	`"},{"type":"image","mimeType":"image/png","data":"eW8=","orynRef":"` + attPlain + `"}]}`

func (q *resumeQueue) mask() {
	q.t.Helper()
	_, err := q.setWithheld(q.target.id, false, []string{attShot}, []string{"m1"})
	require.NoError(q.t, err)
}

// 排在名额后面时情况变了：轮到它时不叫醒，还给主人恰好一份（撤回、删除的没有）。
func TestQueuedResumeRechecksOnTurn(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(q *resumeQueue)
		why    returnReason // 空 = 什么也不还
	}{
		"主人停机": {func(q *resumeQueue) { q.ownerPauses(q.target.orbID, "stopping", "stopped") }, returnStopped},
		"主人冻结": {func(q *resumeQueue) { q.ownerPauses(q.target.orbID, "freezing", "frozen") }, returnStopped},
		"撤回":   {(*resumeQueue).withdraw, ""},
		"归档":   {(*resumeQueue).archive, returnArchived},
		"删除":   {func(q *resumeQueue) { require.NoError(q.t, q.s.Delete(q.ctx, q.target.id)) }, returnNone},
		"过了一小时": {func(q *resumeQueue) {
			_, err := q.st.DB.Exec(`UPDATE thread_sends SET created_at = ? WHERE thread_id = ?`, time.Now().Add(-61*time.Minute).UnixMilli(), q.target.id)
			require.NoError(q.t, err)
		}, returnExpired},
	} {
		t.Run(name, func(t *testing.T) {
			q := newResumeQueue(t, promptText(gatedText))
			tc.change(q)
			q.release()
			assert.Equal(t, q.after.orbID, q.nextWake(), "跳过它，直接轮到后一条")
			if tc.why == returnNone {
				return
			}
			if tc.why != "" {
				q.waitCopies(q.target.id, gatedText)
				assert.Equal(t, string(tc.why), q.reason())
			} else {
				assert.Empty(t, q.copies(q.target.id))
			}
			// 之后 orb 真的起来了，也收不到它
			_, err := q.st.DB.Exec(`UPDATE threads SET archived_at = NULL WHERE id = ?`, q.target.id)
			require.NoError(t, err)
			assert.Zero(t, countText(q.delivered(q.ready(q.target.id, q.target.orbID)), gatedText))
			assert.Empty(t, q.orbs.wakes)
		})
	}
}

// 核对过了、正要叫醒的那一刻才归档：不叫醒。
func TestQueuedResumeChangedWhileWaking(t *testing.T) {
	q := newResumeQueue(t, promptText(gatedText))
	q.orbs.mu.Lock()
	q.orbs.beforeWakeIf = func(orb string) {
		if orb == q.target.orbID {
			_, err := q.st.DB.Exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, q.target.id)
			assert.NoError(t, err)
		}
	}
	q.orbs.mu.Unlock()
	q.release()
	assert.Equal(t, q.after.orbID, q.nextWake())
	q.waitCopies(q.target.id, gatedText)
	assert.Equal(t, string(returnArchived), q.reason())
}

// 排队时主人点了停止：之前排着的还给主人，之后新发的照常送。
func TestQueuedResumeStopped(t *testing.T) {
	for how, stop := range map[string]func(q *resumeQueue){
		"取回": func(q *resumeQueue) { q.returnKeys(q.target.id, q.waitingKeys(q.target.id)...) },
		"清空排队": func(q *resumeQueue) {
			require.NoError(t, q.s.Command(q.ctx, q.target.id, json.RawMessage(`{"type":"queue_clear"}`), nil))
		},
	} {
		t.Run(how, func(t *testing.T) {
			q := newResumeQueue(t, promptText(gatedText))
			stop(q)
			q.waitCopies(q.target.id, gatedText)
			assert.Equal(t, string(returnStopped), q.reason())
			q.sendKeyed(q.target.id, "after-stop", promptText("停之后"), noReply)
			got := q.delivered(q.ready(q.target.id, q.target.orbID))
			assert.Zero(t, countText(got, gatedText))
			assert.Equal(t, 1, countText(got, "停之后"))
			assert.Len(t, q.copies(q.target.id), 1)
		})
	}
}

// 排队时图被打了码：叫醒并送达一次，不带那张图。
func TestQueuedResumeMasked(t *testing.T) {
	q := newResumeQueue(t, gatedImages)
	q.mask()
	q.release()
	require.Equal(t, q.target.orbID, q.nextWake())
	q.assertMasked(q.delivered(q.ready(q.target.id, q.target.orbID)))
}

func (q *resumeQueue) assertMasked(got []string) {
	q.t.Helper()
	n := 0
	for _, fr := range got {
		assert.NotContains(q.t, fr, "aGk=", "没打码的图")
		if strings.Contains(fr, gatedText) {
			n++
			assert.Contains(q.t, fr, "eW8=", "无关的图照常")
		}
	}
	assert.Equal(q.t, 1, n)
	assert.Empty(q.t, q.copies(q.target.id))
}

// 排队时主人自己打开了页面、把 orb 叫醒并送出：轮到它时不再叫醒，消息只送一次。
func TestQueuedResumeOwnerWokeFirst(t *testing.T) {
	q := newResumeQueue(t, promptText(gatedText))
	require.NoError(t, q.s.Wake(q.ctx, q.target.id))
	require.Equal(t, q.target.orbID, q.nextWake())
	a := q.ready(q.target.id, q.target.orbID)
	q.release()
	assert.Equal(t, q.after.orbID, q.nextWake(), "没有再叫醒它")
	assert.Equal(t, 1, countText(q.delivered(a), gatedText))
	assert.Empty(t, q.copies(q.target.id))
}

// 主人先叫醒、orb 还在启动时轮到它：同样不重复叫醒。
func TestQueuedResumeWhileOrbStarting(t *testing.T) {
	q := newResumeQueue(t, promptText(gatedText))
	require.NoError(t, q.s.Wake(q.ctx, q.target.id))
	require.Equal(t, q.target.orbID, q.nextWake())
	q.setOrbState(q.target.orbID, "waking")
	q.seq++
	q.s.handleOrbEvent(q.ctx, OrbEvent{OrbID: q.target.orbID, Kind: OrbEventState, From: "stopped", To: "waking", Seq: q.seq})
	q.release()
	assert.Equal(t, q.after.orbID, q.nextWake(), "没有再叫醒它")
	assert.Equal(t, 1, countText(q.delivered(q.ready(q.target.id, q.target.orbID)), gatedText))
}

// 已经为它叫醒了 orb、消息还没写给 agent 时情况变了：同样不送。
func TestResumeRechecksBeforeWrite(t *testing.T) {
	starting := func(t *testing.T, frame string) *resumeQueue {
		q := newResumeQueue(t, frame)
		q.release()
		require.Equal(t, q.target.orbID, q.nextWake())
		return q
	}
	t.Run("主人停机", func(t *testing.T) {
		q := starting(t, promptText(gatedText))
		q.ownerPauses(q.target.orbID, "stopping", "stopped")
		q.waitCopies(q.target.id, gatedText) // 停下时就还，不等超时
		assert.Equal(t, string(returnStopped), q.reason())
		assert.Zero(t, countText(q.delivered(q.ready(q.target.id, q.target.orbID)), gatedText))
		assert.Len(t, q.copies(q.target.id), 1)
	})
	t.Run("主人停机的通知还没到", func(t *testing.T) {
		q := starting(t, promptText(gatedText))
		_, err := q.st.DB.Exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, ?, 'ready', 'stopping', '{"reason":"manual"}')`, q.target.orbID, time.Now().UnixMilli()+1)
		require.NoError(t, err)
		assert.Zero(t, countText(q.delivered(q.ready(q.target.id, q.target.orbID)), gatedText))
		q.waitCopies(q.target.id, gatedText)
		assert.Equal(t, string(returnStopped), q.reason())
	})
	t.Run("撤回", func(t *testing.T) {
		q := starting(t, promptText(gatedText))
		q.withdraw()
		assert.Zero(t, countText(q.delivered(q.ready(q.target.id, q.target.orbID)), gatedText))
		assert.Empty(t, q.copies(q.target.id))
	})
	t.Run("归档", func(t *testing.T) {
		q := starting(t, promptText(gatedText))
		q.archive()
		a := q.ready(q.target.id, q.target.orbID)
		q.waitCopies(q.target.id, gatedText)
		assert.Zero(t, countText(sent(a), gatedText))
	})
	t.Run("打码", func(t *testing.T) {
		q := starting(t, gatedImages)
		q.mask()
		q.assertMasked(q.delivered(q.ready(q.target.id, q.target.orbID)))
	})
}
