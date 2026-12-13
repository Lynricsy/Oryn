package store

import (
	"context"
	"database/sql"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// maxCachedStmts 限制单池最多缓存的预编译语句数；sqlc 静态查询总数有限（~450 条），
// 动态 sqlc.slice IN 列表不缓存，确保内存严格有界。
const maxCachedStmts = 512

// stmtCacheDB 实现 db.DBTX，在 modernc.org/sqlite 纯 Go 驱动上懒缓存 *sql.Stmt，
// 避免高频静态查询反复走 sqlite3_prepare_v2 词法分析与执行计划编译，同时不拖慢 Open 启动。
type stmtCacheDB struct {
	db     db.DBTX
	mu     sync.RWMutex
	stmts  map[string]*sql.Stmt
	closed bool
}

func newStmtCacheDB(db *sql.DB) *stmtCacheDB {
	return &stmtCacheDB{
		db:    db,
		stmts: make(map[string]*sql.Stmt, 64),
	}
}

func (c *stmtCacheDB) cacheable(query string) bool {
	// 动态展开的 IN (?, ?, ...) 长度随参数变化，直接透传不占缓存槽位。
	return !strings.Contains(query, "IN (?") && !strings.Contains(query, "/*sqlc:dynamic*/")
}

func (c *stmtCacheDB) getStmt(ctx context.Context, query string) (*sql.Stmt, bool, error) {
	if !c.cacheable(query) {
		return nil, false, nil
	}
	c.mu.RLock()
	if c.closed {
		c.mu.RUnlock()
		return nil, false, nil
	}
	st := c.stmts[query]
	full := len(c.stmts) >= maxCachedStmts
	c.mu.RUnlock()
	if st != nil {
		return st, true, nil
	}
	if full {
		return nil, false, nil
	}
	prepared, err := c.db.PrepareContext(ctx, query)
	if err != nil {
		return nil, false, err
	}
	c.mu.Lock()
	if c.closed || len(c.stmts) >= maxCachedStmts {
		c.mu.Unlock()
		_ = prepared.Close()
		return nil, false, nil
	}
	if existing := c.stmts[query]; existing != nil {
		c.mu.Unlock()
		_ = prepared.Close()
		return existing, true, nil
	}
	c.stmts[query] = prepared
	c.mu.Unlock()
	return prepared, true, nil
}

func (c *stmtCacheDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	st, ok, err := c.getStmt(ctx, query)
	if err != nil {
		return nil, err
	}
	if ok {
		return st.ExecContext(ctx, args...)
	}
	return c.db.ExecContext(ctx, query, args...)
}

func (c *stmtCacheDB) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return c.db.PrepareContext(ctx, query)
}

func (c *stmtCacheDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	st, ok, err := c.getStmt(ctx, query)
	if err != nil {
		return nil, err
	}
	if ok {
		return st.QueryContext(ctx, args...)
	}
	return c.db.QueryContext(ctx, query, args...)
}

func (c *stmtCacheDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	st, ok, err := c.getStmt(ctx, query)
	if err == nil && ok {
		return st.QueryRowContext(ctx, args...)
	}
	return c.db.QueryRowContext(ctx, query, args...)
}

func (c *stmtCacheDB) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	stmts := c.stmts
	c.stmts = nil
	c.mu.Unlock()
	for _, st := range stmts {
		_ = st.Close()
	}
}
