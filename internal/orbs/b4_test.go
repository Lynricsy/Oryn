package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// B4：等待快照时调用方离开（控制面重启、fork 续作被取消），任务仍在 provider 上跑；之后以同一快照 id 再调用加入
// 原任务，不再入队第二份快照。
func TestSnapshotJoinsInflightJobByID(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)

	gate := make(chan struct{})
	drv.mu.Lock()
	drv.snapGate = gate
	drv.mu.Unlock()
	snap := ids.Snapshot()
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, h.svc.Snapshot(short, orb.ID, snap), context.DeadlineExceeded)

	done := make(chan error, 1)
	go func() { done <- h.svc.Snapshot(ctx, orb.ID, snap) }()
	time.Sleep(100 * time.Millisecond)
	close(gate)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("续作应加入原任务并完成")
	}
	assert.Equal(t, 1, drv.countOps("snapshot"), "provider 只拍了一份")
	jl, err := h.st.Q.ListJobsByOrb(ctx, &orb.ID)
	require.NoError(t, err)
	n := 0
	for _, j := range jl {
		if j.Op == jobs.OpSnapshot {
			n++
		}
	}
	assert.Equal(t, 1, n, "只有一条 snapshot 任务")
}

// B4：放弃的项目快照构建保留跟踪行（退役、不展示），直到 delete_snapshot 成功才删行；入队删除失败时由周期回收补删。
func TestDiscardBuildKeepsTrackingRowUntilDeleted(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate}, false, nil)
	ctx := context.Background()
	prj := e.project("app", nil)
	snapID := ids.Snapshot()
	n, err := e.st.Q.InsertBuildingProjectSnapshot(ctx, db.InsertBuildingProjectSnapshotParams{
		ID: snapID, ProjectID: prj, ProviderID: e.provID, Type: "small", ConfigHash: "h", LineageAt: e.svc.nowMs(), CreatedAt: e.svc.nowMs(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	// 入队失败（provider 不存在，外键拒绝）：行已作废但仍在，等待补偿
	e.svc.discardBuild(ctx, "prov-missing", "", snapID)
	row := e.snapshot(snapID)
	assert.Equal(t, SnapshotRetired, row.State)
	assert.Equal(t, retireBuildFailed, *row.RetireReason)
	assert.Nil(t, row.GcJobID)
	assert.Empty(t, e.snapshots(prj), "放弃的构建不在项目快照列表里")
	assert.Empty(t, e.deletedSnaps())

	// 宽限内的周期回收不动它（提交可能还在进行）；过了 snapshotBuildStale 之后补删镜像，删除成功才删行
	e.svc.sweepSnapshots(ctx)
	assert.Nil(t, e.snapshot(snapID).GcJobID)
	e.skew.Store(int64(snapshotBuildStale + time.Minute))
	e.svc.sweepSnapshots(ctx)
	require.Eventually(t, func() bool {
		_, err := e.st.Q.GetProjectSnapshot(ctx, snapID)
		return err != nil && len(e.deletedSnaps()) == 1 && e.deletedSnaps()[0] == snapID
	}, 10*time.Second, 20*time.Millisecond)
}
