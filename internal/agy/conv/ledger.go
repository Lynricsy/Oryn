package conv

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strconv"
	"strings"
)

// Entry 是账本里的一项，对应一条消息（计划默认 8）：
//   - system / developer / user：Digest 是归一后内容的 SHA-256（文本原样，图片比解码后字节的摘要，音频 / 视频 / PDF 比 MIME 与
//     base64 的摘要）。
//   - assistant：Digest 覆盖正文原样与每个工具调用的 (id, name, 规范化 JSON 参数)，不含思考。
//   - tool：只记 ToolCallID（omp 会裁剪旧的工具结果，内容变了不算分叉）。
//
// 工具集不进账本，工具集变化不算分叉。
type Entry struct {
	Role       string `json:"role"`
	Digest     string `json:"digest,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
}

// EntryOf 计算一条消息的账本项。
func EntryOf(m Message) Entry {
	if m.Role == RoleTool {
		return Entry{Role: RoleTool, ToolCallID: m.ToolCallID}
	}
	h := sha256.New()
	writeField(h, m.Role)
	if m.Role == RoleAssistant {
		writeField(h, m.Content.PlainText())
		for _, c := range m.ToolCalls {
			writeField(h, c.ID)
			writeField(h, c.Function.Name)
			writeField(h, CanonicalJSON(c.Function.Arguments))
		}
	} else {
		for _, b := range m.Content.Blocks() {
			switch b.Type {
			case BlockText:
				writeField(h, "t")
				writeField(h, b.Text)
			case BlockImage:
				sum := sha256.Sum256(b.imageBytes())
				writeField(h, "i")
				writeField(h, hex.EncodeToString(sum[:]))
			case BlockAudio, BlockVideo, BlockFile:
				// 按收到的原件算，与送出时是否因能力不符而降级无关
				sum := b.MediaDigest()
				writeField(h, "m")
				writeField(h, b.MimeType)
				writeField(h, hex.EncodeToString(sum[:]))
			}
		}
	}
	return Entry{Role: m.Role, Digest: hex.EncodeToString(h.Sum(nil))}
}

// Holds 报告账本项 e 是否仍代表消息 m。
func (e Entry) Holds(m Message) bool {
	if e.Role == RoleTool {
		return m.Role == RoleTool && m.ToolCallID == e.ToolCallID
	}
	return EntryOf(m) == e
}

// EntriesOf 计算一组消息的账本项。
func EntriesOf(msgs []Message) []Entry {
	out := make([]Entry, len(msgs))
	for i, m := range msgs {
		out[i] = EntryOf(m)
	}
	return out
}

// writeField 写一个带长度前缀的字段，避免拼接歧义。
func writeField(h hash.Hash, s string) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(s)))
	h.Write(n[:])
	h.Write([]byte(s))
}

// CanonicalJSON 把工具参数规范成可比较的形状：对象键排序、去空白、字符串按统一转义重写、数字按 float64 的最短形式。
// omp 回放 assistant 消息时会把参数重新序列化（空白归一、转义可能不同），规范化后两边相等。不是合法 JSON 时返回去掉首尾空白的原文；
// 空串按 {}。
func CanonicalJSON(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return "{}"
	}
	dec := json.NewDecoder(strings.NewReader(t))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return t
	}
	var b strings.Builder
	writeCanonical(&b, v)
	return b.String()
}

func writeCanonical(b *strings.Builder, v any) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, k)
			b.WriteByte(':')
			writeCanonical(b, x[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonical(b, e)
		}
		b.WriteByte(']')
	case string:
		writeJSONString(b, x)
	case json.Number:
		if f, err := x.Float64(); err == nil {
			b.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
		} else {
			b.WriteString(x.String())
		}
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case nil:
		b.WriteString("null")
	}
}

// writeJSONString 按不转义 HTML 的 JSON 规则写字符串。
func writeJSONString(b *strings.Builder, s string) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// ---- 账本文件 ----

// LedgerMeta 是账本的元数据：第一行写全，之后每次变化追加一行覆盖（读时以最后一行为准）。
type LedgerMeta struct {
	Key       string `json:"key"`       // 会话键（SessionKey）
	OrbID     string `json:"orbId"`     // 调用方 orb
	SessionID string `json:"sessionId"` // ACP 会话 id
	Model     string `json:"model,omitempty"`
	// Pending 是挂起中的工具调用 id（网关发给 omp 的 call id，按发出顺序）。非空时 orynd 重启后按 detached 恢复。
	Pending []string `json:"pending,omitempty"`
	// Tools 是会话知道的工具集（增量通知与放行判定用）。
	Tools *ToolSet `json:"tools,omitempty"`
}

// Ledger 是一个会话的账本：元数据与每条消息一项。
type Ledger struct {
	Meta    LedgerMeta
	Entries []Entry
}

// ledgerLine 是 JSONL 的一行：要么是元数据，要么是一项。
type ledgerLine struct {
	Meta  *LedgerMeta `json:"meta,omitempty"`
	Entry *Entry      `json:"entry,omitempty"`
}

// ErrLedgerCorrupt 表示账本文件不合预期（上层按没有账本处理：重放）。
var ErrLedgerCorrupt = errors.New("账本文件损坏")

// ReadLedger 读一个账本文件。第一行必须是元数据；最后一行没有换行（写到一半）时忽略它。
func ReadLedger(r io.Reader) (Ledger, error) {
	var l Ledger
	br := bufio.NewReader(r)
	first := true
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return Ledger{}, err
		}
		complete := len(line) > 0 && line[len(line)-1] == '\n'
		if complete {
			var ll ledgerLine
			if jerr := json.Unmarshal(line, &ll); jerr != nil {
				return Ledger{}, fmt.Errorf("%w：%v", ErrLedgerCorrupt, jerr)
			}
			switch {
			case ll.Meta != nil:
				l.Meta = *ll.Meta
			case first:
				return Ledger{}, fmt.Errorf("%w：第一行不是元数据", ErrLedgerCorrupt)
			case ll.Entry != nil:
				l.Entries = append(l.Entries, *ll.Entry)
			default:
				return Ledger{}, fmt.Errorf("%w：空行", ErrLedgerCorrupt)
			}
			first = false
		}
		if err != nil {
			break
		}
	}
	if first {
		return Ledger{}, fmt.Errorf("%w：没有元数据", ErrLedgerCorrupt)
	}
	return l, nil
}

// WriteTo 把整个账本写成 JSONL（重建时重写整个文件）。
func (l Ledger) WriteTo(w io.Writer) (int64, error) {
	var buf bytes.Buffer
	if err := writeLine(&buf, ledgerLine{Meta: &l.Meta}); err != nil {
		return 0, err
	}
	for i := range l.Entries {
		if err := writeLine(&buf, ledgerLine{Entry: &l.Entries[i]}); err != nil {
			return 0, err
		}
	}
	return buf.WriteTo(w)
}

// AppendEntries 把新增的项追加到已有账本文件末尾。
func AppendEntries(w io.Writer, entries []Entry) error {
	var buf bytes.Buffer
	for i := range entries {
		if err := writeLine(&buf, ledgerLine{Entry: &entries[i]}); err != nil {
			return err
		}
	}
	_, err := buf.WriteTo(w)
	return err
}

// AppendMeta 追加一行元数据，覆盖之前的（挂起调用、ACP 会话 id、模型、工具集变化时）。
func AppendMeta(w io.Writer, m LedgerMeta) error {
	var buf bytes.Buffer
	if err := writeLine(&buf, ledgerLine{Meta: &m}); err != nil {
		return err
	}
	_, err := buf.WriteTo(w)
	return err
}

func writeLine(buf *bytes.Buffer, v ledgerLine) error {
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// SessionKey 是会话键：有 x-oryn-agy-session 头时是 sha256(orbID ␟ 头)；没有时（非 omp 客户端）是
// sha256(orbID ␟ system ␟ 首条 user)，system 与 user 取账本摘要。
func SessionKey(orbID, header string, msgs []Message) string {
	h := sha256.New()
	writeField(h, orbID)
	if header != "" {
		writeField(h, "h")
		writeField(h, header)
	} else {
		writeField(h, "m")
		var system, user string
		for _, m := range msgs {
			switch m.Role {
			case RoleSystem, RoleDeveloper:
				if system == "" && user == "" {
					system = EntryOf(m).Digest
				}
			case RoleUser:
				if user == "" {
					user = EntryOf(m).Digest
				}
			}
		}
		writeField(h, system)
		writeField(h, user)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// IsOneShot 报告请求是不是一次性请求（标题之类）：没有工具且消息不超过两条。答完立即关会话、不留账本。
func IsOneShot(req ChatRequest) bool {
	return len(req.Tools) == 0 && len(req.Messages) <= 2
}
