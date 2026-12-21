package orbdrt

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	_ "modernc.org/sqlite"
	"modernc.org/sqlite/vfs"
)

// sqlitePath 将根和文件分别限制在请求范围和选定的工作区内。后续包括 WAL
// 在内的所有打开操作都通过 os.Root，不能在校验后换链接跳出目录。
func (r *Runtime) sqlitePath(req *http.Request, q url.Values) (*os.Root, string, error) {
	scope, wd, err := r.scope(req)
	if err != nil {
		return nil, "", err
	}
	base, mount, p := q.Get("root"), q.Get("mount"), q.Get("path")
	if mount != "" {
		if base != "" {
			return nil, "", badRequest("root and mount are mutually exclusive")
		}
		if base = r.linkedMountDir(mount); base == "" {
			return nil, "", badRequest("invalid mount")
		}
	}
	if base == "" {
		base = wd
	}
	if slices.Contains(strings.Split(wirePath(base), "/"), "..") || slices.Contains(strings.Split(wirePath(p), "/"), "..") {
		return nil, "", badPath("parent segments are not allowed")
	}
	abs, real, err := r.userPath(scope, base, true)
	if err != nil {
		return nil, "", err
	}
	if !filepath.IsAbs(p) && !strings.HasPrefix(p, "~/") {
		if !validRelPath(p) || !filepath.IsLocal(p) || strings.Contains(p, `\`) {
			return nil, "", badPath("invalid database path")
		}
		p = filepath.Join(abs, p)
	}
	_, file, err := r.userPath(scope, p, false)
	if err != nil {
		return nil, "", err
	}
	rel, ok := relTo(real, file)
	if !ok || rel == "." {
		return nil, "", badPath("database outside selected root")
	}
	parent, err := os.OpenRoot(scope)
	if err != nil {
		return nil, "", err
	}
	defer parent.Close()
	dir, _ := relTo(scope, real) // userPath 已检查范围
	root, err := parent.OpenRoot(dir)
	return root, rel, err
}

// sqliteFiles 只向 SQLite 暴露两个固定名称，用户路径不会进入 DSN。
// 只读 VFS 没有写、删除或共享内存接口，也不会在用户目录创建辅助文件。
type sqliteFiles struct {
	root *os.Root
	path string
	main fs.FileInfo
	wal  fs.FileInfo
}

func sqliteBusy() error {
	return errf(http.StatusConflict, "sqlite_busy", "database is changing or needs recovery")
}

func inspectSQLite(root *os.Root, path string) (sqliteFiles, error) {
	s := sqliteFiles{root: root, path: path}
	var err error
	s.main, err = root.Lstat(path)
	if err != nil {
		return s, err
	}
	if !s.main.Mode().IsRegular() {
		return s, badPath("not a regular database file")
	}
	// 不让 SQLite 对回滚日志进行恢复；空日志是 TRUNCATE 的正常状态。
	journal, err := root.Lstat(path + "-journal")
	if err == nil {
		if !journal.Mode().IsRegular() || journal.Size() != 0 {
			return s, sqliteBusy()
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	s.wal, err = root.Lstat(path + "-wal")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	if s.wal != nil && !s.wal.Mode().IsRegular() {
		return s, badPath("invalid WAL file")
	}
	return s, nil
}

func sameSQLiteFile(a, b fs.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (s sqliteFiles) Open(name string) (fs.File, error) {
	path, want := s.path, s.main
	switch name {
	case "db":
	case "db-wal":
		if s.wal == nil {
			return nil, fs.ErrNotExist
		}
		path, want = path+"-wal", s.wal
	default:
		return nil, fs.ErrNotExist
	}
	f, err := s.root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if got, err := f.Stat(); err != nil || !sameSQLiteFile(want, got) {
		f.Close()
		return nil, sqliteBusy()
	}
	return f, nil
}

func (s sqliteFiles) query(ctx context.Context, run func(*sql.Conn) (any, error)) (out any, err error) {
	name, ro, err := vfs.New(s)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := ro.Close(); err == nil {
			err = closeErr
		}
	}()
	// immutable 会忽略未 checkpoint 的 WAL。存在 WAL 时让 SQLite 在连接内
	// 重建索引而不是打开 -shm；只读 VFS 不锁写者，返回前复核文件状态。
	dsn := "file:db?mode=ro&vfs=" + name + "&_pragma=query_only(1)&_pragma=trusted_schema(0)"
	if s.wal != nil && s.wal.Size() > 0 {
		dsn += "&_pragma=locking_mode(EXCLUSIVE)"
	} else {
		dsn += "&immutable=1"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	out, err = run(conn)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	after, statErr := inspectSQLite(s.root, s.path)
	if statErr != nil || !sameSQLiteFile(s.main, after.main) || !sameSQLiteFile(s.wal, after.wal) {
		return nil, sqliteBusy()
	}
	return out, err
}
