// Package store 管理控制面的 SQLite 数据库：打开、迁移与事务。
//
// 查询由 sqlc 从 queries/*.sql 生成到 db 包；迁移文件在 migrations/（goose 格式），
// 启动时自动执行。
//
// 注意：queries/*.sql 中只能写 ASCII（注释用英文）。sqlc v1.31 的 sqlite 引擎在
// 改写命名参数（@name / sqlc.arg）时按字节与字符混算偏移，文件中出现多字节字符
// 会让生成的 SQL 错位。
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	sqlite3 "modernc.org/sqlite/lib"

	"modernc.org/sqlite" // 注册 "sqlite" 驱动（纯 Go）

	"github.com/Lynricsy/Oryn/internal/store/db"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// FileName 是 data_dir 下数据库文件的名称。
const FileName = "oryn.db"

// Store 持有数据库连接与生成的查询。
//
// 并发模型（WAL 读写分离）：
//   - DB / Q：单写连接池（MaxOpenConns=1 + BEGIN IMMEDIATE），保证进程内全部写事务串行，
//     避免「读升级为写」触发 SQLITE_BUSY；跨进程竞争由 WAL + busy_timeout=5000 处理。
//   - ReadDB / ReadQ：并发只读连接池（query_only=1，4..16 连接），在 WAL 模式下与写连接无锁并行，
//     且在本地 WAL 共享内存索引上立即可见已提交事务。鉴权、统计汇总、列表与只读查询走 Reader()，
//     避免被长统计查询或写事务队头阻塞。
//   - checkpoint 由另一条连接在后台做（见 checkpointer），磁盘停顿时写连接不必等它的 fsync。
//
// 约束：在 Tx 回调内必须只使用回调传入的 *db.Queries，不得再调用 s.Q 或 s.DB，否则会因等待唯一写连接而死锁。
type Store struct {
	DB     *sql.DB
	ReadDB *sql.DB
	Q      *db.Queries
	ReadQ  *db.Queries

	// SecretsRev 在每次写入密钥值（密钥库、对话密钥、SSH 密码）成功之后加一：公开分享据此立刻换用新的已知密钥集合。
	SecretsRev atomic.Int64

	writeCache *stmtCacheDB
	readCache  *stmtCacheDB
	ckpt       *checkpointer
}

// ReadFailed 报告 err 是不是读库本身失败（被占用、超时、磁盘错误、连接断开），而不是读到了否定的结论：前者稍后重试
// 可能成功，不能当成「没有配置」「没有权限」。查无此行（sql.ErrNoRows）不算。
func ReadFailed(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone)
}

// Reader 返回并发只读查询入口；测试手构造未初始化 ReadQ 的 Store 时安全回退到 Q。
func (s *Store) Reader() *db.Queries {
	if s.ReadQ != nil {
		return s.ReadQ
	}
	return s.Q
}

// Full 报告 err 是不是数据盘写满（SQLITE_FULL）。
func Full(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_FULL
}

// Busy 报告 err 是不是数据库暂时不可用（被占用、超时、连接断开），稍后重试可能成功。
func Busy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		code := se.Code() & 0xff
		return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone)
}

// Open 创建 dataDir（0700），打开 <dataDir>/oryn.db 并执行全部未应用的迁移。
func Open(ctx context.Context, dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录 %s: %w", dataDir, err)
	}
	path := filepath.Join(dataDir, FileName)
	conn, err := sql.Open("sqlite", writeDSN(path))
	if err != nil {
		return nil, fmt.Errorf("打开数据库 %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(0)
	conn.SetConnMaxIdleTime(0)
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("打开数据库 %s: %w", path, err)
	}
	if err := migrate(ctx, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// 首次建立或升级索引后更新 sqlite_stat1，让查询规划器掌握真实基数（0x10002 = 启动期全量校验）。
	_, _ = conn.ExecContext(ctx, "PRAGMA optimize=0x10002")

	readConn, err := sql.Open("sqlite", readDSN(path))
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("打开只读数据库连接 %s: %w", path, err)
	}
	readPool := max(4, min(runtime.NumCPU(), 16))
	readConn.SetMaxOpenConns(readPool)
	readConn.SetMaxIdleConns(readPool)
	readConn.SetConnMaxLifetime(0)
	readConn.SetConnMaxIdleTime(0)
	if err := readConn.PingContext(ctx); err != nil {
		_ = readConn.Close()
		_ = conn.Close()
		return nil, fmt.Errorf("打开只读数据库连接 %s: %w", path, err)
	}

	ckpt, err := startCheckpointer(path, checkpointEvery)
	if err != nil {
		_ = readConn.Close()
		_ = conn.Close()
		return nil, err
	}

	wc := newStmtCacheDB(conn)
	rc := newStmtCacheDB(readConn)
	return &Store{
		DB:         conn,
		ReadDB:     readConn,
		Q:          db.New(wc),
		ReadQ:      db.New(rc),
		writeCache: wc,
		readCache:  rc,
		ckpt:       ckpt,
	}, nil
}

// writeDSN 拼出 modernc sqlite 的写连接串；_pragma 在每条新连接上执行。
func writeDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	// 临时存储放内存：统计汇总的触发器每条写入都开语句日志（subjournal），GROUP BY 的排序也会溢出到临时文件；
	// 默认写临时文件时批量写事实行慢约 4 倍。
	q.Add("_pragma", "temp_store(MEMORY)")
	// 64 MiB 页缓存 + 256 MiB mmap + 64 MiB WAL 上限：大幅减少 modernc/sqlite 跨 libc 的 pread 系统调用。
	q.Add("_pragma", "cache_size(-64000)")
	q.Add("_pragma", "mmap_size(268435456)")
	q.Add("_pragma", "journal_size_limit(67108864)")
	q.Add("_pragma", fmt.Sprintf("wal_autocheckpoint(%d)", writerCheckpointPages))
	q.Set("_txlock", "immediate")
	return "file:" + path + "?" + q.Encode()
}

// readDSN 拼出只读连接池的连接串（query_only=1，单连接 16 MiB 页缓存 + 256 MiB 共享 mmap）。
func readDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "cache_size(-16000)")
	q.Add("_pragma", "mmap_size(268435456)")
	return "file:" + path + "?" + q.Encode()
}

// dsn 保留给内部单测复用。
func dsn(path string) string { return writeDSN(path) }

func migrate(ctx context.Context, conn *sql.DB) error {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		return err
	}
	p, err := goose.NewProvider(database.DialectSQLite3, conn, sub)
	if err != nil {
		return fmt.Errorf("初始化迁移: %w", err)
	}
	// 退回旧版程序时，库可能已由新版升级过：旧程序不认识新的结构，照常打开会读错、写坏数据
	if have, known, err := p.GetVersions(ctx); err != nil {
		return fmt.Errorf("读取数据库版本: %w", err)
	} else if have > known {
		return fmt.Errorf("数据库已由更新的版本升级到 %d，这个程序只认识到 %d：请换回新版程序，或先恢复升级前的备份（docs/deploy.md「升级与回退」）", have, known)
	}
	results, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("执行迁移: %w", err)
	}
	for _, r := range results {
		slog.Info("已应用数据库迁移", "version", r.Source.Version, "file", filepath.Base(r.Source.Path), "duration", r.Duration)
	}
	return nil
}

// Tx 在一个写事务（BEGIN IMMEDIATE）中执行 fn；fn 返回错误或 panic 时回滚。
// fn 内只能使用传入的 q（见 Store 的并发说明）。
func (s *Store) Tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return s.BatchTx(ctx, 1, fn)
}

// BatchTx 与 Tx 的事务边界相同；批内多行重复执行静态 SQL 时，在本事务的连接上复用预编译语句。
// rows 仅用于判断是否启用缓存，不拆分事务。fn 须串行使用 q，不能借用写池（见 Store）。
func (s *Store) BatchTx(ctx context.Context, rows int, fn func(q *db.Queries) error) (err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	var conn db.DBTX = tx
	if rows > 1 {
		// tx.PrepareContext 创建的语句由 database/sql 在 Commit 或 Rollback 时一并关闭。
		conn = &stmtCacheDB{db: tx, stmts: make(map[string]*sql.Stmt)}
	}
	if err = fn(db.New(conn)); err != nil {
		return err
	}
	return tx.Commit()
}

// Close 关闭数据库（先停止后台 checkpoint，关闭预编译语句缓存与只读池，再执行 PRAGMA optimize 后关闭写连接）。
func (s *Store) Close() error {
	if s.readCache != nil {
		s.readCache.Close()
	}
	if s.writeCache != nil {
		s.writeCache.Close()
	}
	var errs []error
	if s.ckpt != nil {
		if err := s.ckpt.close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.ReadDB != nil {
		if err := s.ReadDB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if s.DB != nil {
		optCtx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, _ = s.DB.ExecContext(optCtx, "PRAGMA optimize")
		cancel()
		if err := s.DB.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
