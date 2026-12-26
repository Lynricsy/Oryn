// 加载实际扩展，按给定的会话树触发一次 before_agent_start，打印它要附带的说明（没有时为 null）。
// 用法：bun testdata/undo_notice.ts <oryn-orb.ts> <{entries, leaf} 的 JSON>
const [ext = "", input = ""] = process.argv.slice(2);
type Entry = { id: string; parentId?: string };
const { entries, leaf } = JSON.parse(input) as { entries: Entry[]; leaf: string };
const byId = new Map(entries.map((e) => [e.id, e]));

type Handler = (event: unknown, ctx: unknown) => Promise<{ message?: unknown } | undefined>;
const handlers: Handler[] = [];
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
const mod = await import(ext);
mod.default({
	zod,
	registerTool() {},
	getActiveTools: () => [],
	getAllTools: () => [],
	on(type: string, h: Handler) {
		if (type === "before_agent_start") handlers.push(h);
	},
});
const ctx = {
	agent: { kind: "main" },
	sessionManager: {
		getBranch: () => {
			const branch: Entry[] = [];
			for (let e = byId.get(leaf); e; e = byId.get(e.parentId ?? "")) branch.unshift(e);
			return branch;
		},
	},
};
let message: unknown = null;
for (const h of handlers) message = (await h({ systemPrompt: [] }, ctx))?.message ?? message;
console.log(JSON.stringify(message));
process.exit(0);
