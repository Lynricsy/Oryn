package orbdrt

import "golang.org/x/sys/unix"

// tmpfsUsage 返回 dir 所在内存盘的已用与上限（字节）；dir 不在内存盘上时 ok = false（写的是磁盘，由磁盘用量反映）。
func tmpfsUsage(dir string) (used, limit uint64, ok bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil || st.Type != unix.TMPFS_MAGIC {
		return 0, 0, false
	}
	bs := uint64(st.Bsize)
	return (st.Blocks - st.Bfree) * bs, st.Blocks * bs, true
}
