package coord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// read_thread_activity（M56）：工作线程实际做了什么。每条带活动的消息一块，形态与续读同 read_thread（readtext.go）：
//
//	[seq 391 · toolCall · 58 字 · 本段 0–58]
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

// activityText 返回取一条条目活动正文的函数；red 非 nil 时头行与正文都已脱敏（未截断）。
func activityText(red *redact.Redactor) visibleText {
	return func(e transcript.Entry) (string, string, bool) {
		a, ok := transcript.ParseActivity(e)
		if !ok {
			return "", "", false
		}
		role, text := a.Role, a.Output
		switch a.Role {
		case "assistant":
			role = "toolCall"
			lines := make([]string, len(a.Calls))
			for i, c := range a.Calls {
				lines[i] = c.Name + " " + argsText(red, c.Args)
			}
			text = strings.Join(lines, "\n")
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

// argsText 把工具参数写成一行 JSON。字符串先逐个脱敏再编码：在编码后的文本里，转义会把凭据拆开或粘上前后的字符。
func argsText(red *redact.Redactor, raw json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return string(raw) // 整段随后再脱敏一次（activityText）
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(redactStrings(red, v)) != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func redactStrings(red *redact.Redactor, v any) any {
	switch x := v.(type) {
	case string:
		return red.Text(x)
	case []any:
		for i := range x {
			x[i] = redactStrings(red, x[i])
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[red.Text(k)] = redactStrings(red, e)
		}
		return out
	}
	return v
}

func (s *Service) toolReadThreadActivity(ctx context.Context, c toolCtx) threads.HostToolResult {
	return s.readTool(ctx, c, ToolReadThreadActivity, defaultActivityTail, "a message with tool activity",
		func(_ context.Context, red *redact.Redactor) (visibleText, error) { return activityText(red), nil })
}
