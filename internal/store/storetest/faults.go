package storetest

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Reads 接管 st 的查询入口（Q 与 Reader()），记下每次查询，并能让其中恰好一次超时：用来逐个验证一条路径上的每次读库。
// 直接用 st.DB、st.ReadDB 与事务内的查询不经过它。
type Reads struct {
	mu    sync.Mutex
	names []string
	fail  int
}

// WatchReads 在 st 上装好 Reads；须在被测服务使用 st 之前调用，对 st 的整个生命期有效。
func WatchReads(st *store.Store) *Reads {
	r := &Reads{fail: -1}
	st.Q, st.ReadQ = db.New(&watchedDB{st.DB, r}), db.New(&watchedDB{st.ReadDB, r})
	return r
}

// Reset 清空记录；fail 是接下来要超时的那一次（从 0 数），负数为都不超时。
func (r *Reads) Reset(fail int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names, r.fail = nil, fail
}

// Names 返回上次 Reset 以来各次查询的 sqlc 名字。
func (r *Reads) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.names...)
}

// next 登记一次查询；轮到要超时的那次时返回期限已过的 ctx。
func (r *Reads) next(ctx context.Context, query string) (context.Context, context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name, _, _ := strings.Cut(strings.TrimPrefix(query, "-- name: "), " ")
	r.names = append(r.names, name)
	if len(r.names)-1 != r.fail {
		return ctx, func() {}
	}
	return context.WithDeadline(ctx, time.Unix(0, 0))
}

type watchedDB struct {
	*sql.DB
	r *Reads
}

func (d *watchedDB) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	ctx, cancel := d.r.next(ctx, q)
	defer context.AfterFunc(ctx, cancel)
	return d.DB.QueryContext(ctx, q, args...)
}

func (d *watchedDB) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	ctx, cancel := d.r.next(ctx, q)
	defer context.AfterFunc(ctx, cancel)
	return d.DB.QueryRowContext(ctx, q, args...)
}
