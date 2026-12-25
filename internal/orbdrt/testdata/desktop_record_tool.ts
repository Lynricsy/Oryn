// desktop_record 的真跑检查：用 bun 直接加载 oryn-orb.ts，给它一个假的 pi 和一个说 orbd.sock 协议的假 orbd。
// 断言：stop 缺标题或说明时报错、不向 orbd 发停止请求（录制照常进行）；补齐后停止，details 原样是录像。
// 用法：bun testdata/desktop_record_tool.ts <oryn-orb.ts 的路径>（由 deskrecord_tool_test.go 调用）。成功打印 OK，失败非零退出。
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

const dir = mkdtempSync(join(tmpdir(), "oryn-record-"));
process.on("exit", () => rmSync(dir, { recursive: true, force: true }));
const sock = join(dir, "orbd.sock");
const calls: string[] = [];
const recording = { path: "/r/a.mp4", bytes: 9, durationMs: 1000, width: 1280, height: 800, truncated: false, stoppedBy: "agent" };
const server = createServer((conn: Socket) => {
	let buf = "";
	conn.setEncoding("utf8");
	conn.on("error", () => {});
	conn.on("data", (chunk: string) => {
		buf += chunk;
		const i = buf.indexOf("\n");
		if (i < 0) return;
		const { method } = JSON.parse(buf.slice(0, i));
		if (method.startsWith("desktop.record.")) calls.push(method);
		const result = method === "desktop.record.stop" ? recording : { path: recording.path };
		conn.end(`${JSON.stringify({ type: "result", result })}\n`);
	});
});
const listening = Promise.withResolvers<void>();
server.listen(sock, listening.resolve);
await listening.promise;

process.env.ORYN_ARTIFACT_SOCK = sock;
process.env.ORYN_THREAD_ID = "T-record";
process.env.HOME = dir;
delete process.env.ORYN_RUNNER;
// 有这个文件才算启用了桌面
mkdirSync(join(dir, ".oryn", "core"), { recursive: true });
writeFileSync(join(dir, ".oryn", "core", "desktop.yml"), "");

const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
type Result = { content: { text: string }[]; isError?: boolean; details?: unknown };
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
const tool = tools.get("desktop_record") ?? fail("没有注册 desktop_record");

let r = await tool.execute("1", { action: "start" });
if (r.isError || calls.join() !== "desktop.record.start") fail(`start：${JSON.stringify([r, calls])}`);

for (const params of [{}, { title: "登录" }, { title: " ", summary: "说明" }, { title: "登录", summary: "" }]) {
	r = await tool.execute("1", { action: "stop", ...params });
	if (!r.isError || calls.length !== 1) fail(`缺标题或说明时不应停止录制：${JSON.stringify([params, r, calls])}`);
}

r = await tool.execute("1", { action: "stop", title: "登录", summary: "输入密码后进入首页。" });
if (r.isError || calls[1] !== "desktop.record.stop") fail(`stop：${JSON.stringify([r, calls])}`);
if (JSON.stringify(r.details) !== JSON.stringify(recording)) fail(`details：${JSON.stringify(r.details)}`);
console.log("OK");
process.exit(0);
