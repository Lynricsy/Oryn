//go:build unix

package providerrt

import (
	"os"
	"syscall"
)

// allocatedFileBytes 返回文件在宿主机磁盘上实际占用的物理字节数（稀疏文件按已分配块统计，不虚报逻辑大小）。
func allocatedFileBytes(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Blocks >= 0 {
		return st.Blocks * 512
	}
	return info.Size()
}

// fileKey 唯一标识一个 inode。
type fileKey struct{ dev, ino uint64 }

// hardLinkKey 对有多个硬链接的文件返回其 inode 标识，供遍历时去重。
func hardLinkKey(info os.FileInfo) (fileKey, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink <= 1 {
		return fileKey{}, false
	}
	return fileKey{dev: uint64(st.Dev), ino: st.Ino}, true // Dev 的类型随平台不同（Linux uint64，Darwin int32）
}
