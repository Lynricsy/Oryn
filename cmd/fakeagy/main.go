// fakeagy 是脚本化的 `agy` 替身（计划 M50 S2），供 internal/agy 各包的测试使用。
//
// # 子命令
//
//	fakeagy acp [--process-per-session] [--disable-telemetry] [--gemini-dir <dir>] [--log-file <file>] [--script <file>]
//	    扮演 `agy acp`：stdin / stdout 上跑换行分隔的 ACP JSON-RPC 2.0。其余 `--xxx` 开关接受并忽略。
//	fakeagy acp --login [--gemini-dir <dir>]
//	    扮演登录：stdout 打印 https://accounts.google.com/… 授权地址与提示，从 stdin 读一行授权码；
//	    授权码为空或等于 login.rejectCode（默认 "bad-code"）时 stderr 报错、退出码 1；
//	    否则写 <gemini-dir>/antigravity-cli/antigravity-oauth-token（0600），打印 "Signed in as <email>"，退出码 0。
//	fakeagy usage
//	    stdout 打印额度 JSON（脚本的 usage，缺省见下）；脚本 usageUnsupported 为真时 stderr 报 unknown command、退出码 2。
//	fakeagy -p /usage --output-format json
//	    stdout 打印 {"command":{"data":<同上的额度 JSON>}}。
//	fakeagy --version
//	    打印脚本的 version（缺省 1.5.30）。
//
// 脚本是一个 JSON 文件，路径取 --script、环境变量 FAKEAGY_SCRIPT，或可执行文件旁的 <可执行文件>.json（网关从零构造 agy 的
// 环境，端到端测试用这一种）；都没有时全部取缺省。
// 环境变量 FAKEAGY_RECORD 非空时，acp 模式把 stdin 收到的每一帧原样追加到该文件（JSONL），供测试断言请求内容。
// --gemini-dir 缺省时会话只在内存里；给了时 session/new 建会话库 <gemini-dir>/antigravity-cli/conversations/<id>.db
// （sqlite，表 gen_metadata(idx INTEGER PRIMARY KEY, data BLOB)），session/resume 认库文件存在的会话（模拟进程重启后续接）。
//
// # 脚本格式
//
//	{
//	  "version": "1.5.30",                  // agentInfo.version 与 --version
//	  "models": [{"value": "gemini-4-carbon", "name": "Gemini 4 Carbon", "description": ""}],
//	                                        // configOptions 里 model 的可选值；缺省 gemini-4-carbon、gemini-4-hydrogen
//	  "groupedModels": false,               // 为真时 model 的 options 用分组形状 [{group, name, options:[…]}]
//	  "thoughtLevels": ["low", "medium", "high"], // thought_level 的可选值；[] 表示不发 thought_level 这一项
//	  "defaultLevel": "medium",             // thought_level 初值；缺省取中间那个
//	  "commands": ["help", "usage"],        // session/new / resume 之后的 available_commands_update；缺省 help、usage、model
//	  "requireLogin": false,                // 为真时没有凭据文件则 session/new、resume 回 -32000 Authentication required
//	  "newSessionError": {"code": -32000, "message": "…", "data": …}, // session/new 一律回这个错误
//	  "resumeError": {…},                   // session/resume 一律回这个错误
//	  "closeError": {…},                    // session/close 一律回这个错误（会话与回合照旧，模拟关不掉的 worker）
//	  "ignoreCancel": false,                // 为真时 session/cancel 不起作用（模拟不响应取消的 agy）
//	  "steerHoldMs": 0,                     // steering 时被顶替的 session/prompt 延迟这么久才返回（模拟迟迟不落定）
//	  "contextSize": 512000,                // usage_update.size
//	  "delayMs": 0,                         // 流式块之间的间隔
//	  "login": {"url": "…", "email": "owner@example.com", "rejectCode": "bad-code"},
//	  "usage": {…},                         // 额度 JSON，缺省 {"groups":[{"name","description","buckets":[{"id","name","window",
//	                                        //   "remaining_fraction","reset_time","disabled"}]}]}
//	  "usageUnsupported": false,
//	  "turns": [ … ]                        // 剧本，见下
//	}
//
// 每次 session/prompt 取本次 prompt 的文本（全部 text 块与 resource 的 text 以换行连接），在 turns 里按顺序找第一个
// match 是该文本子串（空串匹配一切）且还有剩余次数（times，0 = 不限）的剧本执行；都不匹配时执行缺省剧本 [{"echo": true}]。
// 剧本：
//
//	{"match": "子串", "times": 1, "steps": [ … ], "usage": {…} 或 null, "stopReason": "end_turn"}
//
// usage 缺省时按字节数粗估（inputTokens = prompt 字节/4+1 …）；写 null 时结果不带 usage。回合结束前自动发一条
// usage_update{used: 本会话累计输入估计, size: contextSize}。
//
// 步骤（每步只写一种键）：
//
//	{"text": "…", "chunk": 3}      agent_message_chunk；chunk > 0 时按 chunk 个字符切成多块
//	{"thought": "…", "chunk": 3}   agent_thought_chunk
//	{"echo": true}                 回显 "prompt:<本次 prompt 文本>\n"
//	{"tool": {"name": "read", "arguments": {…}, "server": "oryn", "permission": false, "conversationId": "…", "timeoutMs": 0}}
//	                               经会话的 HTTP MCP 服务器（server 缺省取第一个）真发 tools/call：先发 tool_call（title 与 name
//	                               都是 mcp_<server>_<name>，status pending）；permission 为真时先发 session/request_permission，
//	                               选中的不是 allow_* 就回显 "tool:<name>:rejected\n" 并跳过；然后 tool_call_update in_progress →
//	                               POST（Authorization 等取 mcpServers 的 headers，_meta 带 antigravity.google/conversation_id 与
//	                               progressToken；conversationId 可覆盖会话 id）→ tool_call_update completed / failed；
//	                               回显 "tool:<name>:ok:<文本>\n"（isError 时 error，JSON-RPC 错误时 rpcerror:<message>，
//	                               HTTP 失败时 httperror:<原因>）；文本是 text 内容直接相连，图片写成 [image <mime> <base64 长度>]；
//	                               timeoutMs > 0 时 MCP 请求到期即放弃（agy 自己的 MCP 期限），记 httperror，回合照常往下走
//	{"tools": [{…}, {…}]}          并行发多个 tools/call，全部返回后按脚本顺序回显
//	{"listTools": true}            重新 tools/list，回显 "tools:<名字,逗号分隔>\n"
//	{"native": {"title": "run_command", "kind": "execute", "permission": true}}
//	                               模拟原生工具：tool_call（status in_progress）；permission 为真时先请求权限，被拒回显
//	                               "native:<title>:rejected\n"，否则发 completed 并回显 "native:<title>:ran\n"
//	{"permission": {"title": "…", "kind": "other"}}  单独请求一次权限，回显 "permission:<outcome>:<optionId>\n"
//	{"usageUpdate": {"used": 100, "size": 1000}}     usage_update
//	{"genMetadata": {"input": 1, "output": 2, "cacheRead": 3, "cacheWrite": 4, "thought": 5}}
//	                               往会话库 gen_metadata 追加一行；data 是 protobuf：f1{ f4{ f2 输入, f3 输出, f4 缓存写,
//	                               f5 缓存读, f9 思考 } }；给 "raw": "<base64>" 时原样写入（测试解析失败）
//	{"sleepMs": 50}                等待（session/cancel 可打断）
//	{"waitCancel": true}           挂住直到 session/cancel
//	{"error": {"code": -32603, "message": "…", "data": …}}  以 JSON-RPC 错误结束本次 session/prompt
//	{"stop": "max_tokens"}         立即以该 stopReason 结束
//	{"exit": 3}                    进程立即以该退出码退出（模拟崩溃）
//
// agy 的错误多以通知行出现在正文里，用 text 步骤原样写出即可，例如：
//
//	{"text": "⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): …\n"}         重试通知
//	{"text": "⚠ Individual quota reached. Your quota Resets in 4h12m3s.\n"}           额度用完
//	{"text": "⚠ Error: RESOURCE_EXHAUSTED\n"}                                       裸 RESOURCE_EXHAUSTED
//	{"text": "⚠ 403 PERMISSION_DENIED, reason: TOS_VIOLATION\n"}                    账号停用
//	{"text": "⚠ VALIDATION_REQUIRED: Verification Required https://…\n"}            要求验证
//
// 以 ACP 错误结束的写 error 步骤，例如 {"error": {"code": -32000, "message": "Authentication required"}}。
//
// 权限请求的选项固定为 proceed_once（allow_once）、proceed_always（allow_always）、cancel（reject_once）。
// session/cancel 取消进行中的回合：睡眠与等待被打断、进行中的 MCP 请求被中止（桥那边看到客户端断开），
// 该回合的 session/prompt 以 stopReason cancelled 返回。
// 回合进行中同一会话又来 session/prompt 视为 steering：之前那个 session/prompt 立即以 end_turn 返回，回合继续、
// 以新的请求作结；steering 的文本在当前步骤结束后回显为 "steer:<文本>\n"。
// session/load 把内存里的历史按 user_message_chunk / agent_message_chunk 发回；session/close 取消回合并忘掉会话。
// 未知方法回 -32601。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}
