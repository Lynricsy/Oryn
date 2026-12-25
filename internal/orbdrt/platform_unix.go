//go:build unix

package orbdrt

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// lockFile 以 flock(LOCK_EX|LOCK_NB) 锁住 f；busy 表示已被别的进程锁住。
func lockFile(f *os.File) (busy bool, err error) {
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// diskUsedBytes 返回 path 所在文件系统已用的字节数。
func diskUsedBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return (st.Blocks - st.Bfree) * uint64(st.Bsize), true
}

// diskFreeBytes 返回 path 所在文件系统还能写入的字节数（非特权用户）。
func diskFreeBytes(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// fileID 返回文件的 inode 号（文件被替换时变化）；取不到时为 0。
func fileID(_ string, fi os.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ino
	}
	return 0
}

// ownedByMe 报告 fi 的属主是否为当前用户。
func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// lookNames 返回在 PATH 目录里查找 name 时依次尝试的文件名。
func lookNames(name string) []string { return []string{name} }

// isExecutable 报告普通文件 fi 是否带可执行位。
func isExecutable(fi os.FileInfo) bool { return fi.Mode()&0o111 != 0 }

// samePathPrefix 报告路径 s 是否以 prefix 开头（区分大小写）。
func samePathPrefix(s, prefix string) bool { return strings.HasPrefix(s, prefix) }
