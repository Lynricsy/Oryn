package orbdrt

import (
	"fmt"
	"golang.org/x/sys/unix"
	"io/fs"
	"syscall"
)

func coordMultiLink(fi fs.FileInfo) bool { return fi.Sys().(*syscall.Stat_t).Nlink != 1 }

// 宿主按 orb 串行启动，旧 omp 随 orbd 收到 Pdeathsig。独占写租约用于检测仍未关闭的描述符，
// 包括没有持 SQLite 锁的空闲连接。探测后立即关闭；准备完成前不接入新 agent。
func coordFileIdle(path string) error {
	fi, err := coordStat(path)
	if err != nil || fi == nil || !fi.Mode().IsRegular() {
		return err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("检查 %s: %w", path, err)
	}
	defer unix.Close(fd)
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		return fmt.Errorf("无法确认协调库已关闭 %s: %w", path, err)
	}
	return nil
}
