package storetest

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Reads 接管 st 的查询入口（Q 与 Reader()），记下每次查询，并能让其中恰好一次超时（或被占用，见 Busy）：用来逐个验证一条路径上的每次读库。
// 直接用 st.DB、st.ReadDB 与事务内的查询不经过它。
type Reads struct {
	mu    sync.Mutex
	names []string
	fail  int
	busy  *sql.DB
}

// WatchReads 在 st 上装好 Reads；须在被测服务使用 st 之前调用，对 st 的整个生命期有效。
func WatchReads(st *store.Store) *Reads {
	r := &Reads{fail: -1}
	st.Q, st.ReadQ = db.New(&watchedDB{st.DB, r}), db.New(&watchedDB{st.ReadDB, r})
	return r
}

// Reset 清空记录；fail 是接下来要失败的那一次（从 0 数），负数为都不失败。
func (r *Reads) Reset(fail int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names, r.fail = nil, fail
}

// Busy 让之后注入的失败从超时换成真实的 SQLITE_BUSY：查询落到一个被别的连接独占的库上。
func (r *Reads) Busy(t testing.TB) {
	t.Helper()
	ctx := context.Background()
	dsn := "file:" + filepath.Join(t.TempDir(), "busy.db")
	locked, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = locked.Close() })
	holder, err := locked.Conn(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = holder.Close() })
	_, err = holder.ExecContext(ctx, "CREATE TABLE x (y); BEGIN EXCLUSIVE")
	require.NoError(t, err)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = locked
}

// Names 返回上次 Reset 以来各次查询的 sqlc 名字。
func (r *Reads) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.names...)
}

// next 登记一次查询，返回实际执行它的库与查询；轮到要失败的那次时换成期限已过的 ctx，或被独占的库。
func (r *Reads) next(ctx context.Context, d *sql.DB, query string, args []any) (context.Context, context.CancelFunc, *sql.DB, string, []any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name, _, _ := strings.Cut(strings.TrimPrefix(query, "-- name: "), " ")
	r.names = append(r.names, name)
	if len(r.names)-1 != r.fail {
		return ctx, func() {}, d, query, args
	}
	if r.busy != nil {
		return ctx, func() {}, r.busy, "SELECT y FROM x", nil
	}
	ctx, cancel := context.WithDeadline(ctx, time.Unix(0, 0))
	return ctx, cancel, d, query, args
}

type watchedDB struct {
	*sql.DB
	r *Reads
}

func (d *watchedDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	ctx, cancel, to, q, args := d.r.next(ctx, d.DB, q, args)
	defer context.AfterFunc(ctx, cancel)
	return to.QueryContext(ctx, q, args...)
}

func (d *watchedDB) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	ctx, cancel, to, q, args := d.r.next(ctx, d.DB, q, args)
	defer context.AfterFunc(ctx, cancel)
	return to.QueryRowContext(ctx, q, args...)
}
