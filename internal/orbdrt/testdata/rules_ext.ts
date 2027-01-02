// 加载实际扩展，不用 omp：按 Core 的顺序触发钩子，核对每种起跑方式下模型收到的规矩。CI 里也跑。
// 用法：bun testdata/rules_ext.ts <oryn-orb.ts>（由 rules_test.go 调用）。成功时最后一行是 OK。
import { mkdtempSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [ext = ""] = process.argv.slice(2);
const root = mkdtempSync(join(tmpdir(), "oryn-rules-ext-"));
process.on("exit", () => rmSync(root, { recursive: true, force: true }));
const sock = join(root, "s.sock");
type Rule = { id: string; rev: number; text: string; topic: string };
let rules: Rule[] | "offline" = [];
let asked = 0;
createServer((c) => {
	c.on("data", (d) => {
		if (!String(d).includes("rules.get")) return c.end('{"type":"result","result":{"text":""}}\n');
		asked++;
		c.end(rules === "offline" ? '{"type":"error","code":"offline","message":"offline"}\n' : `${JSON.stringify({ type: "result", result: { rules } })}\n`);
	});
}).listen(sock);
process.env.ORYN_ARTIFACT_SOCK = sock;
process.env.ORYN_THREAD_ID = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab";
console.error = () => {};

type Msg = { role: string; timestamp: number; content: string; customType?: string; details?: unknown };
type Entry = Msg & { id: string; type: string; message?: { role: string; content: unknown } };
type Handler = (event: unknown, ctx: unknown) => unknown;
const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
const mod = (await import(ext)) as { default(pi: unknown): void };

// 一个 omp 进程：live 是它内存里的消息，branch 是会话文件。重启就是拿同一个 branch 新开一个
class Agent {
	live: Msg[] = [];
	on = new Map<string, Handler[]>();
	constructor(readonly branch: Entry[]) {
		this.live = branch.map((e) => ({ ...e }));
		mod.default({
			zod,
			registerTool() {},
			getActiveTools: () => [],
			getAllTools: () => [],
			on: (t: string, h: Handler) => this.on.set(t, [...(this.on.get(t) ?? []), h]),
		});
	}
	#ctx = {
		agent: { kind: "main" },
		sessionManager: {
			getBranch: () => this.branch,
			appendCustomMessageEntry: (customType: string, content: string, _d: boolean, details: unknown, _a: string, timestamp: number) =>
				this.branch.push({ id: `e${clock++}`, type: "custom_message", role: "custom", customType, content, details, timestamp }),
		},
	};
	// 送一条消息；reject 为真时它在起跑之前被拒，什么都不落
	async prompt(text: string, reject = false) {
		if (reject) return [];
		const extra: Msg[] = [];
		for (const h of this.on.get("before_agent_start") ?? []) {
			const r = (await h({ reason: "prompt", prompt: text, systemPrompt: [] }, this.#ctx)) as { message?: Msg } | undefined;
			if (r?.message) extra.push({ ...r.message, role: "custom", timestamp: clock++ });
		}
		for (const m of [{ role: "user", content: text, timestamp: clock++ }, ...extra]) {
			this.live.push(m);
			this.branch.push(
				m.role === "user"
					? { ...m, id: `e${clock++}`, type: "message", message: { role: "user", content: [{ type: "text", text: m.content }] } }
					: { ...m, id: `e${clock++}`, type: "custom_message" },
			);
		}
		return this.run();
	}
	// 起跑一轮，返回模型收到的消息。retry 与额度恢复后接着做直接从这里起
	async run() {
		for (const h of this.on.get("agent_start") ?? []) await h({}, this.#ctx);
		return this.request();
	}
	async request() {
		let messages = structuredClone(this.live);
		for (const h of this.on.get("context") ?? []) messages = ((await h({ messages }, this.#ctx)) as { messages?: Msg[] } | undefined)?.messages ?? messages;
		return messages;
	}
	compact(keep: number) {
		const kept = this.live.slice(this.live.length - keep);
		this.live = [{ role: "compactionSummary", content: "摘要", timestamp: clock++ }, ...kept];
	}
}
let clock = 1;
let bad = 0;
const R = (id: string, text = id, topic = ""): Rule => ({ id, rev: 1, text, topic });
const notices = (ms: Msg[]) => ms.filter((m) => m.customType === "oryn-rules").map((m) => m.content);
function expect(name: string, ms: Msg[], want: RegExp[], count = want.length) {
	const got = notices(ms);
	const ok = got.length === count && want.every((w, i) => w.test(got[got.length - want.length + i] ?? ""));
	console.log(`${ok ? "✓" : "✗"} ${name}`);
	if (!ok) {
		bad++;
		console.log(got.join("\n====\n") || "（没有）");
	}
}

// 没有规矩：不加消息，也不让 Core 每次请求都复制一遍消息
let a = new Agent([]);
expect("没有规矩", await a.prompt("一"), []);
if (a.on.has("context")) bad++, console.log("✗ 没有规矩却注册了 context");

rules = [R("ship", "发版先问我"), R("ci", "全过才合", "合并时")];
expect("存档坏了，受理前被拒", await a.prompt("二", true), []);
expect("下一次真正送出去，照常带上", await a.prompt("二"), [/和他亲口说的一样算数[\s\S]*- 发版先问我\n- 合并时：全过才合$/]);
expect("没变不再说", await a.prompt("三"), [/./]);

rules = [R("ship", "发版、部署先问我")];
expect("改了和停了", await a.prompt("四"), [/改了的，按新的做：\n- 原来是「发版先问我」，现在是「发版、部署先问我」\n\n不再算数的，不用再照做：\n- 合并时：全过才合$/], 2);

a = new Agent(a.branch);
expect("崩溃后自动续跑", await a.prompt("[Oryn auto-resume · automatic] resuming the interrupted turn."), [/./, /./]);
rules = [...rules, R("late", "停机时加的")];
a = new Agent(a.branch);
expect("到点自己接着做（发消息）", await a.prompt("[Oryn] 额度恢复了，接着做。"), [/从现在起：\n\n新加的：\n- 停机时加的$/], 3);

rules = [...rules, R("retry", "等重试时加的")];
expect("重试，没有新消息", await a.run(), [/新加的：\n- 等重试时加的$/], 4);
expect("同一轮的下一个请求", await a.request(), [/- 等重试时加的$/], 4);
a = new Agent(a.branch);
expect("重试之后重启", await a.prompt("五"), [/- 等重试时加的$/], 4);
expect("再重试，没变", await a.run(), [/- 等重试时加的$/], 4);

a.compact(1);
expect("一轮中间压缩，下一个请求就补齐", await a.request(), [/再列一遍：\n- 发版、部署先问我\n- 停机时加的\n- 等重试时加的$/]);
expect("补过不再补", await a.request(), [/再列一遍/]);
expect("压缩之后的消息", await a.prompt("六"), [/再列一遍/]);

rules = "offline";
expect("取不到，用说过的", await a.prompt("七"), [/再列一遍/]);
const fresh = new Agent([]);
expect("从没取到过，照常送", await fresh.prompt("一"), []);
rules = [];
expect("全撤了", await a.prompt("八"), [/不再算数的，不用再照做：\n- 发版、部署先问我\n- 停机时加的\n- 等重试时加的$/], 2);
if (asked === 0) bad++;
if (bad) process.exit(1);
console.log("OK");
process.exit(0);
