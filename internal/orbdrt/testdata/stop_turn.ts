// oryn_stop_turn 的真跑检查：用 bun 直接加载 oryn-orb.ts，给它一个假的 pi，按 omp 的顺序派发事件。断言：工具不进模型的
// 工具表；只有回合标识（当前回合最近一条 user / custom 输入的时间戳）一致才中止，且先写记录、只写一次；子 agent 的事件不算。
// 用法：bun testdata/stop_turn.ts <oryn-orb.ts 的路径>（由 stopturn_test.go 调用）。成功打印 OK，失败非零退出。
import { resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

delete process.env.ORYN_ARTIFACT_SOCK;
delete process.env.ORYN_RUNNER;

type Ctx = { agent: { kind: string }; isIdle: () => boolean; abort: () => void };
type Tool = {
	name: string;
	hidden?: boolean;
	defaultInactive?: boolean;
	execute: (id: string, params: unknown, signal: undefined, onUpdate: undefined, ctx: Ctx) => Promise<{ details?: { outcome?: string } }>;
};
// 参数 schema 用不到真校验：任何属性、任何调用都返回自身
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
const tools = new Map<string, Tool>();
const handlers = new Map<string, ((event: unknown, ctx: Ctx) => unknown)[]>();
const log: string[] = [];
const pi = {
	zod,
	on(event: string, h: (event: unknown, ctx: Ctx) => unknown) {
		handlers.set(event, [...(handlers.get(event) ?? []), h]);
	},
	registerTool(t: Tool) {
		tools.set(t.name, t);
	},
	registerCommand() {},
	sendMessage(m: { customType: string; content: string; display: boolean; excludeFromContext: boolean }) {
		if (m.customType !== "oryn-coordinator-stop" || !m.display || !m.excludeFromContext) fail(`记录不对：${JSON.stringify(m)}`);
		log.push(m.content);
	},
	getAllTools: () => [],
	getActiveTools: () => [],
	setActiveTools: async () => {},
};
// 扩展路径由命令行给出，只能动态加载
const mod = (await import(resolve(process.argv[2] ?? fail("缺少扩展路径参数")))) as { default: (pi: unknown) => void };
mod.default(pi);
const tool = tools.get("oryn_stop_turn") ?? fail("没有注册 oryn_stop_turn");
if (!tool.hidden || !tool.defaultInactive) fail("oryn_stop_turn 不能进模型的工具表");

let idle = true;
const ctx = (kind = "main"): Ctx => ({ agent: { kind }, isIdle: () => idle, abort: () => log.push("abort") });
const only = new Set(["agent_start", "message_start", "agent_end"]);
async function emit(type: string, event: object = {}, kind = "main") {
	if (!only.has(type)) fail(`没有这个事件：${type}`);
	for (const h of handlers.get(type) ?? []) await h({ type, messages: [], ...event }, ctx(kind));
}
const input = (timestamp: number, role = "user", kind = "main") => emit("message_start", { message: { role, timestamp, content: [] } }, kind);
async function expectStop(turn: number, want: string, why: string) {
	log.length = 0;
	const r = await tool.execute("c", { turn, space: "甲", reason: "跑偏" }, undefined, undefined, ctx());
	if (r.details?.outcome !== want) fail(`${why}：得到 ${r.details?.outcome}，应为 ${want}`);
	const wrote = want === "stopped" ? ["Space「甲」的协调者中止了本回合。\n原因：跑偏", "abort"] : [];
	if (JSON.stringify(log) !== JSON.stringify(wrote)) fail(`${why}：${JSON.stringify(log)}`);
}

await expectStop(1, "idle", "空闲");
idle = false;
await emit("agent_start");
await expectStop(0, "changed", "回合刚开始、还没看到输入");
await input(100);
await input(150, "user", "sub");
await input(160, "assistant");
await expectStop(100, "stopped", "同一回合");
await input(200);
await expectStop(100, "changed", "排队的下一条已经开始");
await expectStop(200, "stopped", "新的一条");
await emit("agent_end", { willContinue: true });
await expectStop(200, "stopped", "重试或压缩之后仍是同一回合");
await emit("agent_end");
await input(300, "custom");
await expectStop(200, "changed", "旧回合已经结束");
await expectStop(300, "changed", "回合之外的记录不算输入");
console.log("OK");
process.exit(0);
