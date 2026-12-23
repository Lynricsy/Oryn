// Package storetest 给测试建库：迁移每个测试进程只跑一次，之后每个库从那份空库复制。
package storetest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
)

// empty 是跑完全部迁移、正常关闭（WAL 已并回）的空库文件内容。
var empty = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "oryn-storetest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		return nil, err
	}
	if err := st.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, store.FileName))
})

// Open 在 dir 建一个空库并打开，内容等同于在空目录上 store.Open；关闭由调用方负责。每次都写一份独立的文件，库之间不共享数据。
// 迁移里取当前时间的列（如 bots.created_at）是模板建成的时刻，不是本次调用的时刻；要测迁移本身请直接用 store.Open。
func Open(t testing.TB, ctx context.Context, dir string) *store.Store {
	t.Helper()
	b, err := empty()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, store.FileName), b, 0o600))
	st, err := store.Open(ctx, dir)
	require.NoError(t, err)
	return st
}

// Break 让对表 table 的读写都出错（模拟暂时读不到库），返回恢复函数；恢复前测试结束也无妨。
func Break(t testing.TB, st *store.Store, table string) (restore func()) {
	t.Helper()
	rename := func(from, to string) {
		t.Helper()
		_, err := st.DB.ExecContext(context.Background(), "ALTER TABLE "+from+" RENAME TO "+to)
		require.NoError(t, err)
	}
	rename(table, table+"_broken")
	return func() { t.Helper(); rename(table+"_broken", table) }
}
