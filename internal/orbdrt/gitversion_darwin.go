package orbdrt

import (
	"os"
	"syscall"
)

const gitBlobCacheEnabled = true

func sameGitChangeTime(a, b os.FileInfo) bool {
	return a.Sys().(*syscall.Stat_t).Ctimespec == b.Sys().(*syscall.Stat_t).Ctimespec
}
