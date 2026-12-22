package orbdrt

import (
	"os"
	"syscall"
)

const gitBlobCacheEnabled = true

// 即使写入方把 mtime 改回原值，Linux 仍会更新 ctime。
func sameGitChangeTime(a, b os.FileInfo) bool {
	return a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}
