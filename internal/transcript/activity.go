package transcript

import "encoding/json"

// Activity 是一条消息里 agent（或主人用 `!` / `$`）实际做的事：assistant 的工具调用、一条工具结果，或一次 bash / python 执行。
// 不含思考与普通正文。
type Activity struct {
	// Role 是 assistant / toolResult / bashExecution / pythonExecution。
	Role string
	// Calls 只在 assistant 上有。
	Calls []ToolCall
	// Tool 是工具结果的工具名；Input 是执行的命令或代码。
	Tool, Input string
	// Output 是工具结果的文本，或执行的输出。
	Output string
	Images int
	// ExitCode 为 nil 表示没有退出码（被取消、仍在后台）。
	ExitCode             *int
	Cancelled, Truncated bool
	IsError              bool
}

// ParseActivity 取一条条目里的活动；没有活动（含没有工具调用的 assistant 消息）时 ok 为假。
func ParseActivity(e Entry) (Activity, bool) {
	m, ok := ParseMessage(e)
	if !ok {
		return Activity{}, false
	}
	a := Activity{Role: m.Role, Calls: m.ToolCalls, Tool: m.ToolName, Output: m.Text, Images: m.Images, IsError: m.IsError}
	switch m.Role {
	case "assistant":
		a.Output = ""
		return a, len(m.ToolCalls) > 0
	case "toolResult":
		return a, true
	case "bashExecution", "pythonExecution":
	default:
		return Activity{}, false
	}
	var p struct {
		Message struct {
			Command   string `json:"command"`
			Code      string `json:"code"`
			Output    string `json:"output"`
			ExitCode  *int   `json:"exitCode"`
			Cancelled bool   `json:"cancelled"`
			Truncated bool   `json:"truncated"`
		} `json:"message"`
	}
	if json.Unmarshal(e.Payload, &p) != nil {
		return Activity{}, false
	}
	x := p.Message
	a.Input, a.Output, a.ExitCode, a.Cancelled, a.Truncated = x.Command, x.Output, x.ExitCode, x.Cancelled, x.Truncated
	if m.Role == "pythonExecution" {
		a.Input = x.Code
	}
	a.IsError = x.Cancelled || x.ExitCode != nil && *x.ExitCode != 0
	return a, true
}
