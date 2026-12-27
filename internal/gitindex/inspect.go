package gitindex

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git 索引自带的校验就是 SHA-1
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

var errFormat = errors.New("not a readable git index")

// Info 是从索引文件里读出的几件事。
type Info struct {
	// Newest 是各条目记下的 ctime 里最晚的一秒（unix 秒），没有条目为 0。
	Newest int64
	// SkipWorktree：有条目带 skip-worktree 标志（稀疏检出）。git 读索引时会按磁盘上有没有这个文件清掉它。
	SkipWorktree bool
	// Split：条目还有一部分在另一个 sharedindex 文件里。
	Split bool
}

// Inspect 核对索引 b 末尾的校验值并读出 Info。认得版本 2 至 4、SHA-1 与 SHA-256 仓库；其余（含 index.skipHash
// 写出的无校验索引）一律报错。
func Inspect(b []byte) (Info, error) {
	var info Info
	var hash int
	if n := len(b) - sha1.Size; n >= 12 {
		if sum := sha1.Sum(b[:n]); bytes.Equal(sum[:], b[n:]) { //nolint:gosec // 同上
			hash = sha1.Size
		}
	}
	if n := len(b) - sha256.Size; hash == 0 && n >= 12 {
		if sum := sha256.Sum256(b[:n]); bytes.Equal(sum[:], b[n:]) {
			hash = sha256.Size
		}
	}
	if hash == 0 || string(b[:4]) != "DIRC" {
		return info, errFormat
	}
	version, count := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	if version < 2 || version > 4 {
		return info, errFormat
	}
	b = b[12 : len(b)-hash]
	for range count {
		// 40 字节的 stat（开头是 ctime 的秒）、对象 id、2 字节标志；标志的 0x4000 位表示还有 2 字节扩展标志
		head := 40 + hash + 2
		if len(b) < head+2 {
			return info, errFormat
		}
		info.Newest = max(info.Newest, int64(binary.BigEndian.Uint32(b)))
		if b[head-2]&0x40 != 0 {
			info.SkipWorktree = info.SkipWorktree || b[head]&0x40 != 0
			head += 2
		}
		if version == 4 { // 路径前是一个变长整数：与上一条路径相比去掉几个字节
			for head < len(b) && b[head]&0x80 != 0 {
				head++
			}
			head++
		}
		if len(b) < head {
			return info, errFormat
		}
		path := bytes.IndexByte(b[head:], 0)
		if path < 0 {
			return info, errFormat
		}
		size := head + path + 1
		if version < 4 { // 补 1 至 8 个 NUL，整条对齐到 8 字节
			size = (head + path + 8) &^ 7
		}
		if len(b) < size {
			return info, errFormat
		}
		b = b[size:]
	}
	for len(b) > 0 { // 扩展：4 字节名字、4 字节长度、内容
		if len(b) < 8 {
			return info, errFormat
		}
		size := uint64(binary.BigEndian.Uint32(b[4:])) + 8
		if uint64(len(b)) < size {
			return info, errFormat
		}
		info.Split = info.Split || string(b[:4]) == "link"
		b = b[size:]
	}
	return info, nil
}
