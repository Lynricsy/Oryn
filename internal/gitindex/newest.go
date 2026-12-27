package gitindex

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git 索引自带的校验就是 SHA-1
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

var errFormat = errors.New("not a readable git index")

// Newest 核对索引 b 末尾的校验值，返回各条目记下的 ctime 里最晚的一秒（unix 秒，没有条目为 0）。
// 认得版本 2 至 4、SHA-1 与 SHA-256 仓库；其余（含 index.skipHash 写出的无校验索引）一律报错。
func Newest(b []byte) (int64, error) {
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
		return 0, errFormat
	}
	version, count := binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	if version < 2 || version > 4 {
		return 0, errFormat
	}
	b = b[12 : len(b)-hash]
	var newest int64
	for range count {
		// 40 字节的 stat（开头是 ctime 的秒）、对象 id、2 字节标志；标志的 0x4000 位表示还有 2 字节扩展标志
		head := 40 + hash + 2
		if len(b) < head {
			return 0, errFormat
		}
		newest = max(newest, int64(binary.BigEndian.Uint32(b)))
		if b[head-2]&0x40 != 0 {
			head += 2
		}
		if version == 4 { // 路径前是一个变长整数：与上一条路径相比去掉几个字节
			for head < len(b) && b[head]&0x80 != 0 {
				head++
			}
			head++
		}
		if len(b) < head {
			return 0, errFormat
		}
		path := bytes.IndexByte(b[head:], 0)
		if path < 0 {
			return 0, errFormat
		}
		size := head + path + 1
		if version < 4 { // 补 1 至 8 个 NUL，整条对齐到 8 字节
			size = (head + path + 8) &^ 7
		}
		if len(b) < size {
			return 0, errFormat
		}
		b = b[size:]
	}
	return newest, nil
}
