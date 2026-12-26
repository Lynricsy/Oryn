package orbdrt

import (
	"io/fs"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// existedBefore 报告这个文件在 at（unix 纳秒）之前就在磁盘上：建得更早，或从那之前就没动过。at 为 0 时不判断。
// 文件系统不记创建时间、或整个家目录搬过环境时说不出来，回 false。
func existedBefore(path string, st fs.FileInfo, at int64) bool {
	if at == 0 {
		return false
	}
	at -= 50 * int64(time.Millisecond) // 文件系统的时间戳取自粗粒度时钟，会比实际早几毫秒
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Ctim.Nano() < at {
		return true
	}
	var x unix.Statx_t
	if unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &x) != nil || x.Mask&unix.STATX_BTIME == 0 {
		return false
	}
	return x.Btime.Sec*1e9+int64(x.Btime.Nsec) < at
}
