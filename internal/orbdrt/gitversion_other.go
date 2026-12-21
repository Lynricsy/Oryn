//go:build !linux

package orbdrt

import "os"

// 其他平台不依赖特定的 Stat_t 布局，按文件身份、大小和高精度 mtime 判断。
func sameGitChangeTime(a, b os.FileInfo) bool {
	return true
}
