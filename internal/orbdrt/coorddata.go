package orbdrt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

var errCoordBusy = errors.New("协调宿主文件仍被占用")
var coordDBs = []string{"agent.db", "models.db", "history.db"}
var storeParts = []string{"-wal", "-shm", "-journal", ""}

func (r *Runtime) coordState() string { return filepath.Join(r.home, ".omp", "state", "omp") }

var errCoordNative = errors.New("准备协调宿主原生模块")

// 对话里只展示可处理的原因，不转发外部命令的输出、路径和进程信息。
func coordFailure(err error) string {
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return "还没启动好：磁盘满了，请在运行 Oryn 的机器上清出空间。消息都留着，好了会自动继续。"
	case errors.Is(err, errCoordBusy):
		return "还没启动好：有别的程序占着 Oryn 的数据文件，正在等它关闭。消息都留着，好了会自动继续。"
	case errors.Is(err, errCoordNative):
		return "还没启动好：omp 没能准备好，可能是安装文件损坏或磁盘写不进去。消息都留着，会自动重试。"
	default:
		return "还没启动好：数据文件夹没能准备好，请检查磁盘和文件夹权限。消息都留着，会自动重试。"
	}
}

// 首次 setup/resume 共用一个准备者，失败时保留排队消息，不让未准备好的宿主进入 ready。
func (r *Runtime) retryCoordinator(ctx context.Context, prepare func() error) error {
	var last string
	var nextNotice time.Time
	for delay := time.Second; ; delay = min(30*time.Second, delay*2) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := prepare()
		if err == nil {
			return nil
		}
		r.log.Warn("协调宿主准备失败，将自动重试", "err", err, "delay", delay)
		if reason := coordFailure(err); reason != last || time.Now().After(nextNotice) {
			r.notify("setup.log", apigen.LinkCtlSetupLogParams{Phase: apigen.OmpHome, Stream: apigen.LinkCtlSetupLogParamsStreamSystem, Data: reason})
			last, nextNotice = reason, time.Now().Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// 启动时校验每一级，不能把旧目录内的链接当作新的写权限根。
func coordDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrExist) {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("not a coordinator directory: %s", dir)
	}
	return nil
}

func syncCoordDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func (r *Runtime) prepareCoordinatorHome(ctx context.Context) error {
	root, agent, state, base := r.ompConfigRoot(), r.ompAgentDir(), r.coordState(), r.coordinatorDir()
	for _, d := range []string{filepath.Dir(base), base, root, agent, filepath.Dir(state), state, filepath.Join(root, "run"), filepath.Join(root, "run/daemon"), filepath.Join(root, "logs"), filepath.Join(root, "debug"), filepath.Join(agent, "custom-session-files")} {
		if err := coordDir(d); err != nil {
			return err
		}
	}
	// 旧版允许写整个 .omp。不能让原来的别名继续把受管配置指向可写区。
	for _, name := range []string{"models.yml", "config.yml", "mcp.json", "skills"} {
		err := filepath.WalkDir(filepath.Join(agent, name), func(path string, entry fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || entry.IsDir() {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || coordMultiLink(info) {
				// 控制面会重新下发原件；仅移除这个目录项，不访问链接目标。
				return os.Remove(path)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	marker := filepath.Join(base, "xdg-v1")
	_, err := os.Lstat(marker)
	done := err == nil
	if !done && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, name := range coordDBs {
		if err := r.adoptCoordDB(ctx, name, done); err != nil {
			return fmt.Errorf("prepare %s: %w", name, err)
		}
	}
	if err := r.adoptCoordBlobs(); err != nil {
		return err
	}
	if err := r.prepareCoordNatives(ctx); err != nil {
		return fmt.Errorf("%w: %w", errCoordNative, err)
	}
	r.retireCoordNatives()
	if !done {
		if err := writeFileAtomic(marker, []byte("1\n"), 0600); err != nil {
			return err
		}
		if err := syncCoordDir(base); err != nil {
			return err
		}
	}
	return nil
}

func coordLink(old string) string { return "../state/omp/" + filepath.Base(old) }
func linkedCoordFile(old string) bool {
	to, err := os.Readlink(old)
	return err == nil && to == coordLink(old)
}

// 新版不用链接。最后一步替换旧入口，之前断电旧版仍有完整原件，之后旧版沿链接读同一份。
func publishCoordLink(old string) error {
	tmp := old + ".orbd-link"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Symlink(coordLink(old), tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Rename(tmp, old); err != nil {
		return err
	}
	return syncCoordDir(filepath.Dir(old))
}

func coordStat(path string) (fs.FileInfo, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return fi, err
}

// 整组复制到受保护的私有目录。绝不打开符号链接、设备或管道；多链接文件只读内容、重建独立 inode。
func copyCoordStore(src, dst string) error {
	for _, suffix := range storeParts {
		path := src + suffix
		fi, err := coordStat(path)
		if err != nil {
			return err
		}
		if fi == nil || !fi.Mode().IsRegular() {
			continue
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dst+suffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			in.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if err == nil {
			err = out.Sync()
		}
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	return nil
}

// 只在异常分支检查副本，让 SQLite 在副本上处理热日志，不改动备份。
func validCoordStore(ctx context.Context, src string) (bool, error) {
	fi, err := coordStat(src)
	if err != nil || fi == nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return false, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(src), "check-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "check.db")
	if err := copyCoordStore(src, path); err != nil {
		return false, err
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw"}).String())
	if err != nil {
		return false, err
	}
	defer db.Close()
	var result string
	err = db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result)
	return err == nil && result == "ok", ctx.Err()
}

func (r *Runtime) backupCoordStores(old, dst string) (string, error) {
	base := filepath.Join(r.coordinatorDir(), "db-backups")
	if err := coordDir(base); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(base, fmt.Sprintf("%d-%s-", time.Now().UnixNano(), filepath.Base(old)))
	if err != nil {
		return "", err
	}
	for i, src := range []string{old, dst} {
		if err := copyCoordStore(src, filepath.Join(dir, []string{"legacy", "xdg"}[i])); err != nil {
			os.RemoveAll(dir)
			return "", err
		}
	}
	// 不能用普通文件覆盖非空目录，也不遍历未知内容。先完成两侧副本，再把占位目录整体隔离。
	for i, src := range []string{old, dst} {
		for _, suffix := range storeParts {
			info, err := coordStat(src + suffix)
			if err != nil {
				return "", err
			}
			if info != nil && info.IsDir() {
				if err := os.Rename(src+suffix, filepath.Join(dir, []string{"legacy", "xdg"}[i]+suffix+".dir")); err != nil {
					return "", err
				}
				r.log.Warn("已隔离占据协调库位置的目录", "path", src+suffix, "backup", dir)
			}
		}
	}
	if err := syncCoordDir(dir); err != nil {
		return "", err
	}
	if err := syncCoordDir(base); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return "", err
	}
	const keep = 3
	count := 0
	for _, e := range slices.Backward(entries) {
		if !e.IsDir() || !strings.Contains(e.Name(), "-"+filepath.Base(old)+"-") {
			continue
		}
		count++
		if count > keep && e.Name() != filepath.Base(dir) {
			if err := os.RemoveAll(filepath.Join(base, e.Name())); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}

func (r *Runtime) adoptCoordDB(ctx context.Context, name string, done bool) error {
	old, dst := filepath.Join(r.ompAgentDir(), name), filepath.Join(r.coordState(), name)
	legacy, err := coordStat(old)
	if err != nil {
		return err
	}
	current, err := coordStat(dst)
	if err != nil {
		return err
	}
	linked := linkedCoordFile(old)
	safe, hasDirs, oldParts := true, false, false
	for _, s := range storeParts {
		prev, err := coordStat(old + s)
		if err != nil {
			return err
		}
		hasDirs = hasDirs || prev != nil && prev.IsDir()
		oldParts = oldParts || s != "" && prev != nil
		fi, err := coordStat(dst + s)
		if err != nil {
			return err
		}
		if fi != nil && (!fi.Mode().IsRegular() || coordMultiLink(fi)) {
			safe = false
			hasDirs = hasDirs || fi.IsDir()
		}
	}
	if linked && safe && !oldParts {
		return nil
	}
	if legacy == nil && current == nil && safe && !oldParts {
		return publishCoordLink(old)
	}
	for _, path := range []string{old, dst} {
		for _, s := range storeParts {
			if err := coordFileIdle(path+s, false); err != nil {
				return err
			}
		}
	}
	if linked && safe && !hasDirs {
		return cleanOldParts(old)
	}
	src := old
	switch {
	case legacy != nil && legacy.Mode().IsRegular():
		// 初次/中断：旧入口还没切；已完成：回退的 Core 恢复损坏库时换掉了链接。
		if done || current != nil || hasDirs {
			dir, err := r.backupCoordStores(old, dst)
			if err != nil {
				return err
			}
			r.log.Warn("协调库按旧版最后写入的文件接管", "db", name, "completed", done, "backup", dir)
		}
	case linked && current != nil && current.Mode().IsRegular() && !hasDirs:
		src = dst
	default:
		dir, err := r.backupCoordStores(old, dst)
		if err != nil {
			return err
		}
		src = ""
		var newest time.Time
		for i, candidate := range []string{"legacy", "xdg"} {
			path := filepath.Join(dir, candidate)
			ok, err := validCoordStore(ctx, path)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			fi := []fs.FileInfo{legacy, current}[i]
			if src == "" || fi.ModTime().After(newest) {
				src = path
				newest = fi.ModTime()
			}
		}
		r.log.Warn("协调库入口不一致，已备份；没有完整库时由 omp 重建", "db", name, "selected", src, "backup", dir)
	}
	stage := filepath.Join(r.coordinatorDir(), "db-stage")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	tmp := filepath.Join(stage, name)
	if src != "" {
		if err := copyCoordStore(src, tmp); err != nil {
			return err
		}
	}
	for _, s := range storeParts {
		if err := os.Rename(tmp+s, dst+s); errors.Is(err, fs.ErrNotExist) {
			if err := os.Remove(dst + s); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	if err := syncCoordDir(filepath.Dir(dst)); err != nil {
		return err
	}
	if !linked {
		if err := publishCoordLink(old); err != nil {
			return err
		}
	}
	return cleanOldParts(old)
}

func cleanOldParts(old string) error {
	for _, s := range storeParts {
		if s != "" {
			if err := os.Remove(old + s); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func (r *Runtime) adoptCoordBlobs() error {
	old, dst := filepath.Join(r.ompAgentDir(), "blobs"), filepath.Join(r.coordState(), "blobs")
	if fi, err := coordStat(dst); err != nil {
		return err
	} else if fi != nil && !fi.IsDir() {
		// blobs 的父目录由 omp 共享；若条目被换成链接，只移除错误的目录项。
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	if err := coordDir(dst); err != nil {
		return err
	}
	if linkedCoordFile(old) {
		return nil
	}
	fi, err := coordStat(old)
	if err != nil {
		return err
	}
	if fi != nil && fi.IsDir() {
		entries, err := os.ReadDir(old)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := os.Rename(filepath.Join(old, e.Name()), filepath.Join(dst, e.Name())); err != nil {
				return err
			}
		}
		if err := syncCoordDir(dst); err != nil {
			return err
		}
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	return publishCoordLink(old)
}
