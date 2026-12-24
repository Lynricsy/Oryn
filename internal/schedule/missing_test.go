package schedule

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (f *fixture) lose(orbID string) {
	f.exec(`UPDATE orbs SET state = 'failed', lost_at = 1, lost_reason = 'missing: gone' WHERE id = ?`, orbID)
}

func (f *fixture) find(orbID string) {
	f.exec(`UPDATE orbs SET state = 'ready', lost_at = NULL, lost_reason = NULL WHERE id = ?`, orbID)
}

// 环境丢失期间的周期定时：不投递、只通知一次、不计失败也不自动暂停；环境回来后照常。
func TestLostEnvironmentHoldsSchedule(t *testing.T) {
	f := newFixture(t)
	th, orb := f.thread(), f.orb()
	f.exec(`UPDATE threads SET orb_id = ? WHERE id = ?`, orb, th)
	s := f.putThread(th, Input{Name: "tick", Kind: KindEvery, Every: "1h", Prompt: "x"})
	f.lose(orb)
	for range 5 {
		f.advanceTick(time.Hour)
	}
	assert.Empty(t, f.th.Delivers())
	posts := f.n.Posts()
	require.Len(t, posts, 1)
	assert.Contains(t, posts[0].body, "cannot be found")
	sc := f.sched(s.ID)
	assert.True(t, sc.Enabled)
	assert.Zero(t, sc.Failures)
	for _, r := range f.runs(s.ID) {
		assert.Equal(t, runSkipped, r.Status)
		assert.Equal(t, reasonMissing, *r.Error)
	}
	_, err := f.s.RunNow(f.ctx, s.ID)
	requireCode(t, err, "orb_lost")

	f.find(orb)
	f.advanceTick(time.Hour)
	assert.Len(t, f.th.Delivers(), 1)
}

// 一次性定时遇到环境丢失：到点前就丢了的，和投递之后才发现、等到超时的，都留到环境回来再运行一次。
func TestLostEnvironmentKeepsOnce(t *testing.T) {
	for _, late := range []bool{false, true} {
		f := newFixture(t)
		f.th.cancelOK = true // 消息还在控制面排队，超时即撤回
		th, orb := f.thread(), f.orb()
		f.exec(`UPDATE threads SET orb_id = ? WHERE id = ?`, orb, th)
		at := f.clock.Now().Add(time.Minute).UnixMilli()
		s := f.putThread(th, Input{Name: "once", Kind: KindOnce, At: &at, Prompt: "x"})
		sent := 0
		if late {
			f.advanceTick(time.Minute)
			require.Len(t, f.th.Delivers(), 1)
			sent = 1
			f.lose(orb)
			f.state(th, apigen.ThreadStateError)
			f.timers.Fire(deliverTimeout)
			f.process()
		} else {
			f.lose(orb)
			f.advanceTick(time.Minute)
		}
		for range 3 {
			f.advanceTick(missingRetry)
		}
		assert.Len(t, f.th.Delivers(), sent)
		assert.Len(t, f.n.Posts(), 1)
		assert.Len(t, f.runs(s.ID), 1, "等待期间不反复记运行")
		assert.True(t, f.sched(s.ID).Enabled)
		f.find(orb)
		f.advanceTick(missingRetry)
		require.Len(t, f.th.Delivers(), sent+1, "late=%v", late)
		assert.False(t, f.sched(s.ID).Enabled)
		f.advanceTick(24 * time.Hour)
		assert.Len(t, f.th.Delivers(), sent+1)
	}
}

// 定时线程的保留策略不删除机器不见了的 orb。
func TestRetainKeepsLostOrb(t *testing.T) {
	f := newFixture(t)
	s := f.putNew(Input{Name: "n", Kind: KindEvery, Every: "1h", Prompt: "x", KeepLast: new(1)})
	var orbs []string
	for i := range 3 {
		th, orb := f.thread(), f.orb()
		orbs = append(orbs, orb)
		f.exec(`UPDATE threads SET orb_id = ?, schedule_id = ?, created_at = ? WHERE id = ?`, orb, s.ID, i+1, th)
	}
	f.lose(orbs[0])
	f.s.retain(f.ctx, f.sched(s.ID))
	f.orbs.mu.Lock()
	defer f.orbs.mu.Unlock()
	assert.Equal(t, orbs[1:2], f.orbs.deleted, "最近一个保留；机器不见了的不动；其余照常回收")
}
