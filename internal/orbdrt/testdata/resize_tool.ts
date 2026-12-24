// request_orb_resize 的真跑检查：用 bun 直接加载 oryn-orb.ts，给它一个假的 pi 和一个说 orbd.sock 协议的假控制面。
// 断言：省略 type 只列配置、不带申请；没写理由时不发请求；mode 决定说明里会不会中断；控制面拒绝时 isError。
// 用法：bun testdata/resize_tool.ts <oryn-orb.ts 的路径>（由 resizetool_test.go 调用）。成功打印 OK，失败非零退出。
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

const dir = mkdtempSync(join(tmpdir(), "oryn-resize-"));
process.on("exit", () => rmSync(dir, { recursive: true, force: true }));
const sock = join(dir, "orbd.sock");
const calls: Record<string, unknown>[] = [];
let mode = "live";
let refuse = false;
const server = createServer((conn: Socket) => {
	let buf = "";
	conn.setEncoding("utf8");
	conn.on("error", () => {});
	conn.on("data", (chunk: string) => {
		buf += chunk;
		const i = buf.indexOf("\n");
		if (i < 0) return;
		const req = JSON.parse(buf.slice(0, i));
		if (req.method !== "orb.resize") {
			conn.end(`${JSON.stringify({ type: "result", result: {} })}\n`);
			return;
		}
		calls.push(req.params);
		const result = {
			current: "small",
			types: [
				{ name: "large", cpus: 8, memoryMB: 16384 },
				{ name: "free", cpus: 0, memoryMB: 0 },
			],
			...(req.params.type ? { resize: { mode } } : {}),
		};
		const reply = refuse ? { type: "error", code: "resize_pending", message: "already waiting" } : { type: "result", result };
		conn.end(`${JSON.stringify(reply)}\n`);
	});
});
const listening = Promise.withResolvers<void>();
server.listen(sock, listening.resolve);
await listening.promise;

process.env.ORYN_ARTIFACT_SOCK = sock;
process.env.ORYN_THREAD_ID = "T-resize";
process.env.HOME = dir;
delete process.env.ORYN_RUNNER;

const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
type Result = { content: { text: string }[]; isError?: boolean };
type Tool = { name: string; execute: (id: string, params: unknown, signal?: AbortSignal) => Promise<Result> };
const tools = new Map<string, Tool>();
const pi = {
	zod,
	on() {},
	registerTool(t: Tool) {
		tools.set(t.name, t);
	},
	getAllTools: () => [],
	getActiveTools: () => [],
	setActiveTools: async () => {},
};
// 扩展路径由命令行给出，只能动态加载；先设好上面的环境变量再加载。
const mod = (await import(resolve(process.argv[2] ?? fail("缺少扩展路径参数")))) as { default: (pi: unknown) => void };
mod.default(pi);
const tool = tools.get("request_orb_resize") ?? fail("没有注册 request_orb_resize");
const run = async (params: unknown) => {
	const r = await tool.execute("1", params);
	return { text: r.content.map((c) => c.text).join("\n"), isError: r.isError === true };
};

let r = await run({});
if (r.isError || !r.text.includes("large：8 核，16 GB") || !r.text.includes("free：CPU 不限，内存不限")) fail(`列配置：${r.text}`);
if (JSON.stringify(calls) !== JSON.stringify([{ threadId: "T-resize" }])) fail(`列配置的请求：${JSON.stringify(calls)}`);

r = await run({ type: "large" });
if (!r.isError || calls.length !== 1) fail("没写理由时不应发出申请");

r = await run({ type: "large", reason: "编译内存不够" });
if (r.isError || r.text.includes("/tmp 会清空")) fail(`就地生效：${r.text}`);
if (calls[1]?.type !== "large" || calls[1]?.reason !== "编译内存不够") fail(`申请的参数：${JSON.stringify(calls[1])}`);

mode = "swap";
r = await run({ type: "free", reason: "x" });
if (!r.text.includes("/tmp 会清空")) fail(`换机器要说明会中断：${r.text}`);

refuse = true;
r = await run({ type: "large", reason: "x" });
if (!r.isError) fail("控制面拒绝时应为错误");
console.log("OK");
process.exit(0);
