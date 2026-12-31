package agy

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
)

// 诊断里最多列多少个名字、每个多长：名字来自模型，不能原样无限回显。
const (
	maxListedNames = 20
	maxNameRunes   = 64
)

// notRun 附在每条诊断末尾，让模型知道没有副作用、可以放心重发。
const notRun = " The call was not executed."

// resolveCall 解析 agy 的 MCP 调用：call_tool 分发到目标工具，核对工具集，还原参数里被消解的斜杠命令。
// msg 非空时拒绝，内容是给模型看的诊断：哪里不对、该怎么重发。这里只核对形状，绝不替模型猜参数或改投别的工具；
// 参数是否合乎工具自己的 schema 由 omp 校验。诊断里不带参数的值。
func resolveCall(tools *conv.ToolSet, c mcpbridge.Call, slash *conv.Slash) (name, args, msg string) {
	name, raw := c.Name, c.Arguments
	if name == conv.CallToolName {
		if name, raw, msg = unwrapCallTool(c.Arguments); msg != "" {
			return "", "", msg + notRun
		}
		if tools == nil || !tools.Allows(name) {
			return "", "", unavailable(tools, name) + notRun
		}
	} else if tools == nil || !tools.Direct(name) {
		if tools != nil && tools.Allows(name) {
			return "", "", fmt.Sprintf("Tool %q is not declared directly in this session. Call `%s` with {\"name\": %q, \"arguments\": {...}} instead.%s",
				name, conv.ToolPrefix+conv.CallToolName, name, notRun)
		}
		return "", "", unavailable(tools, name) + notRun
	}
	switch kind := jsonKind(raw); kind {
	case "object":
		return name, slash.RestoreJSON(string(raw)), ""
	case "nothing":
		return name, "{}", ""
	default:
		return "", "", fmt.Sprintf("The arguments for %q must be a JSON object, but %s was sent. Send the parameters as an object, not as an encoded string or a list.%s",
			name, kind, notRun)
	}
}

// unwrapCallTool 取出 call_tool 的目标工具名与参数。
func unwrapCallTool(raw json.RawMessage) (name string, args json.RawMessage, msg string) {
	const shape = "{\"name\": \"<tool name>\", \"arguments\": {...}}"
	self := "`" + conv.ToolPrefix + conv.CallToolName + "`"
	var p map[string]json.RawMessage
	if json.Unmarshal(raw, &p) != nil {
		return "", nil, fmt.Sprintf("%s needs an object %s, but %s was sent.", self, shape, jsonKind(raw))
	}
	if json.Unmarshal(p["name"], &name) != nil || name == "" {
		return "", nil, fmt.Sprintf("%s needs %s: \"name\" is missing or not a string.", self, shape)
	}
	name = strings.TrimPrefix(name, conv.ToolPrefix)
	args = p["arguments"]
	delete(p, "name")
	delete(p, "arguments")
	if jsonKind(args) == "nothing" && len(p) > 0 {
		// 以前按空参数执行，模型写在外层的参数会无声丢失
		return "", nil, fmt.Sprintf("%s needs %s: \"arguments\" is missing, but these keys were sent next to \"name\": %s. Move the tool's parameters into \"arguments\".",
			self, shape, listNames(slices.Sorted(maps.Keys(p))))
	}
	return name, args, ""
}

// unavailable 是工具不在当前集合里的诊断：只有大小写或连字符不同的给出确切名字，否则列出能用的。
func unavailable(tools *conv.ToolSet, name string) string {
	msg := fmt.Sprintf("Tool %q is not available.", clipName(name))
	if tools == nil || len(tools.Known) == 0 {
		return msg + " No host tools are available in this request."
	}
	known := slices.Sorted(maps.Keys(tools.Known))
	fold := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	for _, k := range known {
		if fold(k) == fold(name) {
			return msg + fmt.Sprintf(" The exact name is %q; call it again with that name.", k)
		}
	}
	return msg + " Available host tools: " + listNames(known) + "."
}

func listNames(names []string) string {
	shown := names[:min(len(names), maxListedNames)]
	quoted := make([]string, len(shown))
	for i, n := range shown {
		quoted[i] = fmt.Sprintf("%q", clipName(n))
	}
	out := strings.Join(quoted, ", ")
	if rest := len(names) - len(shown); rest > 0 {
		out += fmt.Sprintf(" and %d more", rest)
	}
	return out
}

func clipName(s string) string {
	if r := []rune(s); len(r) > maxNameRunes {
		return string(r[:maxNameRunes]) + "…"
	}
	return s
}

// jsonKind 说出一段 JSON 的类型；没有内容或 null 是 "nothing"。
func jsonKind(raw json.RawMessage) string {
	t := strings.TrimSpace(string(raw))
	switch {
	case t == "" || t == "null":
		return "nothing"
	case t[0] == '{':
		return "object"
	case t[0] == '[':
		return "an array"
	case t[0] == '"':
		return "a string"
	case t == "true" || t == "false":
		return "a boolean"
	}
	return "a number"
}
