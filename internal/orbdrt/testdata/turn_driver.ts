// 加载实际扩展，用 Core 的事件顺序驱动本地 orbd.sock。传入的是运行时在临时 HOME 安装的扩展，不是源码路径。
import { resolve } from "node:path";

type Entry = { id: string; parentId?: string; type: string; customType?: string; message?: { role: string } };
type Handler = (event: unknown, ctx: unknown) => unknown;

export async function driver(extension: string) {
	const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
	const mod = await import(resolve(extension));
	let handlers = new Map<string, Handler[]>();
	/** 装一个新的扩展实例：相当于 agent 进程重新启动，转录还是原来的。 */
	function start() {
		handlers = new Map();
		mod.default({
			zod,
			registerTool() {},
			on(type: string, handler: Handler) {
				handlers.set(type, [...(handlers.get(type) ?? []), handler]);
			},
		});
	}
	start();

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
	function add(entry: Entry) {
		leaf = { ...entry, parentId: leaf?.id };
		entries.set(entry.id, leaf);
	}
	function append(id: string, role: string) {
		const message = { role };
		add({ id, type: "message", message });
		return message;
	}
	async function emit(type: string, data = {}) {
		for (const handler of handlers.get(type) ?? []) await handler({ type, ...data }, ctx);
	}
	return {
		start,
		append,
		emit,
		/** 主人清空上下文。 */
		clear: (id: string) => add({ id, type: "reset_boundary" }),
		custom: (id: string, customType: string) => add({ id, type: "custom_message", customType }),
		/** 对话退回到某一条。 */
		rewind: (id: string) => {
			leaf = entries.get(id);
		},
		user: (id: string) => void emit("message_end", { message: append(id, "user") }),
		/** 执行一次工具。late 模拟异常的调用方：没有等待起拍回执，工具已经开始执行。 */
		async tool(id: string, run: () => void, late = false) {
			const call = { toolName: "bash", toolCallId: id, input: { command: "printf ..." } };
			append(`${id}-a`, "assistant");
			const gate = emit("tool_call", call);
			if (!late) await gate;
			void emit("tool_execution_start", call);
			run();
			await gate;
			append(`${id}-t`, "toolResult");
		},
	};
}
