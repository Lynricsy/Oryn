// 加载实际扩展，在给定的会话分支上依次调用 revise_answer，打印每次的工具结果；另打印 context 处理器改过的消息。
// 用法：bun testdata/revise_answer.ts <oryn-orb.ts> <{kind, branch, calls, context} 的 JSON>
const [ext = "", input = ""] = process.argv.slice(2);
const { kind, branch, calls, context, batch } = JSON.parse(input) as {
	kind: string;
	branch: unknown[];
	calls: unknown[];
	context: unknown[];
	/** 同一批里有几个工具调用 */
	batch: number;
};
type Tool = { name: string; execute(...args: unknown[]): Promise<unknown> };
let tool: Tool | undefined;
let active = ["read", "revise_answer"];
const handlers: Record<string, ((event: unknown, ctx: unknown) => unknown)[]> = {};
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
const mod = await import(ext);
mod.registerReviseAnswer({
	zod,
	registerTool(t: Tool) {
		tool = t;
	},
	getActiveTools: () => active,
	setActiveTools: async (next: string[]) => {
		active = next;
	},
	on(type: string, h: (event: unknown, ctx: unknown) => unknown) {
		(handlers[type] ??= []).push(h);
	},
});
const ctx = { agent: { kind }, sessionManager: { getBranch: () => branch }, toolContext: { toolCall: { total: batch } } };
for (const h of handlers.session_start ?? []) await h({}, ctx);
const results = [];
for (const params of calls) results.push(await tool?.execute("call", params, undefined, undefined, ctx));
let messages: unknown;
for (const h of handlers.context ?? []) messages = ((await h({ messages: context }, ctx)) as { messages?: unknown } | undefined)?.messages;
console.log(JSON.stringify({ results, active, messages: messages ?? null }));
process.exit(0);
