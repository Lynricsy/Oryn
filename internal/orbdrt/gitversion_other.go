//go:build !linux && !darwin

package orbdrt

import "os"

const gitBlobCacheEnabled = false

// 仅用于单次读取前后的校验；没有可靠 ctime 时，不跨读取复用版本。
func sameGitChangeTime(a, b os.FileInfo) bool {
	return true
}
