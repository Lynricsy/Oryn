package orbdrt

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 回合中途崩溃的会话收尾（issue #9）：omp 在回合进行中意外退出时，会话停在一个没有结果的工具调用上，
// 重启后的进程读回会话也只会待命。监督器在重启前（此时没有进程在写会话）往主会话文件末尾追加：
//   - 悬挂的工具调用各一条出错的 toolResult（details.orynInterrupted），会话结构完整，界面不再挂着等待；
//   - 一条 custom_message（customType oryn-agent-crash，display），转录里显示崩溃提示，也让模型知道发生过什么。
// 是否接着把这一轮跑完由控制面决定（它有设置与回合标签），见 threads 包的自动续跑。

const (
	// crashCustomType 是崩溃提示的 custom_message 类型（前端按它渲染）。
	crashCustomType = "oryn-agent-crash"
	// crashStderrMax 是写进会话的 stderr 尾部上限（字节）。
	crashStderrMax = 4 << 10
)

// interruptedTool 是崩溃时还没有结果的工具调用。
type interruptedTool struct {
	ToolCallID string `json:"toolCallId"`
	ToolName   string `json:"toolName"`
}

// openSessionDir 返回初始化帧里 open_session 的 sessionDir（orbd 已把它改成本机绝对路径）；没有时返回 fallback。
func openSessionDir(frames [][]byte, fallback string) string {
	for _, f := range frames {
		var h struct {
			Type       string `json:"type"`
			SessionDir string `json:"sessionDir"`
		}
		if json.Unmarshal(f, &h) == nil && h.Type == "open_session" && h.SessionDir != "" {
			return h.SessionDir
		}
	}
	return fallback
}

// latestSessionFile 返回会话目录顶层最新的主会话文件（*.jsonl；子 agent 与产物在子目录里）。与 omp 的 open_session 一样
// 按文件名取最大者：文件名以创建时间戳开头，字典序即时间序。重启后的进程接上的就是它。没有时返回空串。
func latestSessionFile(dir string) (string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	best := ""
	for _, e := range ents { // ReadDir 按文件名排序
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl") {
			best = e.Name()
		}
	}
	if best == "" {
		return "", nil
	}
	return filepath.Join(dir, best), nil
}

// sessionNode 是会话树里收尾要用到的一个条目。
type sessionNode struct {
	parent     string
	typ, role  string
	toolCalls  []interruptedTool
	toolCallID string
}

// sessionLine 是会话 jsonl 一行里收尾要读的字段。ParentID / ActiveLeafID 用非指针的 RawMessage：JSON null 保留为
// `null` 字节，与「没有这个键」（长度 0）区分开。
type sessionLine struct {
	Type         string          `json:"type"`
	ID           string          `json:"id"`
	ParentID     json.RawMessage `json:"parentId"`
	ActiveLeafID json.RawMessage `json:"activeLeafId"`
	Message      *struct {
		Role       string          `json:"role"`
		ToolCallID string          `json:"toolCallId"`
		Content    json.RawMessage `json:"content"`
	} `json:"message"`
}

// scanSession 读出会话树与当前叶子：叶子规则与控制面入库一致（threads/entries.go）——带 activeLeafId 的离分支条目把叶子
// 设为它记下的值，其余条目（`__` 开头的合成 id 除外）以自身为叶子。
func scanSession(data []byte) (nodes map[string]*sessionNode, leaf string) {
	nodes = map[string]*sessionNode{}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var l sessionLine
		if json.Unmarshal(line, &l) != nil || l.ID == "" || len(l.ParentID) == 0 {
			continue // 标题槽、会话头等不是树上的条目
		}
		n := &sessionNode{typ: l.Type}
		_ = json.Unmarshal(l.ParentID, &n.parent)
		if m := l.Message; m != nil {
			n.role, n.toolCallID = m.Role, m.ToolCallID
			if m.Role == "assistant" {
				n.toolCalls = toolCallsOf(m.Content)
			}
		}
		nodes[l.ID] = n
		switch {
		case strings.HasPrefix(l.ID, "__"):
		case len(l.ActiveLeafID) > 0:
			leaf = ""
			_ = json.Unmarshal(l.ActiveLeafID, &leaf)
		default:
			leaf = l.ID
		}
	}
	return nodes, leaf
}

// toolCallsOf 取 assistant 消息内容里的工具调用。
func toolCallsOf(content json.RawMessage) []interruptedTool {
	var parts []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if json.Unmarshal(content, &parts) != nil {
		return nil
	}
	var out []interruptedTool
	for _, p := range parts {
		if p.Type == "toolCall" && p.ID != "" {
			out = append(out, interruptedTool{ToolCallID: p.ID, ToolName: p.Name})
		}
	}
	return out
}

// danglingTools 从叶子往根走到最近的 assistant 消息，返回它发起、此后没有 toolResult 的工具调用；先遇到 user 消息时没有。
func danglingTools(nodes map[string]*sessionNode, leaf string) []interruptedTool {
	answered := map[string]bool{}
	for cur, steps := leaf, 0; cur != "" && steps <= len(nodes); steps++ {
		n := nodes[cur]
		if n == nil {
			return nil
		}
		if n.typ == "message" {
			switch n.role {
			case "toolResult":
				answered[n.toolCallID] = true
			case "user":
				return nil
			case "assistant":
				var out []interruptedTool
				for _, tc := range n.toolCalls {
					if !answered[tc.ToolCallID] {
						out = append(out, tc)
					}
				}
				return out
			}
		}
		cur = n.parent
	}
	return nil
}

// markInterrupted 在会话文件 path 末尾追加崩溃收尾条目（见文件头），返回补了结果的工具调用。
func markInterrupted(path string, exitCode int, stderrTail string, now time.Time) ([]interruptedTool, error) {
	tail := strings.TrimSpace(stderrTail)
	if len(tail) > crashStderrMax {
		tail = tail[len(tail)-crashStderrMax:]
	}
	content := fmt.Sprintf("[Oryn] The agent process exited unexpectedly (exit code %d) in the middle of a turn, so the turn was interrupted. "+
		"Tool calls that were still running lost their results and may have partially executed.", exitCode)
	if tail != "" {
		content += "\n\nLast stderr lines of the crashed process:\n```\n" + tail + "\n```"
	}
	return appendNote(path, now, sessionNote{
		toolText: fmt.Sprintf("The agent process exited unexpectedly (exit code %d) while this tool call was in progress. "+
			"Its result was lost; the tool may have partially executed.", exitCode),
		toolDetails: map[string]any{"orynInterrupted": true, "exitCode": exitCode},
		customType:  crashCustomType,
		content:     content,
		details: func(tools []interruptedTool) map[string]any {
			return map[string]any{"exitCode": exitCode, "stderrTail": tail, "interruptedTools": tools}
		},
	})
}

// sessionNote 是追加到会话末尾的说明：悬挂的工具调用先各补一条出错的结果，再写一条 display 的 custom_message。
type sessionNote struct {
	toolText    string
	toolDetails map[string]any
	customType  string
	content     string
	details     func(tools []interruptedTool) map[string]any
}

// appendNote 在会话文件 path 末尾追加 note，返回补了结果的工具调用。
// 文件末尾若有没写完的半行，先截掉它（不完整的 JSON 既读不回，也会和追加的行粘在一起）。
func appendNote(path string, now time.Time, note sessionNote) ([]interruptedTool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if i := bytes.LastIndexByte(data, '\n'); i+1 < len(data) {
		data = data[:i+1]
		if err := f.Truncate(int64(len(data))); err != nil {
			return nil, err
		}
	}
	nodes, leaf := scanSession(data)
	tools := danglingTools(nodes, leaf)
	newID := func() string {
		for {
			var b [4]byte
			_, _ = rand.Read(b[:])
			id := hex.EncodeToString(b[:])
			if nodes[id] == nil {
				nodes[id] = &sessionNode{}
				return id
			}
		}
	}
	var parent any
	if leaf != "" {
		parent = leaf
	}
	ts := now.UTC().Format("2006-01-02T15:04:05.000Z")
	var buf bytes.Buffer
	appendLine := func(entry map[string]any) error {
		id := newID()
		entry["id"], entry["parentId"], entry["timestamp"] = id, parent, ts
		b, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
		parent = id
		return nil
	}
	for _, tc := range tools {
		err := appendLine(map[string]any{
			"type": "message",
			"message": map[string]any{
				"role":       "toolResult",
				"toolCallId": tc.ToolCallID,
				"toolName":   tc.ToolName,
				"content":    []map[string]string{{"type": "text", "text": note.toolText}},
				"details":    note.toolDetails,
				"isError":    true,
				"timestamp":  now.UnixMilli(),
			},
		})
		if err != nil {
			return nil, err
		}
	}
	if tools == nil {
		tools = []interruptedTool{}
	}
	err = appendLine(map[string]any{
		"type":       "custom_message",
		"customType": note.customType,
		"content":    note.content,
		"display":    true,
		"details":    note.details(tools),
	})
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return nil, err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		return nil, err
	}
	return tools, nil
}
