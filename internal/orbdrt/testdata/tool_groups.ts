// 按需加载的工具组的真跑检查：用 bun 直接加载 oryn-orb.ts，给它假的 pi（defaultInactive 的工具不进开局激活集）与假的 ctx
//（agent.kind、sessionManager.getBranch）。断言：artifact 的常用工具、设计与 GitHub 工具开局不激活，目录列出各组；load_tools
// 加载后进激活集、结果带组的用法（artifact 指引），再要一次照样给用法；不认识的组报错且不改激活集；已加载组的用法进系统提示词、
// 不再列在目录里；同一回合两次并发的 load_tools（不同组）两组都激活；恢复会话时按本分支所有成功的 load_tools 结果的并集补回
//（与结果在转录里的先后无关），切到没有加载记录的会话时去掉；角色白名单只放行列出的工具，
// 白名单不含 load_tools 时没有目录。
// 用法：bun testdata/tool_groups.ts <oryn-orb.ts 的路径>（由 toolgroups_test.go 调用）。成功打印 OK，失败非零退出。
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

const extPath = process.argv[2];
if (!extPath) fail("缺少扩展路径参数");

const dir = mkdtempSync(join(tmpdir(), "oryn-tool-groups-"));
process.env.HOME = dir;
for (const k of ["ORYN_RUNNER", "ORYN_SSH", "ORYN_ROLE_TOOLS", "ORYN_VIEW_TOOLS", "ORYN_LANGUAGE"]) {
	delete process.env[k];
}
process.env.ORYN_ARTIFACT_SOCK = join(dir, "none.sock");
process.env.ORYN_THREAD_ID = "T-groups";

type Result = { content: { type: string; text: string }[]; isError?: boolean; details?: Record<string, unknown> };
type Ctx = { agent: { kind: "main" | "sub" }; sessionManager: { getBranch: () => unknown[] } };
type Tool = {
	name: string;
	defaultInactive?: boolean;
	execute: (id: string, params: unknown, signal: undefined, onUpdate: undefined, ctx: Ctx) => Promise<Result>;
};
type Handler = (event: unknown, ctx: Ctx) => unknown;

// 假的 zod：任意属性访问与调用都返回自己，足够让工具定义构造出来。
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });

// 扩展路径由命令行给出，只能动态加载。
const mod = (await import(resolve(extPath))) as { default: (pi: unknown) => void };

function load() {
	const handlers = new Map<string, Handler[]>();
	const tools = new Map<string, Tool>();
	let active: string[] = [];
	mod.default({
		zod,
		on(event: string, handler: Handler) {
			handlers.set(event, [...(handlers.get(event) ?? []), handler]);
		},
		registerTool(t: Tool) {
			tools.set(t.name, t);
			if (!t.defaultInactive) active.push(t.name);
		},
		getAllTools: () => [...tools.keys(), "read", "bash"].map((name) => ({ name })),
		getActiveTools: () => [...active],
		// 像 Core 一样异步应用整张表：让出一次事件循环，并发的调用在这期间读到的是旧表
		setActiveTools: async (names: string[]) => {
			await Bun.sleep(5);
			active = [...names];
		},
	});
	const emit = async (event: string, ctx: Ctx, payload: unknown = { type: event, systemPrompt: [] }) => {
		const out: unknown[] = [];
		for (const h of handlers.get(event) ?? []) out.push(await h(payload, ctx));
		return out;
	};
	const prompt = async (ctx: Ctx) =>
		((await emit("before_agent_start", ctx)) as { systemPrompt?: string[] }[]).map((r) => (r.systemPrompt ?? []).join("\n")).join("\n");
	const loadGroups = (ctx: Ctx, groups: string[]) =>
		(tools.get("load_tools") ?? fail("没有注册 load_tools")).execute("lt", { groups }, undefined, undefined, ctx);
	return { tools, emit, prompt, loadGroups, active: () => active };
}

const ctxWith = (branch: unknown[] = [], kind: "main" | "sub" = "main"): Ctx => ({ agent: { kind }, sessionManager: { getBranch: () => branch } });
const loadResult = (loaded: string[], isError = false) => ({
	type: "message",
	message: { role: "toolResult", toolName: "load_tools", isError, details: { loaded } },
});

const ARTIFACTS = ["create_artifact", "read_artifact", "update_artifact", "read_artifact_guide"];
const DESIGN = ["design_open", "design_check", "design_directions", "design_direction", "design_notes", "design_resolve_note"];
const GITHUB = ["github_classify_issue", "github_task_state", "github_autoclose", "github_release_status", "github_abort_task", "github_prepare"];
const ARTIFACT_GUIDE_HEAD = "Artifacts：要给用户看的成品";
const has = (names: string[], want: string[]) => want.every((n) => names.includes(n));
const none = (names: string[], want: string[]) => want.every((n) => !names.includes(n));

// ---- 开局：组里的工具都不激活，目录列出 artifacts / design / github，没有 artifact 指引 ----
const p = load();
const main = ctxWith();
await p.emit("session_start", main);
for (const n of [...ARTIFACTS, ...DESIGN, ...GITHUB]) {
	if (!p.tools.get(n)?.defaultInactive) fail(`${n} 应注册为 defaultInactive`);
}
if (!none(p.active(), [...ARTIFACTS, ...DESIGN, ...GITHUB])) fail(`开局激活集不应有组里的工具：${p.active().join(",")}`);
if (!p.active().includes("load_tools") || !p.active().includes("list_artifacts")) fail("load_tools 与挂成命令的 artifact 工具应激活");
{
	const before = await p.prompt(main);
	for (const entry of ["- artifacts（create_artifact、", "- design（design_open、", "- github（github_classify_issue、", "load_tools"]) {
		if (!before.includes(entry)) fail(`目录里应有 ${entry}`);
	}
	if (before.includes(ARTIFACT_GUIDE_HEAD)) fail("加载之前不应追加 artifact 指引");
}

// ---- 不认识的组：报错、不改激活集 ----
{
	const was = p.active().join(",");
	const r = await p.loadGroups(main, ["artifacts", "bogus"]);
	if (!r.isError || !r.content[0]?.text.includes("bogus")) fail(`不认识的组应报错：${r.content[0]?.text}`);
	if (p.active().join(",") !== was) fail("报错时不应改激活集");
}

// ---- 加载 artifacts：进激活集、结果带指引；再要一次照样给指引 ----
{
	const r = await p.loadGroups(main, ["artifacts"]);
	if (r.isError || !r.content[0]?.text.startsWith("## artifacts\n已加载：create_artifact、")) fail(`加载结果：${r.content[0]?.text}`);
	if (!r.content[0].text.includes(ARTIFACT_GUIDE_HEAD)) fail("加载结果应带 artifact 指引");
	if (!has(p.active(), ARTIFACTS)) fail("加载后 artifact 工具应激活");
	if (JSON.stringify(r.details?.loaded) !== JSON.stringify(["artifacts"])) fail(`details.loaded 是 ${JSON.stringify(r.details?.loaded)}`);
	const again = await p.loadGroups(main, ["artifacts", "github"]);
	const text = again.content[0]?.text ?? "";
	if (!text.includes("## artifacts\n之前已加载：") || !text.includes(ARTIFACT_GUIDE_HEAD)) fail(`再要一次应照样给用法：${text}`);
	if (!text.includes("## github\n已加载：") || !has(p.active(), GITHUB)) fail("同一次调用里新加载的组应激活");
	if (JSON.stringify(again.details?.loaded) !== JSON.stringify(["artifacts", "github"])) fail(`details.loaded 是 ${JSON.stringify(again.details?.loaded)}`);
	const after = await p.prompt(main);
	if (!after.includes(ARTIFACT_GUIDE_HEAD)) fail("加载之后系统提示词应带 artifact 指引");
	if (after.includes("- artifacts（") || after.includes("- github（")) fail("已加载的组不应再列在目录里");
	if (!after.includes("- design（")) fail("没加载的组仍在目录里");
}

// ---- 同一回合里两次独立、并发的 load_tools（不同组）：两组都在激活集里，后完成的结果记下两组，按它恢复也两组都在 ----
{
	const c = load();
	await c.emit("session_start", main);
	const [a, b] = await Promise.all([c.loadGroups(main, ["artifacts"]), c.loadGroups(main, ["design"])]);
	if (a.isError || b.isError) fail("并发加载不应报错");
	if (!has(c.active(), [...ARTIFACTS, ...DESIGN])) fail(`并发加载后两组都应激活：${c.active().join(",")}`);
	if (JSON.stringify(b.details?.loaded) !== JSON.stringify(["artifacts", "design"])) fail(`后完成的结果应记下两组：${JSON.stringify(b.details?.loaded)}`);
	const entry = (details: unknown) => ({ type: "message", message: { role: "toolResult", toolName: "load_tools", isError: false, details } });
	// 转录里结果的先后不一定是应用的先后：两种顺序都要两组都在
	for (const order of [[a, b], [b, a]]) {
		const r = load();
		await r.emit("session_start", ctxWith(order.map((x) => entry(x.details))));
		if (!has(r.active(), [...ARTIFACTS, ...DESIGN])) fail(`按并发加载的结果恢复后两组都应在：${r.active().join(",")}`);
	}
	const only = load();
	await only.emit("session_start", ctxWith([entry({ loaded: ["design"] }), entry({ loaded: ["artifacts"] })]));
	if (!has(only.active(), [...ARTIFACTS, ...DESIGN])) fail("先应用的结果排在后面时也应取并集");
}

// ---- 恢复会话：按本分支成功的 load_tools 结果补回（失败的不算）；切到没有加载记录的会话时去掉 ----
{
	const q = load();
	const branch = [loadResult(["artifacts", "design"]), { type: "message", message: { role: "user" } }, loadResult(["github"], true)];
	await q.emit("session_start", ctxWith(branch));
	if (!has(q.active(), [...ARTIFACTS, ...DESIGN])) fail(`恢复后应补回 artifacts 与 design：${q.active().join(",")}`);
	if (!none(q.active(), GITHUB)) fail("失败的 load_tools 不算");
	await q.emit("session_switch", ctxWith([]));
	if (!none(q.active(), [...ARTIFACTS, ...DESIGN])) fail(`切到没有加载记录的会话后应去掉：${q.active().join(",")}`);
	if (!q.active().includes("load_tools")) fail("切换后 load_tools 仍在");
}

// ---- 角色白名单：只放行列出的组内工具；列出的直接激活；不含 load_tools 时没有目录 ----
process.env.ORYN_ROLE_TOOLS = JSON.stringify(["read", "load_tools", "create_artifact", "read_artifact"]);
{
	const r = load();
	await r.emit("session_start", main);
	if (r.active().toSorted().join(",") !== "create_artifact,load_tools,read,read_artifact") fail(`白名单激活集是 ${r.active().join(",")}`);
	const prompt = await r.prompt(main);
	if (!prompt.includes(ARTIFACT_GUIDE_HEAD)) fail("白名单直接列出的组算已加载，应带用法");
	if (prompt.includes("- github（") || prompt.includes("- design（")) fail("白名单不放行的组不应列在目录里");
	if (!(await r.loadGroups(main, ["github"])).isError) fail("白名单不放行的组应加载不了");
}
process.env.ORYN_ROLE_TOOLS = JSON.stringify(["read", "create_artifact"]);
{
	const r = load();
	await r.emit("session_start", main);
	if ((await r.prompt(main)).includes("按需加载的工具组")) fail("白名单不含 load_tools 时不应有目录");
}
delete process.env.ORYN_ROLE_TOOLS;

// ---- 没有 ORYN_ARTIFACT_SOCK 也没有视图契约：不注册 load_tools、没有目录 ----
delete process.env.ORYN_ARTIFACT_SOCK;
{
	const r = load();
	if (r.tools.has("load_tools")) fail("没有可加载的组时不应注册 load_tools");
	if ((await r.prompt(main)).includes("按需加载的工具组")) fail("没有可加载的组时不应有目录");
}

rmSync(dir, { recursive: true, force: true });
console.log("OK");
process.exit(0);
