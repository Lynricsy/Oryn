package threads

import (
	"context"
	"database/sql/driver"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"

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

func TestDeleteThreadBatchFailureDoesNotCascade(t *testing.T) {
	installDeleteBatchFailure(t)
	f := newFixture(t, Config{})
	th := f.coordThread("", KindAssistant, StateIdle)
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
	_, err = f.s.Get(f.ctx, th.id)
	require.NoError(t, err, "没有持久删除标记时，批次失败期间线程仍可见，主人可以稍后重试")
	_, err = f.st.DB.ExecContext(context.Background(), `DROP TRIGGER delete_batch_failure`)
	require.NoError(t, err)
	require.NoError(t, f.s.Delete(f.ctx, th.id), "解除底层故障后，重试应完成删除")
	_, err = f.st.Q.GetThread(f.ctx, th.id)
	require.Error(t, err, "重试成功后线程行应消失")
	assert.Equal(t, int32(1), retired.Load(), "只在真删除提交后回调一次")
}
