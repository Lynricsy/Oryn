// 真 omp 上的项目规矩：假模型端 + 假 orbd.sock + 隔离 HOME，逐个核对模型真正收到的请求。
// 用法：bun testdata/rules_real.ts <omp> <oryn-orb.ts>（由 rules_real_test.go 调用）。
// 每个请求都要满足：这时该照做的规矩全在、没有重复、没有已经不算数的。压缩之后的第一个请求也一样。
// 另核对：系统提示词从头到尾不变；补规矩不会多出请求；没有规矩时，请求和不带这个功能的扩展逐字节一样。成功时最后一行是 OK。
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [omp = "", ext = ""] = process.argv.slice(2);
type Rule = { id: string; rev: number; text: string; topic: string };
type Msg = { role: string; content: unknown; tool_calls?: unknown };
type Body = { messages: Msg[]; tools?: { function?: { name: string } }[]; stream?: boolean };

const root = mkdtempSync(join(tmpdir(), "oryn-rules-"));
process.on("exit", () => rmSync(root, { recursive: true, force: true }));
const fail = (msg: string): never => {
	console.error(msg);
	process.exit(1);
};
const text = (c: unknown): string => (typeof c === "string" ? c : ((c ?? []) as { text?: string }[]).map((p) => p.text ?? "").join(""));

// ---- 假 orbd.sock：rules.get 给出 rules；offline 时报错 ----
let rules: Rule[] = [];
let offline = false;
const R = (id: string, body = id, topic = ""): Rule => ({ id, rev: 1, text: `规矩${body}。`, topic });
const line = (r: Rule) => (r.topic ? `${r.topic}：${r.text}` : r.text);
const sock = join(root, "orbd.sock");
createServer((c) => {
	let buf = "";
	c.on("error", () => {});
	c.on("data", (d) => {
		buf += d;
		const i = buf.indexOf("\n");
		if (i < 0) return;
		const req = JSON.parse(buf.slice(0, i)) as { method: string };
		const res = req.method !== "rules.get" ? { type: "result", result: { text: "" } } : offline ? { type: "error", code: "offline", message: "offline" } : { type: "result", result: { rules } };
		c.end(`${JSON.stringify(res)}\n`);
	});
}).listen(sock);

// ---- 假模型端 ----
type Seen = { step: string; main: boolean; sub: boolean; sys: string; missing: string[]; extra: string[]; dup: string[]; last: string; body: string };
let step = "";
let want: (body: string) => string[] = () => rules.map(line);
const seen: Seen[] = [];
let n = 0;
let failNext = false;
// 按说明的正文算出模型读完这次请求后知道的规矩
function known(ms: Msg[]): { now: Set<string>; dup: string[] } {
	const now = new Set<string>();
	const dup: string[] = [];
	for (const m of ms) {
		const t = text(m.content);
		const i = t.indexOf("[Oryn] 主人");
		if (m.role !== "user" || i < 0) continue;
		let gone = false;
		for (const l of t.slice(i).split("\n")) {
			if (!l.startsWith("- ")) {
				if (l.endsWith("：")) gone = l.startsWith("不再算数");
				continue;
			}
			const chg = l.match(/^- 原来是「(.*)」，现在是「(.*)」$/);
			if (chg) {
				now.delete(chg[1] ?? "");
				now.add(chg[2] ?? "");
			} else if (gone) {
				now.delete(l.slice(2)); // 压缩后可能只剩「不再算数」这半句，照样对
			} else {
				if (now.has(l.slice(2))) dup.push(l);
				now.add(l.slice(2));
			}
		}
	}
	return { now, dup };
}
const llm = Bun.serve({
	port: 0,
	hostname: "127.0.0.1",
	idleTimeout: 0,
	async fetch(req) {
		if (!new URL(req.url).pathname.endsWith("/chat/completions")) return Response.json({ data: [{ id: "m1" }] });
		const raw = await req.text();
		const b = JSON.parse(raw) as Body;
		const id = `r${++n}`;
		const sys = b.messages.filter((m) => m.role === "system" || m.role === "developer").map((m) => text(m.content)).join("\n");
		const rest = b.messages.filter((m) => m.role !== "system" && m.role !== "developer");
		const main = (b.tools ?? []).length > 0;
		const from = rest.findLastIndex((m) => m.role === "user" && !text(m.content).includes("[Oryn] 主人"));
		const last = from < 0 ? "" : text(rest[from]?.content);
		const k = known(rest);
		const w = want(raw);
		const sub = last.includes("SUBJOB");
		seen.push({ step, main, sub, sys, missing: w.filter((x) => !k.now.has(x)), extra: [...k.now].filter((x) => !w.includes(x)), dup: k.dup, last, body: raw });
		if (main && failNext) {
			failNext = false;
			return Response.json({ error: { message: "bad request", type: "invalid_request_error" } }, { status: 400 });
		}
		const fresh = !rest.slice(from + 1).some((m) => m.role === "assistant" || m.role === "tool");
		const call = (name: string, args: unknown) => ({ tool_calls: [{ index: 0, id: `c${n}`, type: "function", function: { name, arguments: JSON.stringify(args) } }] });
		let msg: Record<string, unknown> = { content: main ? "好" : "之前的工作做完了。" };
		if (main && fresh && sub) msg = call("yield", { result: { data: "ok" } });
		else if (main && fresh && last.includes("SPAWN")) msg = call("task", { context: "c", i: "x", tasks: [{ name: `Kid${n}`, task: "SUBJOB 回一句 ok", solutionSpace: "one fix" }] });
		else if (main && fresh && last.includes("SLOW")) msg = call("bash", { command: "sleep 3; echo done", i: "x" });
		const reason = msg.tool_calls ? "tool_calls" : "stop";
		const size = last.includes("BIG") ? 95_000 : 500;
		const usage = { prompt_tokens: size, completion_tokens: 5, total_tokens: size + 5 };
		const head = { id, model: "m1" };
		if (!b.stream) return Response.json({ ...head, object: "chat.completion", choices: [{ index: 0, message: { role: "assistant", ...msg }, finish_reason: reason }], usage });
		const ev = (delta: unknown, finish: string | null, u?: unknown) => `data: ${JSON.stringify({ ...head, object: "chat.completion.chunk", choices: [{ index: 0, delta, finish_reason: finish }], usage: u })}\n\n`;
		return new Response(`${ev({ role: "assistant" }, null)}${ev(msg, null)}${ev({}, reason, usage)}data: [DONE]\n\n`, { headers: { "content-type": "text/event-stream" } });
	},
});

// ---- omp ----
function home(name: string): { dir: string; work: string; env: Record<string, string> } {
	const dir = join(root, name);
	const work = join(dir, "work");
	const agent = join(dir, ".omp/agent");
	mkdirSync(work, { recursive: true });
	mkdirSync(agent, { recursive: true });
	writeFileSync(
		join(agent, "models.yml"),
		`providers:\n  fake:\n    baseUrl: http://127.0.0.1:${llm.port}/v1\n    apiKey: x\n    api: openai-completions\n    models:\n      - { id: m1, name: m1, reasoning: false, input: [text], contextWindow: 100000, maxTokens: 4000, cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 } }\n`,
	);
	writeFileSync(join(agent, "config.yml"), "modelRoles: { default: fake/m1, smol: fake/m1, slow: fake/m1, tiny: fake/m1 }\nmemory: { backend: off }\nadvisor: { enabled: false }\n");
	return {
		dir,
		work,
		env: {
			PATH: process.env.PATH ?? "",
			HOME: dir,
			TERM: "dumb",
			PI_NOTIFICATIONS: "off",
			ORYN_ARTIFACT_SOCK: sock,
			ORYN_THREAD_ID: "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab",
			...(process.env.PI_NATIVES_DIR ? { PI_NATIVES_DIR: process.env.PI_NATIVES_DIR } : {}),
		},
	};
}
class Omp {
	p;
	#id = 0;
	#waits = new Map<string, (x: Record<string, unknown>) => void>();
	#ends: (() => void)[] = [];
	constructor(h: ReturnType<typeof home>, file: string, extra: string[] = []) {
		this.p = Bun.spawn([omp, "--mode", "rpc", "--cwd", h.work, "--session-dir", join(h.dir, "sess"), "-e", file, "--model", "fake/m1", ...extra], {
			env: h.env,
			cwd: h.work,
			stdin: "pipe",
			stdout: "pipe",
			stderr: Bun.file(join(h.dir, "stderr.txt")),
		});
		void this.#read();
	}
	async #read() {
		let buf = "";
		const dec = new TextDecoder();
		for await (const c of this.p.stdout as unknown as AsyncIterable<Uint8Array>) {
			buf += dec.decode(c, { stream: true });
			for (let i = buf.indexOf("\n"); i >= 0; i = buf.indexOf("\n")) {
				const l = buf.slice(0, i);
				buf = buf.slice(i + 1);
				if (!l.startsWith("{")) continue;
				const f = JSON.parse(l) as Record<string, unknown>;
				if (f.type === "response") this.#waits.get(String(f.id))?.(f);
				if (f.type === "agent_end") for (const w of this.#ends.splice(0)) w();
			}
		}
	}
	cmd(type: string, args: Record<string, unknown> = {}): Promise<Record<string, unknown>> {
		const id = `q${++this.#id}`;
		const { promise, resolve } = Promise.withResolvers<Record<string, unknown>>();
		this.#waits.set(id, resolve);
		setTimeout(() => fail(`${step}：${type} 没有应答`), 60_000).unref();
		this.p.stdin.write(`${JSON.stringify({ id, type, ...args })}\n`);
		this.p.stdin.flush();
		return promise;
	}
	end(): Promise<void> {
		const { promise, resolve } = Promise.withResolvers<void>();
		const s = step;
		const t = setTimeout(() => fail(`${s}：这一轮没有结束`), 60_000);
		this.#ends.push(() => {
			clearTimeout(t);
			resolve();
		});
		return promise;
	}
	async say(message: string) {
		const end = this.end();
		const r = await this.cmd("prompt", { message });
		if (!r.success) fail(`${step}：prompt 被拒 ${JSON.stringify(r)}`);
		await end;
		await Bun.sleep(400);
	}
	async state(): Promise<{ sessionId: string; sessionFile: string }> {
		return (await this.cmd("get_state")).data as { sessionId: string; sessionFile: string };
	}
	async kill(sig: NodeJS.Signals = "SIGTERM") {
		this.p.kill(sig);
		await this.p.exited;
	}
}
const mains = (s: string) => seen.filter((x) => x.step === s && x.main);
const go = (s: string) => {
	step = s;
	console.log(`-- ${s}`);
};
// 规矩在一轮中间改了：带着 mark 的那条消息送达之前，旧的仍然算数
const swap = (now: Rule[], mark: string) => {
	const old = rules.map(line);
	let on = false;
	rules = now;
	want = (body) => {
		on ||= body.includes(mark);
		return on ? rules.map(line) : old;
	};
};

const h = home("main");
const ship = R("ship", "发版先问我");
const ci = R("ci", "检查过了就合", "合并时");
const ui = R("ui", "不放说明文字", "改界面时");
rules = [ship, ci];
let o = new Omp(h, ext);

go("新线程");
await o.say("一");
go("没变");
await o.say("二");

go("插话");
let end = o.end();
await o.cmd("prompt", { message: "SLOW 三" });
await Bun.sleep(1200);
const ci2 = { ...ci, rev: 2, text: "规矩检查全过才合。" };
swap([ship, ci2, ui], "插一句");
await o.cmd("prompt", { message: "插一句", streamingBehavior: "steer" });
await end;
await Bun.sleep(400);

go("排队");
end = o.end();
await o.cmd("prompt", { message: "SLOW 四" });
await Bun.sleep(1200);
swap([ship, ui], "排一句");
await o.cmd("prompt", { message: "排一句", streamingBehavior: "followUp" });
await end;
await Bun.sleep(1500);

go("空闲时压缩");
await o.cmd("compact");
await o.say("五");

go("一轮中间自动压缩");
await o.say("SLOW BIG 六");
await Bun.sleep(2500);
go("自动压缩之后");
await o.say("七");

go("压缩撞上插话");
end = o.end();
await o.cmd("prompt", { message: "SLOW BIG 八" });
await Bun.sleep(1200);
swap([ship, { ...ui, text: "规矩只放提示气泡。" }, R("new", "先看真图")], "撞一句");
await o.cmd("prompt", { message: "撞一句", streamingBehavior: "steer" });
await end;
await Bun.sleep(2500);

go("进程重启后恢复");
let st = await o.state();
await o.kill();
o = new Omp(h, ext, ["--resume", st.sessionId]);
await o.say("九");

go("停机时改了再恢复");
await o.kill();
rules = [...rules, R("late", "停机时加的")];
want = () => rules.map(line);
o = new Omp(h, ext, ["--resume", st.sessionId]);
await o.say("十");

go("控制面没回");
offline = true;
await o.say("十一");
offline = false;

go("崩溃后自动续跑");
await o.cmd("prompt", { message: "SLOW 十二" });
await Bun.sleep(1200);
await o.kill("SIGKILL");
rules = rules.filter((r) => r.id !== "late");
o = new Omp(h, ext, ["--resume", st.sessionId]);
await o.say("[Oryn auto-resume · automatic] The agent process crashed and was restarted; resuming the interrupted turn.");

go("出错后重试");
failNext = true;
await o.say("十三");
rules = [...rules, R("retry", "等重试时加的")];
end = o.end();
const re = await o.cmd("retry", { replayTools: false });
if (!(re.data as { retried?: boolean } | undefined)?.retried) fail("retry 没有起跑");
await end;
await Bun.sleep(400);
seen.splice(seen.findIndex((x) => x.step === step && x.main), 1); // 失败的那次请求在改规矩之前
go("重试之后");
await o.say("十四");

go("分叉");
const entries = readFileSync(st.sessionFile, "utf8").trim().split("\n").map((l) => JSON.parse(l) as { id: string; type: string; message?: Msg });
const at = entries.find((e) => e.type === "message" && e.message?.role === "user" && text(e.message.content).includes("十三"));
await o.cmd("branch", { entryId: at?.id });
await o.say("十五");

go("子 agent");
await o.say("SPAWN 十六");
await Bun.sleep(4000);
if (!seen.some((x) => x.step === step && x.main && x.sub)) fail("子 agent 没有跑起来");

go("清空上下文");
await o.cmd("clear_context");
await o.say("十七");
st = await o.state();
await o.kill();

let bad = 0;
const systems = new Set<string>();
for (const x of seen) {
	if (!x.main) continue;
	if (!x.sub) systems.add(x.sys);
	const probs = [...x.missing.map((m) => `缺 ${m}`), ...x.extra.map((m) => `多 ${m}`), ...x.dup.map((m) => `重 ${m}`)];
	console.log(`${probs.length ? "✗" : "✓"} ${x.step}：…${x.last.slice(-24).replace(/\n/g, " ")} ${probs.join("；")}`);
	bad += probs.length;
}
if (systems.size !== 1) {
	const all = [...systems];
	const where = all.map((v) => [...new Set(seen.filter((x) => x.main && !x.sub && x.sys === v).map((x) => x.step))].join("、"));
	fail(`系统提示词变了：${where.map((w, i) => `${w}（${all[i]?.length} 字，结尾 ${JSON.stringify(all[i]?.slice(-160))}）`).join("\n")}`);
}
if (bad) fail(`${bad} 处不对`);

// ---- 和不带这个功能的扩展对照 ----
const plain = join(root, "plain.ts");
const src = readFileSync(ext, "utf8");
if (src.split("registerRules(pi);").length !== 3) fail("扩展里接规矩的地方变了，改这里的对照");
writeFileSync(plain, src.replaceAll("registerRules(pi);", ""));

// 一轮中间、一轮结束之后都会自动压缩：补规矩不能因此多出一次请求
const counts: number[] = [];
rules = [ship, ui];
for (const file of [plain, ext]) {
	go(file === plain ? "压缩对照" : "压缩计数");
	const c = new Omp(home(file === plain ? "count-a" : "count-b"), file);
	await c.say("一");
	await c.say("SLOW BIG 二");
	await Bun.sleep(3000);
	await c.kill();
	counts.push(mains(step).length);
}
console.log(`自动压缩那一轮的请求数：不带 ${counts[0]}，带规矩 ${counts[1]}`);
if (counts[0] !== counts[1]) fail("补规矩多出了请求");

// 没有规矩：逐字节一样
rules = [];
const bodies: string[][] = [];
for (const file of [plain, ext]) {
	go(file === plain ? "对照" : "没有规矩");
	rmSync(join(root, "same"), { recursive: true, force: true }); // 两遍用同一个目录，路径才一样
	const c = new Omp(home("same"), file);
	await c.say("一");
	await c.say("SLOW 二");
	await c.cmd("compact");
	await c.say("三");
	await c.kill();
	bodies.push(seen.filter((x) => x.step === step).map((x) => x.body));
}
const [a = [], b = []] = bodies;
if (a.length !== b.length) fail(`请求数不同：${a.length} 与 ${b.length}`);
// 会话 id、耗时、Core 压缩时给每段起的随机编号每次都不同，换成固定的再比
const norm = (s: string) => s.replace(/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/g, "ID").replace(/took \d+(\.\d+)?m?s/g, "took").replace(/"c\d+"/g, '"c"').replace(/<cell id=\\"\w+\\"/g, "<cell");
for (const [i, x] of a.entries()) {
	const y = b[i] ?? "";
	if (norm(x) === norm(y)) continue;
	const k = [...norm(x)].findIndex((ch, j) => ch !== norm(y)[j]);
	fail(`第 ${i + 1} 个请求不同：\n${norm(x).slice(k - 80, k + 120)}\n----\n${norm(y).slice(k - 80, k + 120)}`);
}
console.log(`没有规矩：${a.length} 个请求逐字节一样`);
console.log("OK");
process.exit(0);
