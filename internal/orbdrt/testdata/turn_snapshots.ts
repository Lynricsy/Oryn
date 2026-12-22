// 加载实际扩展，用 Core 的事件顺序驱动本地 orbd.sock。首个工具一获放行就同步写两个仓库。
import { execFileSync } from "node:child_process";
import { resolve } from "node:path";

const [extension, repo, linked] = process.argv.slice(2);
const handlers = new Map<string, ((event: unknown, ctx: unknown) => unknown)[]>();
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
// 传入的是运行时在临时 HOME 安装的扩展，不是源码路径。
const mod = await import(resolve(extension));
mod.default({
	zod,
	registerTool() {},
	on(type: string, handler: (event: unknown, ctx: unknown) => unknown) {
		handlers.set(type, [...(handlers.get(type) ?? []), handler]);
	},
});

type Entry = { id: string; parentId?: string; type: "message"; message: { role: string } };
const entries = new Map<string, Entry>();
let leaf: Entry | undefined;
const ctx = {
	agent: { kind: "main" },
	sessionManager: {
		getLeafEntry: () => leaf,
		getLeafId: () => leaf?.id,
		getEntry: (id: string) => entries.get(id),
	},
};
function append(id: string, role: string) {
	leaf = { id, parentId: leaf?.id, type: "message", message: { role } };
	entries.set(id, leaf);
	return leaf.message;
}
async function emit(type: string, data = {}) {
	for (const handler of handlers.get(type) ?? []) await handler({ type, ...data }, ctx);
}
function user(id: string) {
	void emit("message_end", { message: append(id, "user") });
}
async function bash(id: string, late = false) {
	const call = { toolName: "bash", toolCallId: id, input: { command: "printf ..." } };
	const gate = emit("tool_call", call);
	// 模拟异常的调用方：没有等待起拍回执，工具已经开始执行。
	if (!late) await gate;
	void emit("tool_execution_start", call);
	execFileSync("bash", ["-ec", 'printf "%s\\n" "$1" > "$2/a.txt"; printf "%s\\n" "$1" > "$3/a.txt"', "bash", id, repo, linked]);
	await gate;
	append(`${id}-a`, "assistant");
	append(`${id}-t`, "toolResult");
}

user("first");
user("continued");
await bash("one");
// agent_end 是通知，不等待，下一回合必须仍然等前一轮收拍。
void emit("agent_end");
user("second");
await bash("two");
await emit("agent_end", { willContinue: true });
user("steer");
await bash("three");
await emit("agent_end");
user("overrun");
await bash("before-late");
await emit("agent_end");
// 上轮收拍还在进行，本轮起拍也已排队。阻止事件循环处理回执，强行执行 bash，两个边界都必须失效。
await emit("message_end", { message: append("late", "user") });
await bash("four", true);
await emit("agent_end");
user("text");
append("answer", "assistant");
await emit("agent_end");
await emit("session_shutdown");
