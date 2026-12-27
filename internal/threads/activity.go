package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 线程活动（Thread.activity）：working 线程最近一次工具调用的意图，供侧栏显示 agent 正在做什么。
// 来源是 tool_execution_start 帧与 delta 模式 message_update 的 toolcall_end 事件（该事件带完整的
// toolCall；流式中途的参数是不完整 JSON 的增量，不取）。只在内存中维护，变化时随 index.patch 推送。

// maxActivityRunes 是活动文本的长度上限（字符数）。
const maxActivityRunes = 120

type messageActivity struct {
	Event struct {
		Type     string `json:"type"`
		ToolCall *struct {
			Name      string       `json:"name"`
			Arguments activityArgs `json:"arguments"`
			Intent    string       `json:"intent"`
		} `json:"toolCall"`
	} `json:"assistantMessageEvent"`
}

func (a *messageActivity) text() string {
	tc := a.Event.ToolCall
	if a.Event.Type != "toolcall_end" || tc == nil {
		return ""
	}
	return toolActivity(tc.Name, tc.Arguments, tc.Intent)
}

type startActivity struct {
	Args   activityArgs `json:"args"`
	Intent string       `json:"intent"`
}

// decodeAgentFrame 在锁外一次取出实时缓冲和活动字段。仅字段类型错误时分开解码：
// 坏的活动不影响实时缓冲，坏的实时字段也不应丢掉有效活动。
func decodeAgentFrame(typ string, frame json.RawMessage) (*frameHead, string) {
	var activity string
	switch typ {
	case "message_update":
		// 普通文本、思考增量不含 toolcall_end。带转义时仍走完整解码，避免漏掉转义的事件名。
		if !bytes.Contains(frame, []byte(`"toolcall_end"`)) && !bytes.Contains(frame, []byte(`\u`)) {
			return decodeLiveFrame(frame), ""
		}
		var f struct {
			frameHead
			messageActivity
		}
		if json.Unmarshal(frame, &f) == nil {
			return &f.frameHead, f.text()
		}
		var a messageActivity
		if json.Unmarshal(frame, &a) == nil {
			activity = a.text()
		}
	case "tool_execution_start":
		var f struct {
			frameHead
			startActivity
		}
		if json.Unmarshal(frame, &f) == nil {
			return &f.frameHead, toolActivity(f.ToolName, f.Args, f.Intent)
		}
		var a struct {
			ToolName string `json:"toolName"`
			startActivity
		}
		if json.Unmarshal(frame, &a) == nil {
			activity = toolActivity(a.ToolName, a.Args, a.Intent)
		}
	}
	return decodeLiveFrame(frame), activity
}

// 只解码摘要候选字段，不复制整段 args（如 write 的文件正文）。与原 map 一样，键严格区分大小写。
type activityArgs struct {
	I       any `json:"i,case:strict"`
	Intent  any `json:"intent,case:strict"`
	Path    any `json:"path,case:strict"`
	Pattern any `json:"pattern,case:strict"`
	Command any `json:"command,case:strict"`
	Query   any `json:"query,case:strict"`
	Name    any `json:"name,case:strict"`
	Task    any `json:"task,case:strict"`
	Title   any `json:"title,case:strict"`
}

func (a *activityArgs) UnmarshalJSON(raw []byte) error {
	// 非对象或参数类型不符不应使整帧解码失败，仍可回退到 intent 或工具名。
	type fields activityArgs
	*a = activityArgs{}
	_ = json.Unmarshal(raw, (*fields)(a))
	return nil
}

// toolActivity 按 omp activity/index.ts argumentsSummary 的规则取一次工具调用的摘要：
// 意图（intent 字段或参数 i / intent）优先，否则按工具取 path / pattern / command 等，最后回退为工具名。
func toolActivity(name string, args activityArgs, intent string) string {
	// 投递（tell_owner、视图）不是在干活：不盖掉上一条活动
	if transcript.IsSpeechTool(name) {
		return ""
	}
	if v := oneLine(intent); v != "" {
		return clipActivity(v)
	}
	first := func(values ...any) string {
		for _, value := range values {
			if s, ok := value.(string); ok {
				if v := oneLine(s); v != "" {
					return v
				}
			}
		}
		return ""
	}
	v := first(args.I, args.Intent)
	if v == "" {
		switch name {
		case "read", "glob", "write", "edit":
			v = first(args.Path)
		case "grep":
			parts := make([]string, 0, 2)
			for _, value := range []any{args.Pattern, args.Path} {
				if s := first(value); s != "" {
					parts = append(parts, s)
				}
			}
			v = strings.Join(parts, " · ")
		case "bash":
			v = first(args.Command)
		default:
			v = first(args.Path, args.Pattern, args.Command, args.Query, args.Name, args.Task, args.Title)
		}
	}
	if v == "" {
		v = oneLine(name)
	}
	return clipActivity(v)
}

// oneLine 把空白（含换行）折叠为单个空格并去掉首尾空白。
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func clipActivity(s string) string {
	if utf8.RuneCountInString(s) <= maxActivityRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxActivityRunes-1]) + "…"
}

// activityPtr 返回线程当前活动（无则 nil，API 中省略）。
func (s *Service) activityPtr(id string) *string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.activity[id]; ok {
		return &v
	}
	return nil
}

// clearActivity 清除线程活动，返回是否有变化。
func (s *Service) clearActivity(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.activity[id]; !ok {
		return false
	}
	delete(s.activity, id)
	return true
}

// setActivityLocked 在线程 working 时记录活动；与当前值相同则不推送（同一次工具调用的 toolcall_end 与
// tool_execution_start 通常给出同一意图，只推一次）。调用方持有 t.mu，并已确认线程 working。
func (s *Service) setActivityLocked(ctx context.Context, t *thread, v string) {
	if v == "" {
		return
	}
	s.mu.Lock()
	changed := s.activity[t.id] != v
	if changed {
		s.activity[t.id] = v
	}
	s.mu.Unlock()
	if !changed {
		return
	}
	s.publish(ctx, t.id)
	if checked := s.checking(t.id); checked != "" { // 隐藏的对话自己不推送：换成推送被查的那条
		s.go_(func(ctx context.Context) { s.Publish(ctx, checked) })
	}
}
