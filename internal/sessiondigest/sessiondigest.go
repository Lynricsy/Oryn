// Package sessiondigest 计算会话文件前缀的内容校验值。控制面随复制游标保存已入库部分的值，orbd 启动后用本地文件算同一段来比较：
// 文件在 orbd 没在看着时被重写过的话，长度与条目 id 都可能不变，只有内容能说明问题。
//
// 逐行串接，与一批带多少行无关，控制面因此能边入库边累加；两边必须用同一份实现。
package sessiondigest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"unicode/utf8"
)

// Empty 是空前缀的校验值。
var Empty = hex.EncodeToString(make([]byte, sha256.Size))

// titlePrefix 是标题槽的开头（Core `serializeTitleSlot`）。标题槽由 Core 原地改写、不会重新复制，不计入。
var titlePrefix = []byte(`{"type":"title"`)

// Digest 是计算中的校验值。零值不可用，用 New 或 Resume 取得。
type Digest struct {
	sum [sha256.Size]byte
	buf []byte
}

// New 从文件开头算起。
func New() *Digest { return &Digest{} }

// Resume 接着 s（Sum 的返回值）往下算；s 为空（不知道前面的值）或不合法时返回 nil。
func Resume(s string) *Digest {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != sha256.Size {
		return nil
	}
	return &Digest{sum: [sha256.Size]byte(b)}
}

// Add 计入一行（不含结尾的 \n）。空白行不经 entries.append 传送，同样不计入。
func (d *Digest) Add(line []byte) {
	if len(bytes.TrimSpace(line)) == 0 || bytes.HasPrefix(line, titlePrefix) {
		return
	}
	if !utf8.Valid(line) { // 经 JSON 传送时每个非法字节都变成 U+FFFD，orbd 一侧按同样的结果算
		line = []byte(string([]rune(string(line))))
	}
	d.buf = append(append(d.buf[:0], d.sum[:]...), line...)
	d.sum = sha256.Sum256(d.buf)
}

// Sum 返回到目前为止的值。
func (d *Digest) Sum() string { return hex.EncodeToString(d.sum[:]) }
