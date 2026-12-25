//go:build windows

package orbdrt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// lockFile 以 LockFileEx(EXCLUSIVE|FAIL_IMMEDIATELY) 锁住 f 的第一个字节；busy 表示已被别的进程锁住。
func lockFile(f *os.File) (busy bool, err error) {
	var ol windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true, nil
	}
	return false, err
}

// diskUsedBytes 返回 path 所在卷已用的字节数（总量 − 可用）。
func diskUsedBytes(path string) (uint64, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, false
	}
	return total - totalFree, true
}

// fileID 返回文件在卷内的索引号（NTFS 的文件 ID，文件被替换时变化）；取不到时为 0。
func fileID(path string, _ os.FileInfo) uint64 {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0
	}
	// 只读属性不需要访问权限；FILE_FLAG_BACKUP_SEMANTICS 让目录也能打开；共享全开，不妨碍写入方。
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0
	}
	return uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
}

// diskFreeBytes 返回 path 所在卷还能写入的字节数。
func diskFreeBytes(path string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &totalFree); err != nil {
		return 0, false
	}
	return int64(free), true
}

// ownedByMe 在 Windows 上恒为真：属主检查只用于 orb 形态的桌面套接字目录。
func ownedByMe(os.FileInfo) bool { return true }

// lookNames 返回在 PATH 目录里查找 name 时依次尝试的文件名：name 已带扩展名时就是它本身，
// 否则按 PATHEXT（缺省 `.COM;.EXE;.BAT;.CMD`）逐个补上扩展名。
func lookNames(name string) []string {
	if filepath.Ext(name) != "" {
		return []string{name}
	}
	exts := os.Getenv("PATHEXT")
	if exts == "" {
		exts = ".COM;.EXE;.BAT;.CMD"
	}
	var out []string
	for _, e := range strings.Split(exts, ";") {
		if e = strings.TrimSpace(e); e != "" {
			if e[0] != '.' {
				e = "." + e
			}
			out = append(out, name+strings.ToLower(e))
		}
	}
	return out
}

// isExecutable 在 Windows 上恒为真：是否可执行由扩展名决定，lookNames 已按 PATHEXT 筛过。
func isExecutable(os.FileInfo) bool { return true }

// samePathPrefix 报告路径 s 是否以 prefix 开头（不区分大小写）。
func samePathPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
