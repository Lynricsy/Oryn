// 加载实际扩展，按给定的步骤驱动本地 orbd.sock：收尾之后没有新的用户消息又接着干。
// 用法：bun testdata/turn_resumed.ts <oryn-orb.ts> <仓库> <步骤…>
//   user:<id> 用户消息 · say 助手回复 · write:<文件> 用 bash 写文件 · read 只读工具 · skill 技能开启的一轮
//   pause 等后台任务（agent_end 带 willContinue）· end 收尾 · restart 换一个 agent 进程
import { mock } from "bun:test";
import * as fs from "node:fs";
import { chmodSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

const [extension = "", repo = "", ...steps] = process.argv.slice(2);
type Handler = (event: unknown, ctx: unknown) => unknown;
let handlers = new Map<string, Handler[]>();
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
// 单独的 Bun 子进程里只把续拍的写入送到满设备，真正收到 ENOSPC；工具写工作区照常。
let full = false;
if (steps.includes("no-space")) {
	const write = fs.writeFileSync;
	mock.module("node:fs", () => ({
		...fs,
		writeFileSync: (file: string | number, data: string) => {
			if (!full || typeof file !== "number") return write(file, data);
			try {
				write("/dev/full", data);
			} catch (err) {
				console.error((err as NodeJS.ErrnoException).code);
				throw err;
			}
		},
	}));
}
const mod = await import(resolve(extension));
function start() {
	handlers = new Map();
	mod.default({
		zod,
		registerTool() {},
		on: (type: string, h: Handler) => handlers.set(type, [...(handlers.get(type) ?? []), h]),
	});
}

type Entry = { id: string; parentId?: string; type: string; customType?: string; message?: { role: string } };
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
let n = 0;
function append(e: Omit<Entry, "id" | "parentId">, id = `e${++n}`) {
	leaf = { ...e, id, parentId: leaf?.id };
	entries.set(id, leaf);
	return e.message;
}
const reply = (role: string) => append({ type: "message", message: { role } });
async function emit(type: string, data = {}) {
	for (const h of handlers.get(type) ?? []) await h({ type, ...data }, ctx);
}
async function tool(toolName: string, run: () => void) {
	const call = { toolName, toolCallId: `c${++n}`, input: {} };
	reply("assistant");
	await emit("tool_call", call);
	void emit("tool_execution_start", call);
	run();
	reply("toolResult");
}

start();
for (const step of steps) {
	const [op, arg = ""] = step.split(":");
	if (op === "user") await emit("message_end", { message: append({ type: "message", message: { role: "user" } }, arg) });
	else if (op === "skill") append({ type: "custom_message", customType: "skill-prompt" });
	else if (op === "say") reply("assistant");
	else if (op === "read") await tool("read", () => {});
	else if (op === "write") await tool("bash", () => writeFileSync(join(repo, arg), `${step} ${n}\n`));
	else if (op === "lock") {
		await emit("session_shutdown");
		writeFileSync(join(repo, ".git/refs/oryn/turn-index.lock"), "");
	} else if (op === "readonly") {
		chmodSync(join(process.env.HOME!, ".oryn", "threads", process.env.ORYN_THREAD_ID!, "turn-segments"), 0o500);
	} else if (op === "no-space") full = true;
	else if (op === "exit") process.exit(23);
	else if (op === "pause") await emit("agent_end", { willContinue: true });
	else if (op === "end") await emit("agent_end");
	else if (op === "restart") {
		await emit("session_shutdown");
		start();
	} else throw new Error(`未知步骤 ${step}`);
}
await emit("session_shutdown");
