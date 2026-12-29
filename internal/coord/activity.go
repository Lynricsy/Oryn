package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// read_thread_activity（M56）：工作线程实际做了什么。每条带活动的消息一块，形态与续读同 read_thread（readtext.go）：
//
//	[seq 391 · toolCall · 仍在进行：1 个调用还没有结果 · 58 字 · 本段 0–58]
//	bash {"command":"go test ./..."}
//	[seq 392 · toolResult bash · isError · 9312 字 · 本段 0–8000]
//	…
//	[seq 393 · bashExecution · exit 1 · isError · 20 字 · 本段 0–20]
//	$ make
//	<输出>

const (
	defaultActivityTail = 10
	// maxToolName 是头行里工具名的上限（MCP 工具名来自外部）。
	maxToolName = 100
	// noOutput 是没有文本的结果的正文。
	noOutput = "(no text output)"
)

// openCalls 是分支末尾还没有结果的工具调用：发出它们的消息的 seq，与写进头行的说明。没有时 seq 为 0。
type openCalls struct {
	seq  int64
	note string
}

// findOpenCalls 从分支末尾往回找。一条 assistant 消息里的调用全部有结果之后才会有下一条 assistant 消息，所以只有最后一条
// assistant 消息可能带着没有结果的调用。
func (s *Service) findOpenCalls(ctx context.Context, t db.Thread) (openCalls, error) {
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err != nil {
		return openCalls{}, err
	}
	var open openCalls
	done := map[string]bool{}
	err = branch.Backward(ctx, func(e transcript.Entry) bool {
		m, ok := transcript.ParseMessage(e)
		if !ok {
			return true
		}
		if m.Role == "toolResult" {
			done[m.ToolCallID] = true
		}
		if m.Role != "assistant" {
			return true
		}
		n := 0
		for _, c := range m.ToolCalls {
			if !done[c.ID] {
				n++
			}
		}
		if n > 0 {
			open = openCalls{seq: e.Seq, note: fmt.Sprintf("仍在进行：%d 个调用还没有结果", n)}
			if t.State == threads.StateIdle || t.State == threads.StateError {
				open.note = fmt.Sprintf("已中断：%d 个调用没有结果", n)
			}
		}
		return false
	})
	return open, err
}

// advisorActivity 只取可见的顾问意见和顾问状态。状态为避免重复显示通知而隐藏，仍可供协调者查阅。
func advisorActivity(e transcript.Entry) (string, string, bool) {
	raw := e.Payload
	if e.Type == "message" {
		var entry struct {
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(raw, &entry) != nil {
			return "", "", false
		}
		raw = entry.Message
	}
	var m struct {
		Role       string `json:"role"`
		CustomType string `json:"customType"`
		Display    bool   `json:"display"`
		Content    string `json:"content"`
		Details    struct {
			Notes []struct {
				Advisor  string `json:"advisor"`
				Severity string `json:"severity"`
				Note     string `json:"note"`
			} `json:"notes"`
		} `json:"details"`
	}
	if json.Unmarshal(raw, &m) != nil || e.Type == "message" && m.Role != "custom" {
		return "", "", false
	}
	switch m.CustomType {
	case transcript.AdvisorCustomType:
		if !m.Display {
			return "", "", false
		}
		var notes []string
		for _, n := range m.Details.Notes {
			if strings.TrimSpace(n.Note) != "" {
				label := strings.TrimSpace(n.Advisor + " " + n.Severity)
				if label != "" {
					label = "[" + oneLineText(label) + "] "
				}
				notes = append(notes, label+n.Note)
			}
		}
		if len(notes) > 0 {
			return m.CustomType, strings.Join(notes, "\n"), true
		}
	case transcript.AdvisorStatusCustomType:
	default:
		return "", "", false
	}
	return m.CustomType, m.Content, strings.TrimSpace(m.Content) != ""
}

// activityText 返回取一条条目活动正文的函数；red 非 nil 时头行与正文都已脱敏（未截断）。open 标出还没有结果的调用。
func activityText(red *redact.Redactor, open openCalls) visibleText {
	return func(e transcript.Entry) (string, string, bool) {
		a, ok := transcript.ParseActivity(e)
		if !ok {
			role, text, visible := advisorActivity(e)
			if !visible {
				return "", "", false
			}
			return role, red.Text(text), true
		}
		role, text := a.Role, a.Output
		switch a.Role {
		case "assistant":
			role = "toolCall"
			lines := make([]string, len(a.Calls))
			for i, c := range a.Calls {
				lines[i] = c.Name + " " + argsText(c.Args)
			}
			text = strings.Join(lines, "\n")
			if open.seq != 0 && e.Seq == open.seq {
				role += " · " + open.note
			}
		case "toolResult":
			// 先脱敏再截工具名，截断不会留下认不出来的半个凭据
			role += " " + truncRunes(red.Text(a.Tool), maxToolName)
			if a.Images > 0 {
				text = strings.TrimPrefix(fmt.Sprintf("%s\n[%d image(s)]", text, a.Images), "\n")
			}
		default:
			prompt := "$ "
			if a.Role == "pythonExecution" {
				prompt = ">>> "
			}
			text = prompt + a.Input + "\n" + a.Output
			if a.ExitCode != nil {
				role += fmt.Sprintf(" · exit %d", *a.ExitCode)
			}
			if a.Cancelled {
				role += " · cancelled"
			}
			if a.Truncated {
				role += " · output truncated by the shell"
			}
		}
		if a.IsError {
			role += " · isError"
		}
		if text = red.Text(text); strings.TrimSpace(text) == "" {
			text = noOutput
		}
		return role, text, true
	}
}

// argsText 把工具参数写成一行 JSON。解开再编码是为了统一转义：库里的 `<` `>` `&` 可能写成 \u003c 等，那种形态的凭据脱敏器
// 认不出来。
func argsText(raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return string(raw)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // 刚解出来的 JSON 值，写内存不会失败
	return strings.TrimSuffix(buf.String(), "\n")
}

func (s *Service) toolReadThreadActivity(ctx context.Context, c toolCtx) threads.HostToolResult {
	return s.readTool(ctx, c, ToolReadThreadActivity, defaultActivityTail, "a message with tool activity, a visible advisor opinion or an advisor status",
		func(ctx context.Context, t db.Thread, red *redact.Redactor) (visibleText, error) {
			open, err := s.findOpenCalls(ctx, t)
			return activityText(red, open), err
		})
}
