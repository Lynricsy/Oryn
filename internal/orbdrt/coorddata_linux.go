package orbdrt

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func coordMultiLink(fi fs.FileInfo) bool { return fi.Sys().(*syscall.Stat_t).Nlink != 1 }

func coordStamp(fi fs.FileInfo) coordFileStamp {
	st := fi.Sys().(*syscall.Stat_t)
	return coordFileStamp{Dev: uint64(st.Dev), Ino: st.Ino, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Ctime: st.Ctim.Nano()}
}

func coordLease(fd int, kind int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETLEASE, kind)
	return err
}

func coordFileIdle(path string, includeReaders bool) error {
	return checkCoordIdle(path, includeReaders, coordLease, "/proc")
}

// 数据库按组复制后发布，旧的只读描述符继续指向原 inode。读租约只排斥可写打开者；
// 仅在回收旧版非必需的缓存时连读者也避让。探测后立即关闭，不长期持有租约。
func checkCoordIdle(path string, includeReaders bool, lease func(int, int) error, proc string) error {
	fi, err := coordStat(path)
	if err != nil || fi == nil || !fi.Mode().IsRegular() {
		return err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("检查 %s: %w", path, err)
	}
	kind := unix.F_RDLCK
	if includeReaders {
		kind = unix.F_WRLCK
	}
	err = lease(fd, kind)
	unix.Close(fd)
	if err == nil {
		return nil
	}
	if who := coordHolder(proc, fi, includeReaders); who != "" {
		return fmt.Errorf("%w: %s (%s)", errCoordBusy, path, who)
	}
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EBUSY) {
		return fmt.Errorf("%w: %s (未找到可见进程: %v)", errCoordBusy, path, err)
	}
	// 文件系统没有租约、权限受限或 /proc 视图不完整时，仍有宿主串行启动、旧进程随宿主退出的保证。
	slog.Warn("文件租约不可用，未发现同用户占用者，按协调宿主串行启动继续", "path", path, "err", err)
	return nil
}

func coordHolder(proc string, target fs.FileInfo, includeReaders bool) string {
	entries, _ := os.ReadDir(proc)
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		dir := filepath.Join(proc, entry.Name())
		fi, err := os.Stat(dir)
		if err != nil || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			continue
		}
		fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, fd := range fds {
			info, err := os.Stat(filepath.Join(dir, "fd", fd.Name()))
			if err != nil || !os.SameFile(info, target) {
				continue
			}
			if !includeReaders && coordReadOnly(filepath.Join(dir, "fdinfo", fd.Name())) {
				continue
			}
			comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
			return fmt.Sprintf("pid=%s comm=%q", entry.Name(), strings.TrimSpace(string(comm)))
		}
	}
	return ""
}

func coordReadOnly(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if flags, ok := strings.CutPrefix(line, "flags:"); ok {
			n, err := strconv.ParseUint(strings.TrimSpace(flags), 8, 64)
			return err == nil && n&unix.O_ACCMODE == unix.O_RDONLY
		}
	}
	return false
}
