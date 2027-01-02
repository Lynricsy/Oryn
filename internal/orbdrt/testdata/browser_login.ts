// browser_login（1Password 代填登录）的真跑检查：用 bun 直接加载 oryn-orb.ts，给它一个假的 pi 和一个说 orbd.sock 协议的
// 假服务端。断言桌面启用时注册 browser_login（essential）；list / fill / otp 发出的 login.list / login.fill 参数（threadId、
// field、url）；结果文本；缺 id 时不发请求；错误码翻成可操作的英文说明；桌面指引里有 browser_login 的用法。
// 用法：bun testdata/browser_login.ts <oryn-orb.ts 的路径>（由 loginfill_test.go 调用）。成功打印 OK，失败非零退出。
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

const extPath = process.argv[2];
if (!extPath) fail("缺少扩展路径参数");

const dir = mkdtempSync(join(tmpdir(), "oryn-login-tool-"));
mkdirSync(join(dir, ".oryn", "core"), { recursive: true });
writeFileSync(join(dir, ".oryn", "core", "desktop.yml"), "");
const sock = join(dir, "orbd.sock");
type Req = { method: string; params: { threadId: string; id?: string; field?: string; url?: string } };
const requests: Req[] = [];
let fillError = "";

const server = createServer((conn: Socket) => {
	let buf = "";
	conn.setEncoding("utf8");
	conn.on("data", (chunk: string) => {
		buf += chunk;
		const i = buf.indexOf("\n");
		if (i < 0) return;
		const req = JSON.parse(buf.slice(0, i)) as Req;
		requests.push(req);
		const end = (v: unknown) => conn.end(`${JSON.stringify(v)}\n`);
		switch (req.method) {
			case "login.list":
				end({
					type: "result",
					result: { origin: "https://example.com", logins: [{ id: "v1:i1", title: "Example", username: "alice" }] },
				});
				return;
			case "login.fill":
				if (fillError) {
					end({ type: "error", code: fillError, message: "detail from orbd" });
					return;
				}
				end({
					type: "result",
					result: req.params.field === "otp" ? { origin: "https://example.com", filled: ["otp"] } : { origin: "https://example.com", filled: ["username", "password"] },
				});
				return;
			default:
				end({ type: "result", result: {} });
		}
	});
});
const listening = Promise.withResolvers<void>();
server.listen(sock, listening.resolve);
await listening.promise;

process.env.ORYN_ARTIFACT_SOCK = sock;
process.env.ORYN_THREAD_ID = "T-login";
process.env.HOME = dir;
delete process.env.ORYN_RUNNER;
delete process.env.ORYN_SSH;

// 假的 zod：任意属性访问与调用都返回自己，足够让工具定义构造出来。
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
type Handler = (event: unknown, ctx?: unknown) => unknown;
type Tool = {
	name: string;
	loadMode?: string;
	execute: (
		id: string,
		params: unknown,
		signal: AbortSignal | undefined,
	) => Promise<{ content: { text: string }[]; isError?: boolean; details?: Record<string, unknown> }>;
};
const handlers = new Map<string, Handler[]>();
const tools = new Map<string, Tool>();
const pi = {
	zod,
	on(event: string, handler: Handler) {
		handlers.set(event, [...(handlers.get(event) ?? []), handler]);
	},
	registerTool(t: Tool) {
		tools.set(t.name, t);
	},
	getAllTools: () => [],
	getActiveTools: () => [],
	setActiveTools: async () => {},
};

// 扩展路径由命令行给出，只能动态加载；先设好上面的环境变量再加载。
const mod = (await import(resolve(extPath))) as { default: (pi: unknown) => void };
mod.default(pi);

const tool = tools.get("browser_login") ?? fail("没有注册 browser_login");
if (tool.loadMode !== "essential") fail(`browser_login 的 loadMode 是 ${tool.loadMode}`);

// list：带 threadId 与 url，文本列出 id、标题、用户名
const list = await tool.execute("tc-1", { action: "list", url: "https://example.com/login" }, undefined);
const listReq = requests.at(-1) ?? fail("list 没有发请求");
if (listReq.method !== "login.list" || listReq.params.threadId !== "T-login" || listReq.params.url !== "https://example.com/login") {
	fail(`list 请求不对：${JSON.stringify(listReq)}`);
}
for (const s of ["v1:i1", "Example", "alice", "https://example.com"]) {
	if (!list.content[0].text.includes(s)) fail(`list 文本缺少 ${s}：${list.content[0].text}`);
}
if (list.isError) fail("list 不应是错误");

// fill / otp：field 分别为 login / otp，不提交表单的提示
const fill = await tool.execute("tc-2", { action: "fill", id: "v1:i1" }, undefined);
const fillReq = requests.at(-1)!;
if (fillReq.method !== "login.fill" || fillReq.params.field !== "login" || fillReq.params.id !== "v1:i1" || fillReq.params.threadId !== "T-login") {
	fail(`fill 请求不对：${JSON.stringify(fillReq)}`);
}
if (!fill.content[0].text.includes("Filled the username and password") || !fill.content[0].text.includes("Nothing was submitted")) {
	fail(`fill 文本不对：${fill.content[0].text}`);
}
const otp = await tool.execute("tc-3", { action: "otp", id: "v1:i1" }, undefined);
if (requests.at(-1)!.params.field !== "otp") fail(`otp 请求不对：${JSON.stringify(requests.at(-1))}`);
if (!otp.content[0].text.includes("one-time code")) fail(`otp 文本不对：${otp.content[0].text}`);

// 缺 id：不发请求
const n = requests.length;
const noID = await tool.execute("tc-4", { action: "fill" }, undefined);
if (noID.isError !== true || requests.length !== n) fail("缺 id 时应直接报错、不发请求");

// 错误码翻成说明
fillError = "not_configured";
const notCfg = await tool.execute("tc-5", { action: "fill", id: "v1:i1" }, undefined);
if (notCfg.isError !== true || !notCfg.content[0].text.includes("desktop_ask_user") || notCfg.details?.error === undefined) {
	fail(`not_configured 结果不对：${JSON.stringify(notCfg)}`);
}
fillError = "ambiguous_page";
const amb = await tool.execute("tc-6", { action: "fill", id: "v1:i1" }, undefined);
if (!amb.content[0].text.includes("url") || !amb.content[0].text.includes("detail from orbd")) fail(`ambiguous_page 结果不对：${amb.content[0].text}`);
fillError = "weird_code";
const weird = await tool.execute("tc-7", { action: "fill", id: "v1:i1" }, undefined);
if (weird.content[0].text !== "weird_code: detail from orbd") fail(`未知错误码应原样报：${weird.content[0].text}`);

// 系统提示：桌面指引里有 browser_login 的用法
const before = handlers.get("before_agent_start") ?? fail("没有注册 before_agent_start");
let prompt = "";
for (const h of before) {
	const r = (await h({ systemPrompt: [] }, { agent: { kind: "main" }, sessionManager: { getBranch: () => [] } })) as { systemPrompt?: string[] };
	prompt += (r.systemPrompt ?? []).join("\n");
}
if (!prompt.includes("browser_login list") || !prompt.includes("browser_login otp")) fail("桌面指引里缺少 browser_login 的用法");

server.close();
rmSync(dir, { recursive: true, force: true });
console.log("OK");
process.exit(0);
