//go:build !linux

package orbdrt

import "io/fs"

// 只有 orb（Linux）能撤回，别的平台不判断。
func existedBefore(string, fs.FileInfo, int64) bool { return false }
