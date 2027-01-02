package link

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// 流类型（流头的 `t` 字段）。
const (
	StreamCtl    = "ctl"
	StreamAgent  = "agent"
	StreamEgress = "egress"
	StreamBlob   = "blob"
	StreamPortal = "portal"
	StreamFS     = "fs"
	StreamDesk   = "desk"
	// StreamLibrary 是全局助手文件库的字节流（M13）：控制面向协调宿主同步文件，或 orbd 应 library.fetch 回传文件。
	StreamLibrary = "library"
	// StreamSSH 是 orbd→orynd 的一条流（M18）：orb 内到 SSH 网关的一条 TCP 连接，其后是裸 SSH 字节流。
	StreamSSH = "ssh"
	// StreamBrowserRelay 是 orynd→orbd 的一条流（M27）：客户端 Chrome 扩展经控制面与 orb 内 omp browser-relay 的 NDJSON 协议流。
	StreamBrowserRelay = "browser_relay"
	// StreamSandbox 是 orbd→orynd 的一条流（M30）：owner orb 内对 Agent 沙箱的一次调用，其后是 JSON 行。
	StreamSandbox = "sandbox"
	// StreamBrowserProxy 是 orbd→orynd 的一条流（M36）：桌面 Chromium 经出口转发器发往 Target 的一条连接，由 orynd 经所选
	// 上游代理拨通；orynd 先回一行 JSON 应答（{"ok":true} 或 {"ok":false,"code","message"}），其后是裸字节流。
	StreamBrowserProxy = "browser_proxy"
)

// MaxHeaderBytes 是流头行（含换行）的上限。
const MaxHeaderBytes = 64 << 10

// StreamHeader 是每条 yamux 流的第一行 `{"t":"<type>",…}\n`。
// 已知字段显式列出；后续里程碑新增的字段保留在 Raw 中。
type StreamHeader struct {
	T string `json:"t"`
	// ThreadID：agent / egress 流所属线程。
	ThreadID string `json:"threadId,omitempty"`
	// SHA256 / Size：blob 流的内容摘要与字节数；library 流的字节数（同步方向另带摘要）。
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
	// ID：library 流回带的 library.fetch 请求 id（M13）。
	ID string `json:"id,omitempty"`
	// Path：同步方向的 library 流要写入的沙箱路径（M13）。
	Path string `json:"path,omitempty"`
	// Port：portal 流要对接的 orb 内本机端口（M4）。
	Port int `json:"port,omitempty"`
	// Target：browser_proxy 流要连接的目标 host:port（M36）。
	Target string `json:"target,omitempty"`
	// Screen：desk 流要对接的屏幕 id（M45）；空 = main。
	Screen string `json:"screen,omitempty"`
	// Clipboard：desk 请求区分剪贴板指令和 RFB；须等应答确认才启用。
	Clipboard bool `json:"clipboard,omitempty"`
	// Proc / CmdRx：agent 流所属的进程代与 orbd 已读入的命令行数（见 internal/agentlink）。
	Proc  string `json:"proc,omitempty"`
	CmdRx uint64 `json:"cmdRx,omitempty"`
	// Raw 是解码时读到的完整流头 JSON（编码时若非空则原样发送，忽略上面的字段）。
	Raw json.RawMessage `json:"-"`
}

func (h StreamHeader) encode() ([]byte, error) {
	var line []byte
	if len(h.Raw) > 0 {
		var probe struct {
			T string `json:"t"`
		}
		if err := json.Unmarshal(h.Raw, &probe); err != nil || probe.T == "" {
			return nil, errors.New("link: raw stream header must be an object with non-empty t")
		}
		line = bytes.TrimSpace(h.Raw)
	} else {
		if h.T == "" {
			return nil, errors.New("link: stream header requires t")
		}
		b, err := json.Marshal(h)
		if err != nil {
			return nil, err
		}
		line = b
	}
	if bytes.IndexByte(line, '\n') >= 0 || len(line)+1 > MaxHeaderBytes {
		return nil, errors.New("link: invalid stream header line")
	}
	return append(line, '\n'), nil
}

// EncodeHeader 返回流头行（含换行）。
func EncodeHeader(h StreamHeader) ([]byte, error) { return h.encode() }

// readHeader 从 br 读出一行流头；超过 MaxHeaderBytes 即失败。
func readHeader(br *bufio.Reader) (StreamHeader, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > MaxHeaderBytes {
			return StreamHeader{}, errors.New("header too long")
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return StreamHeader{}, err
	}
	return DecodeHeader(buf)
}

// DecodeHeader 解析一行流头（可带结尾换行）。
func DecodeHeader(line []byte) (StreamHeader, error) {
	line = bytes.TrimSpace(line)
	var h StreamHeader
	if err := json.Unmarshal(line, &h); err != nil {
		return h, fmt.Errorf("decode: %w", err)
	}
	if h.T == "" {
		return h, errors.New("missing t")
	}
	h.Raw = append(json.RawMessage(nil), line...)
	return h, nil
}
