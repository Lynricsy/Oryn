package threads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// lastUpsertOf 返回 sink 中线程 id 的最后一次 index.patch upsert；没有则 ok 为假。
func lastUpsertOf(sink *indexSink, id string) (apigen.Thread, bool) {
	ups := sink.snapshot()
	for i := len(ups) - 1; i >= 0; i-- {
		if ups[i].ID == id {
			return ups[i], true
		}
	}
	return apigen.Thread{}, false
}

// childCountPair 取线程摘要里的 [子线程数, 完成的子线程数]（缺省按 0）。
func childCountPair(th apigen.Thread) [2]int {
	var c [2]int
	if th.ChildCount != nil {
		c[0] = *th.ChildCount
	}
	if th.ChildDoneCount != nil {
		c[1] = *th.ChildDoneCount
	}
	return c
}

// 父线程自身静止时，派出的子线程的 working → idle、删除都要推送父线程的新计数：
// Web 按 index.patch 累积得到的父线程计数须与 REST 重新读取的一致，不靠重连修正。
// fork 出的线程在侧栏是独立线程，不计入父线程的子线程数。
func TestChildChangesPublishParentCounts(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &indexSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")

	parent := f.thread(orb, StateIdle)
	leaf := "e1"
	parent.mu.Lock()
	parent.leaf = &leaf
	parent.mu.Unlock()
	attach(parent, fakeAgent(8), apigen.AgentStatusReady)

	// Web 初次 index 快照里已持有的父线程摘要
	snap, err := f.s.Get(f.ctx, parent.id)
	require.NoError(t, err)
	webCounts := func() [2]int {
		if u, ok := lastUpsertOf(sink, parent.id); ok {
			return childCountPair(u)
		}
		return childCountPair(snap)
	}
	restCounts := func() [2]int {
		g, err := f.s.Get(f.ctx, parent.id)
		require.NoError(t, err)
		return childCountPair(g)
	}

	// 1) fork（env=copy：接口同步写入子线程行并返回，快照与建 orb 在后台）
	forked, err := f.s.Fork(f.ctx, parent.id, nil, "copy")
	require.NoError(t, err)
	require.NotNil(t, forked.ParentThreadID)
	assert.Equal(t, [2]int{0, 0}, restCounts(), "fork 不计入子线程数")
	assert.Equal(t, restCounts(), webCounts())

	// 2) 另一个子线程 working → idle（父线程推送在子线程锁外异步进行）
	childID := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: childID, OrbID: &orb, ParentThreadID: &parent.id,
		TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(childID), CreatedAt: 1, UpdatedAt: 1}))
	child, err := f.s.get(f.ctx, childID)
	require.NoError(t, err)
	attach(child, fakeAgent(8), apigen.AgentStatusReady)
	f.s.onFrame(f.ctx, child, orb, []byte(`{"type":"agent_start"}`))
	require.Equal(t, StateWorking, child.state)
	assert.Eventually(t, func() bool { return webCounts() == [2]int{1, 0} }, 2*time.Second, 10*time.Millisecond,
		"子线程离开 idle 后应推送父线程计数")
	f.s.onFrame(f.ctx, child, orb, []byte(`{"type":"agent_end"}`))
	require.Equal(t, StateIdle, child.state)
	assert.Equal(t, [2]int{1, 1}, restCounts())
	assert.Eventually(t, func() bool { return webCounts() == restCounts() }, 2*time.Second, 10*time.Millisecond,
		"子线程进入 idle 后应推送父线程完成计数")

	// 3) 删除子线程（先摘掉不连 link 的假 agent，避免 close 时解引用空流）
	child.mu.Lock()
	child.agent = nil
	child.mu.Unlock()
	require.NoError(t, f.s.Delete(f.ctx, childID))
	assert.Equal(t, [2]int{0, 0}, restCounts())
	assert.Equal(t, restCounts(), webCounts(), "删除子线程后应推送父线程计数")
}
