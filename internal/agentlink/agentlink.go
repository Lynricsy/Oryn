// Package agentlink 定义 orbd 与控制面之间 agent 流的可续传约定。
//
// 流仍是每行一个 JSON。type 以 "oryn_link_" 开头的行是控制行：不占序号，
// 不交给 omp，也不当作帧处理。
//
//   - 控制面 → orbd 的第一行是 hello{rx}：控制面已处理的、来自同一 orbd 进程（boot）的最大帧序号。
//   - orbd 收到 hello 后写 start{seq,lost}：下一帧的序号；lost 为真表示 seq 之前有帧没有送达。
//     缓冲溢出后 orbd 再写一次 start。
//   - 双向的 ack{rx}：控制面已处理到帧序号 rx；orbd 已读入该进程代的 rx 行命令。
//
// 流头带 proc（"<boot>.<epoch>"，命令要送达的进程代）与 cmdRx（orbd 在该 proc
// 的各条流上已读入的命令行数），控制面据此丢弃已确认的命令行并重发其余的。
package agentlink

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// 控制行的 type。
const (
	TypeHello = "oryn_link_hello"
	TypeStart = "oryn_link_start"
	TypeAck   = "oryn_link_ack"
)

// Hello 是控制面在流上写的第一行。
type Hello struct {
	Type string `json:"type"`
	Rx   uint64 `json:"rx"`
}

// Start 声明下一帧的序号。
type Start struct {
	Type string `json:"type"`
	Seq  uint64 `json:"seq"`
	Lost bool   `json:"lost"`
}

// Ack 确认已处理（帧）或已读入（命令）的位置。
type Ack struct {
	Type string `json:"type"`
	Rx   uint64 `json:"rx"`
}

// controlPrefix 是控制行的固定开头：Encode* 总把 type 写在第一个字段。
var controlPrefix = []byte(`{"type":"oryn_link_`)

// ControlType 在行以 `{"type":"oryn_link_` 开头时返回完整的 type，否则返回 ""。
// 只做前缀比较，普通帧不做整帧解码（terminal_output 走热路径）。
func ControlType(line []byte) string {
	if !bytes.HasPrefix(line, controlPrefix) {
		return ""
	}
	rest := line[len(`{"type":"`):]
	end := bytes.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return string(rest[:end])
}

// EncodeHello 编码 hello 行（不含换行）。
func EncodeHello(rx uint64) []byte {
	return appendRx([]byte(`{"type":"`+TypeHello+`","rx":`), rx)
}

// EncodeStart 编码 start 行（不含换行）。
func EncodeStart(seq uint64, lost bool) []byte {
	b := strconv.AppendUint([]byte(`{"type":"`+TypeStart+`","seq":`), seq, 10)
	b = append(b, `,"lost":`...)
	b = strconv.AppendBool(b, lost)
	return append(b, '}')
}

// EncodeAck 编码 ack 行（不含换行）。
func EncodeAck(rx uint64) []byte {
	return appendRx([]byte(`{"type":"`+TypeAck+`","rx":`), rx)
}

func appendRx(b []byte, rx uint64) []byte {
	return append(strconv.AppendUint(b, rx, 10), '}')
}

// Proc 组合进程代标识 "<boot>.<epoch>"。
func Proc(boot string, epoch int) string {
	return boot + "." + strconv.Itoa(epoch)
}

// SplitProc 拆开 Proc 的结果；boot 非空且 epoch ≥ 0 时 ok。
func SplitProc(proc string) (boot string, epoch int, ok bool) {
	i := strings.LastIndexByte(proc, '.')
	if i <= 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(proc[i+1:])
	if err != nil || n < 0 {
		return "", 0, false
	}
	return proc[:i], n, true
}

// Decode 解析控制行；调用方已用 ControlType 确认了类型。
func Decode[T Hello | Start | Ack](line []byte) (T, error) {
	var v T
	err := json.Unmarshal(line, &v)
	return v, err
}
