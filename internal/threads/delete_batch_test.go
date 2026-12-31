package threads

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

var (
	deleteBatchFailOnce atomic.Bool
	deleteBatchFailInit sync.Once
)

func installDeleteBatchFailure(t *testing.T) {
	t.Helper()
	deleteBatchFailInit.Do(func() {
		err := sqlite.RegisterScalarFunction("oryn_test_delete_batch_fail", 0, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			if deleteBatchFailOnce.CompareAndSwap(true, false) {
				return int64(1), nil
			}
			return int64(0), nil
		})
		require.NoError(t, err)
	})
}

func TestThreadRetiredOnlyAfterDeleteCommit(t *testing.T) {
	f := newFixture(t, Config{})
	short := f.coordThread("", KindAssistant, StateIdle)
	long := f.coordThread("", KindAssistant, StateIdle)
	// 跨过每批 500 条的边界，不能每提交一批就回收一次宿主目录。
	_, err := f.st.DB.ExecContext(f.ctx, `WITH RECURSIVE seq(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 501
	) INSERT INTO entries(thread_id, seq, file, entry_id, type, payload)
	SELECT ?, n, 'session.jsonl', 'entry-' || n, 'message', x'7B7D' FROM seq`, long.id)
	require.NoError(t, err)

	var retired []string
	f.s.cfg.ThreadRetired = func(id string, deleted bool) {
		assert.True(t, deleted)
		// 与宿主回收目录时一样，独立读连接必须已经看不到线程。
		_, err := f.st.Reader().GetThread(f.ctx, id)
		assert.ErrorIs(t, err, sql.ErrNoRows)
		retired = append(retired, id)
	}

	_, err = f.st.DB.ExecContext(f.ctx, `CREATE TRIGGER fail_thread_delete AFTER DELETE ON threads
		BEGIN SELECT RAISE(ABORT, 'rollback thread delete'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, f.s.Delete(f.ctx, short.id), "rollback thread delete")
	_, err = f.st.Reader().GetThread(f.ctx, short.id)
	require.NoError(t, err)
	require.Empty(t, retired, "最终事务回滚不能回收宿主目录")

	_, err = f.st.DB.ExecContext(f.ctx, `DROP TRIGGER fail_thread_delete`)
	require.NoError(t, err)
	require.NoError(t, f.s.Delete(f.ctx, short.id))
	require.Equal(t, []string{short.id}, retired)
	require.NoError(t, f.s.Delete(f.ctx, long.id))
	require.Equal(t, []string{short.id, long.id}, retired)
}

func TestDeleteThreadBatchFailureDoesNotCascade(t *testing.T) {
	installDeleteBatchFailure(t)
	f := newFixture(t, Config{})
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{
		ThreadID: th.id, File: "session.jsonl", EntryID: "entry-1", Type: "message", Payload: []byte(`{"message":{"role":"user","content":"hello"}}`),
	})
	require.NoError(t, err)
	_, err = f.st.DB.ExecContext(context.Background(), `CREATE TRIGGER delete_batch_failure BEFORE DELETE ON entries
		WHEN oryn_test_delete_batch_fail() = 1
		BEGIN SELECT RAISE(ABORT, 'injected batch failure'); END`)
	require.NoError(t, err)
	deleteBatchFailOnce.Store(true)

	var retired atomic.Int32
	f.s.cfg.ThreadRetired = func(id string, deleted bool) {
		if id == th.id && deleted {
			retired.Add(1)
		}
	}
	err = f.s.Delete(f.ctx, th.id)
	require.Error(t, err)

	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, th.id, row.ID, "批次失败后线程行不能被最终级联删除")
	var entries int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT count(*) FROM entries WHERE thread_id = ?`, th.id).Scan(&entries))
	assert.Equal(t, 1, entries, "失败的批次必须保持原子性")
	assert.Zero(t, retired.Load(), "真删除提交前不能触发 ThreadRetired")
	th.mu.Lock()
	assert.False(t, th.deleting, "批次失败后线程必须恢复可用状态")
	th.mu.Unlock()
	_, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err, "没有持久删除标记时，批次失败期间线程仍可见，主人可以稍后重试")

	line := msgLine("entry-2", "", "user", 2)
	raw, err := json.Marshal(apigen.LinkCtlEntriesAppendParams{
		ThreadID: th.id, File: "session-2.jsonl", BaseOffset: 0, EndOffset: int64(len(line) + 1),
		Lines: []string{line},
	})
	require.NoError(t, err)
	res, err := f.s.onAppend(f.ctx, th.orbID, raw)
	require.NoError(t, err)
	assert.True(t, res.(apigen.LinkCtlEntriesAppendResult).Accepted, "批次失败后仍应接受 agent 条目")
	var count int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT count(*) FROM entries WHERE thread_id = ?`, th.id).Scan(&count))
	assert.Equal(t, 2, count)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"retry"}`), nil))
	select {
	case orbID := <-f.orbs.wakes:
		assert.Equal(t, th.orbID, orbID, "批次失败后主人消息应重新唤醒 agent")
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}

	_, err = f.st.DB.ExecContext(context.Background(), `DROP TRIGGER delete_batch_failure`)
	require.NoError(t, err)
	require.NoError(t, f.s.Delete(f.ctx, th.id), "解除底层故障后，重试应完成删除")
	_, err = f.st.Q.GetThread(f.ctx, th.id)
	require.Error(t, err, "重试成功后线程行应消失")
	assert.Equal(t, int32(1), retired.Load(), "只在真删除提交后回调一次")
}
