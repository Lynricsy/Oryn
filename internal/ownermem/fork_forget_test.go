package ownermem_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 和创建工作副本一样，线程、标记、继承界限同事务入库，转录另行重发。
func (e *env) forkMemory(ctx context.Context, parent, id string) error {
	return e.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateThread(ctx, db.CreateThreadParams{
			ID: id, Kind: "work", TitleSource: "auto", State: "idle", StateChangedAt: 1, SessionDir: id,
			ParentThreadID: &parent, ForkedFromEntryID: new("e1"), ImageScope: new("A"), CreatedAt: 1, UpdatedAt: 1,
		}); err != nil {
			return err
		}
		if err := q.CopyThreadExclusion(ctx, db.CopyThreadExclusionParams{Source: parent, Fork: id}); err != nil {
			return err
		}
		return q.InheritOwnerMemoryBoundary(ctx, db.InheritOwnerMemoryBoundaryParams{Source: parent, Fork: id, Now: 1})
	})
}

func (e *env) checkForkAfterRestore(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	e.turns(t, id, 0, 2)
	e.touch(t, id, time.Hour)
	require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, id, new(false)))
	before := e.retainCount()
	e.scan(t)
	body := e.retainedText(before)
	assert.False(t, strings.Contains(body, "第 0 个问题"), "%s 重新写入了从 A 复制的旧话", id)
	assert.Equal(t, 1, strings.Count(body, "第 1 个问题"), "%s 自己的新话应写一次", id)
	quote := "第 0 个问题"
	got, err := e.svc.Remember(ctx, id, "不能重记", &quote)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitPending, got.Status, id)
}

func TestGrandchildDuringForget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "A", "work", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))
	require.NoError(t, e.forkMemory(ctx, "A", "B"))
	e.turns(t, "B", 0, 1)
	e.touch(t, "B", time.Hour)
	// B 已读完旧界限，正在等远端回复。此时遗忘 A，不能在事务里等 B，也不能让 B 的旧进度覆盖新界限。
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	e.setFake(func(f *fakeHS) { f.beforeRetain = sync.OnceFunc(func() { close(entered); <-resume }) })
	scanned := make(chan error, 1)
	go func() { _, err := e.svc.Scan(ctx); scanned <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	forgot := make(chan error, 1)
	go func() { _, err := e.svc.ForgetSource(ctx, "A"); forgot <- err }()
	// 旧实现已枚举完却等着 B；新实现不等 B 就能提交。两种情况下都在 B 的写入返回前建 C。
	require.Eventually(t, func() bool { return len(forgot) != 0 || e.svc.ForgetWaiting("B") }, 10*time.Second, time.Millisecond)
	err := e.forkMemory(ctx, "B", "C")
	release()
	require.NoError(t, err)
	require.NoError(t, <-forgot)
	require.NoError(t, <-scanned)
	assert.Contains(t, e.hs.deletes, "thread:B:0", "在途请求结束后立刻清掉已经发出的旧块")
	e.checkForkAfterRestore(t, "C")
	e.checkForkAfterRestore(t, "B")
}

func TestLegacyWatermarkReachesExistingForks(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, true)
	e.thread(t, "A", "work", "idle", 1, time.Hour)
	require.NoError(t, e.forkMemory(ctx, "A", "B"))
	require.NoError(t, e.forkMemory(ctx, "B", "C"))
	e.exec(t, `INSERT INTO owner_memory_sources(thread_id,kind,created_at,updated_at,progress) VALUES ('A','thread',1,1,'{"forgot":3}')`)
	for _, id := range []string{"A", "B", "C"} {
		require.NoError(t, e.st.Q.InsertOwnerMemoryExclusion(ctx, db.InsertOwnerMemoryExclusionParams{Kind: "thread", TargetID: id, CreatedAt: 1}))
	}
	// 传播中断不能只提交 A 的标识，否则下次启动会跳过 A。
	e.exec(t, `CREATE TRIGGER fail_upgrade BEFORE INSERT ON owner_memory_sources WHEN NEW.thread_id='C' BEGIN SELECT RAISE(FAIL,'补齐中断'); END`)
	assert.ErrorContains(t, e.svc.BackfillForgottenIDs(ctx), "补齐中断")
	e.exec(t, `DROP TRIGGER fail_upgrade`)
	require.NoError(t, e.svc.BackfillForgottenIDs(ctx))
	e.exec(t, `DELETE FROM threads WHERE id = 'A'`)
	e.enable(t)
	e.checkForkAfterRestore(t, "B")
	e.checkForkAfterRestore(t, "C")
}

func TestForgetForkTransactionRollsBack(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "A", "work", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))
	require.NoError(t, e.forkMemory(ctx, "A", "B"))
	e.exec(t, `CREATE TRIGGER fail_fork BEFORE INSERT ON owner_memory_sources WHEN NEW.thread_id='B' BEGIN SELECT RAISE(FAIL,'传播失败'); END`)
	_, err := e.svc.ForgetSource(ctx, "A")
	require.ErrorContains(t, err, "传播失败")
	excl, err := e.svc.Exclusions(ctx)
	require.NoError(t, err)
	assert.Empty(t, excl.Items, "失败不应留下排除标记")
	assert.Empty(t, e.hs.deletes, "事务成功前不能删远端块")
	quote := "第 0 个问题"
	got, err := e.svc.Remember(ctx, "A", "主人原话", &quote)
	require.NoError(t, err)
	assert.Equal(t, apigen.OwnerMemoryExplicitActive, got.Status, "失败不应只遗忘 A")
}

func TestForgetAndForkConcurrent(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, true)
	e.enable(t)
	e.thread(t, "A", "work", "idle", 1, time.Hour)
	require.Equal(t, 1, e.scan(t))
	for i := range 12 {
		parent, child := fmt.Sprintf("B%d", i), fmt.Sprintf("C%d", i)
		// 每轮再遗忘一条新消息，让上一轮继承过的标识不能掩盖本轮的漏传。
		e.turns(t, "A", i+1, 1)
		require.NoError(t, e.forkMemory(ctx, "A", parent))
		e.turns(t, parent, 0, i+2)
		start, done := make(chan struct{}), make(chan error, 2)
		go func() { <-start; _, err := e.svc.ForgetSource(ctx, "A"); done <- err }()
		go func() { <-start; done <- e.forkMemory(ctx, parent, child) }()
		close(start)
		a, b := <-done, <-done
		require.NoError(t, a)
		require.NoError(t, b)
		e.turns(t, child, 0, i+3)
		e.touch(t, child, time.Hour)
		require.NoError(t, e.svc.DeleteExclusion(ctx, apigen.OwnerMemoryExclusionThread, child, new(false)))
		before := e.retainCount()
		e.scan(t)
		body := e.retainedText(before)
		require.Equal(t, 1, strings.Count(body, "主人："), child)
		require.Contains(t, body, fmt.Sprintf("第 %d 个问题", i+2))
	}
}
