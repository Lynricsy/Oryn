package agy

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // 只读打开 agy 的会话库

	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

// agy 的会话库（计划默认 18）：每个 ACP 会话一个 SQLite 文件，表 gen_metadata(idx, data) 每次生成一行，data 是 protobuf，
// 用量在 f1.f4：f2 输入、f3 输出、f4 缓存写、f5 缓存读、f9 思考（dsh 的 usage-db.ts，替身 cmd/fakeagy 照写）。
// 库所在的目录随 agy 版本不同，几处都认。

// storePaths 返回一个 ACP 会话的会话库可能的位置。
func (e *engine) storePaths(id string) []string {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return nil
	}
	g := e.host.GeminiDir()
	return []string{
		filepath.Join(g, "antigravity-cli", "conversations", id+".db"),
		filepath.Join(g, "agy", "conversations", id+".db"),
		filepath.Join(g, "antigravity", "conversations", id+".db"),
	}
}

// removeStore 删掉一个 ACP 会话的会话库。
func (e *engine) removeStore(id string) {
	for _, p := range e.storePaths(id) {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			_ = os.Remove(p + suffix)
		}
	}
}

func (e *engine) findStore(id string) string {
	for _, p := range e.storePaths(id) {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func openStore(p string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+(&url.URL{Path: p}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(2000)")
}

// genMax 返回会话库里 gen_metadata 的最大 idx（续接时从它之后读）；没有库或读不了时为 -1。
func (e *engine) genMax(id string) int64 {
	p := e.findStore(id)
	if p == "" {
		return -1
	}
	db, err := openStore(p)
	if err != nil {
		return -1
	}
	defer db.Close()
	var n sql.NullInt64
	if db.QueryRow(`SELECT MAX(idx) FROM gen_metadata`).Scan(&n) != nil || !n.Valid {
		return -1
	}
	return n.Int64
}

// readGen 读 idx 大于 after 的行并求和。没有会话库时 rows 为 0；表或数据不合预期时返回错误。
func (e *engine) readGen(id string, after int64) (tok conv.Tokens, rows int, last int64, err error) {
	last = after
	p := e.findStore(id)
	if p == "" {
		return tok, 0, last, nil
	}
	db, err := openStore(p)
	if err != nil {
		return tok, 0, last, err
	}
	defer db.Close()
	rs, err := db.Query(`SELECT idx, data FROM gen_metadata WHERE idx > ? ORDER BY idx`, after)
	if err != nil {
		return tok, 0, last, err
	}
	defer rs.Close()
	for rs.Next() {
		var idx int64
		var data []byte
		if err := rs.Scan(&idx, &data); err != nil {
			return tok, 0, after, err
		}
		t, err := decodeGen(data)
		if err != nil {
			return tok, 0, after, fmt.Errorf("gen_metadata 第 %d 行：%w", idx, err)
		}
		tok.Input += t.Input
		tok.Output += t.Output
		tok.CacheRead += t.CacheRead
		tok.CacheWrite += t.CacheWrite
		tok.Reasoning += t.Reasoning
		rows++
		last = idx
	}
	return tok, rows, last, rs.Err()
}

// decodeGen 解出一行 gen_metadata 的用量。
func decodeGen(data []byte) (conv.Tokens, error) {
	chat, err := pbBytes(data, 1)
	if err != nil {
		return conv.Tokens{}, err
	}
	stats, err := pbBytes(chat, 4)
	if err != nil {
		return conv.Tokens{}, err
	}
	v, err := pbVarints(stats)
	if err != nil {
		return conv.Tokens{}, err
	}
	return conv.Tokens{Input: int(v[2]), Output: int(v[3]), CacheWrite: int(v[4]), CacheRead: int(v[5]), Reasoning: int(v[9])}, nil
}

var errProto = errors.New("protobuf 不合预期")

// pbBytes 返回第一个编号为 num 的长度定界字段。
func pbBytes(b []byte, num uint64) ([]byte, error) {
	var found []byte
	err := pbWalk(b, func(n, wire uint64, v uint64, payload []byte) {
		if n == num && wire == 2 && found == nil {
			found = payload
		}
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("%w：没有字段 %d", errProto, num)
	}
	return found, nil
}

// pbVarints 返回全部 varint 字段（编号 → 值，重复时取最后一个）。
func pbVarints(b []byte) (map[uint64]uint64, error) {
	out := map[uint64]uint64{}
	err := pbWalk(b, func(n, wire uint64, v uint64, _ []byte) {
		if wire == 0 {
			out[n] = v
		}
	})
	return out, err
}

// pbWalk 逐个字段遍历一段 protobuf 编码。
func pbWalk(b []byte, fn func(num, wire, v uint64, payload []byte)) error {
	for len(b) > 0 {
		key, n := uvarint(b)
		if n <= 0 {
			return errProto
		}
		b = b[n:]
		num, wire := key>>3, key&7
		switch wire {
		case 0:
			v, n := uvarint(b)
			if n <= 0 {
				return errProto
			}
			b = b[n:]
			fn(num, wire, v, nil)
		case 1:
			if len(b) < 8 {
				return errProto
			}
			b = b[8:]
		case 2:
			l, n := uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return errProto
			}
			fn(num, wire, 0, b[n:n+int(l)])
			b = b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return errProto
			}
			b = b[4:]
		default:
			return errProto
		}
	}
	return nil
}

func uvarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}
