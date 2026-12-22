// 真 omp 上的 oryn_stop_turn：假模型端 + 隔离 HOME，经 RPC 走控制面（threads/stopturn.go）用的那几条命令。
// 用法：bun testdata/stop_turn_real.ts <omp> <oryn-orb.ts>（由 stopturn_real_test.go 调用，它先核对 omp 是钉住的版本）。
// 断言：① 核对后换了回合，不误停新回合；② 中止后排队的消息依次执行；③ 中止记录写进会话文件，但不进模型上下文，
// 重启后重新打开会话也不进。成功时最后一行是 OK，失败非零退出。
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const [omp = "", ext = ""] = process.argv.slice(2);
const REASON = "STOP-REASON-MARK";
const home = mkdtempSync(join(tmpdir(), "stopturn-"));
const work = join(home, "w");
mkdirSync(work);
mkdirSync(join(home, ".omp/agent"), { recursive: true });

type Frame = Record<string, any>;
let child: Bun.Subprocess<"pipe", "pipe", "pipe"> | undefined;
let frames: Frame[] = [];

function fail(msg: string): never {
	console.error(msg);
	console.error(frames.slice(-15).map((f) => JSON.stringify(f).slice(0, 300)).join("\n"));
	child?.kill();
	process.exit(1);
}
function check(ok: boolean, msg: string): void {
	if (!ok) fail(msg);
}

// 模型端：最后一条 user 消息里的 HOLD-<名字> 让回复停在半途，直到 release(名字)。
const bodies: string[] = [];
const gates = new Map<string, PromiseWithResolvers<void>>();
const gate = (name: string) => {
	const g = gates.get(name) ?? Promise.withResolvers<void>();
	gates.set(name, g);
	return g;
};
const llm = Bun.serve({
	port: 0,
	hostname: "127.0.0.1",
	idleTimeout: 0,
	async fetch(req) {
		if (!req.url.endsWith("/chat/completions")) return new Response("{}", { status: 404 });
		const raw = await req.text();
		bodies.push(raw);
		const last = JSON.stringify(JSON.parse(raw).messages.findLast((m: Frame) => m.role === "user")?.content ?? "");
		const hold = /HOLD-([a-z0-9]+)/.exec(last)?.[1];
		const enc = new TextEncoder();
		const chunk = (delta: Frame, finish: string | null = null) =>
			enc.encode(
				`data: ${JSON.stringify({ id: "c", object: "chat.completion.chunk", created: 0, model: "m", choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`,
			);
		const stream = new ReadableStream({
			async start(s) {
				try {
					s.enqueue(chunk({ role: "assistant", content: "partial " }));
					if (hold) await gate(hold).promise;
					s.enqueue(chunk({ content: "done" }, "stop"));
					s.enqueue(enc.encode("data: [DONE]\n\n"));
					s.close();
				} catch {
					// 回合被中止时 omp 会断开这条连接
				}
			},
		});
		return new Response(stream, { headers: { "content-type": "text/event-stream" } });
	},
});
writeFileSync(
	join(home, ".omp/agent/models.yml"),
	`providers:\n  fake:\n    baseUrl: http://127.0.0.1:${llm.port}/v1\n    apiKey: k\n    api: openai-completions\n    models: [{id: fake-model, name: Fake, contextWindow: 1000000, maxTokens: 1000}]\n`,
);

const sessions = join(home, "s");
let seq = 0;
// 中止后放行队列，与控制面（releaseQueueLocked）同一做法：从中止成功到下一个 agent_start，队列里有 follow-up 就提升第一条。
let queue: Frame = { steering: [], followUp: [] };
let releasing = false;
function onFrame(f: Frame): void {
	frames.push(f);
	if (f.type === "queue_update") queue = f;
	else if (f.type === "agent_start") releasing = false;
	else if (f.type === "response" && f.data?.result?.details?.outcome === "stopped") releasing = true;
	if (!releasing || queue.steering.length + queue.followUp.length === 0) return;
	releasing = false;
	if (queue.steering.length === 0) send({ type: "promote_queued_message", message: queue.followUp[0].text });
}
async function until<T>(what: string, f: () => T | undefined | false): Promise<T> {
	for (const end = Date.now() + 20_000; Date.now() < end; await Bun.sleep(1)) {
		const v = f();
		if (v) return v;
	}
	return fail(`等不到：${what}`);
}
function send(cmd: Frame): string {
	const id = `c${++seq}`;
	child!.stdin.write(`${JSON.stringify({ id, ...cmd })}\n`);
	child!.stdin.flush();
	return id;
}
async function ask(cmd: Frame): Promise<Frame> {
	const id = send(cmd);
	const r = await until(`${cmd.type} 的应答`, () => frames.find((f) => f.type === "response" && f.id === id));
	check(r.success, `${cmd.type} 失败：${JSON.stringify(r)}`);
	return r.data ?? {};
}
async function start(): Promise<void> {
	frames = [];
	child = Bun.spawn([omp, "--mode", "rpc-ui", "--cwd", work, "-e", ext, "--model", "fake/fake-model"], {
		cwd: work,
		env: { HOME: home, PATH: process.env.PATH ?? "", PI_AUTO_QA: "0" },
		stdin: "pipe",
		stdout: "pipe",
		stderr: "pipe",
	});
	void (async (out) => {
		let buf = "";
		const dec = new TextDecoder();
		for await (const x of out) {
			buf += dec.decode(x, { stream: true });
			for (let i = buf.indexOf("\n"); i >= 0; i = buf.indexOf("\n")) {
				const line = buf.slice(0, i);
				buf = buf.slice(i + 1);
				if (line.trim()) onFrame(JSON.parse(line));
			}
		}
	})(child.stdout);
	await until("ready", () => frames.some((f) => f.type === "ready"));
	await ask({ type: "open_session", sessionDir: sessions, provider: "fake", modelId: "fake-model" });
}

const has = (f: Frame, text: string) => JSON.stringify(f.message?.content ?? "").includes(text);
/** 等正文含 text 的输入开始执行，返回它的回合标识（时间戳）。 */
const begun = async (text: string): Promise<number> =>
	(await until(`开始执行 ${text}`, () => frames.find((f) => f.type === "message_start" && f.message.role === "user" && has(f, text)))).message
		.timestamp;
/** 等 text 那条输入的回复开始流式输出。 */
const streaming = async (text: string): Promise<number> => {
	const turn = await begun(text);
	const at = frames.findIndex((f) => f.type === "message_start" && f.message.timestamp === turn);
	await until(`${text} 的回复`, () => frames.slice(at).some((f) => f.type === "message_update"));
	return turn;
};
/** text 那条输入的回复的 stopReason（等它结束）。 */
const outcomeOf = async (text: string): Promise<string> => {
	const turn = await begun(text);
	const at = frames.findIndex((f) => f.type === "message_start" && f.message.timestamp === turn);
	const end = await until(`${text} 的回复结束`, () => frames.slice(at).find((f) => f.type === "message_end" && f.message.role === "assistant"));
	return end.message.stopReason;
};
async function idle(): Promise<void> {
	for (const end = Date.now() + 20_000; Date.now() < end; await Bun.sleep(5)) {
		const s = await ask({ type: "get_state" });
		if (!s.isStreaming && s.isSettled !== false) return;
	}
	fail("没有静止");
}
async function stop(turn: number): Promise<string> {
	const r = await ask({ type: "oryn_tool_call", callId: `stop${seq}`, toolName: "oryn_stop_turn", arguments: { turn, space: "甲", reason: REASON } });
	return r.result?.details?.outcome ?? JSON.stringify(r);
}
const queued = (text: string) => until(`${text} 进队列`, () => JSON.stringify([queue.steering, queue.followUp]).includes(text));
const sessionLines = (): Frame[] => {
	const file = readdirSync(sessions).find((f) => f.endsWith(".jsonl")) ?? fail("没有会话文件");
	return readFileSync(join(sessions, file), "utf8").trim().split("\n").map((l) => JSON.parse(l));
};

await start();

// ① 核对时是「甲一」，中止到达时已经换成「甲二」：不停，甲二正常跑完
send({ type: "prompt", message: "HOLD-a1 甲一" });
const a1 = await streaming("甲一");
send({ type: "prompt", message: "HOLD-a2 甲二", streamingBehavior: "followUp" });
await queued("甲二");
gate("a1").resolve();
await streaming("甲二");
check((await stop(a1)) === "changed", "① 旧标识应回 changed");
await Bun.sleep(100);
check(!frames.some((f) => f.type === "message_end" && f.message.stopReason === "aborted"), "① 新回合被误停");
gate("a2").resolve();
check((await outcomeOf("甲二")) === "stop", "① 新回合没有正常跑完");
await idle();
check((await stop(a1)) === "idle", "① 结束后应回 idle");
check(!sessionLines().some((l) => l.customType === "oryn-coordinator-stop"), "① 没有中止就不该有记录");

// ① 的窄窗口：旧回合收尾的同时发中止，每次错开一点。停住的只能是旧回合，下一条无论如何都正常跑完一次。
// 其中一种时序要特别盯住：中止落在 Core 取走下一条、还没开始执行的时候，中止成功时队列是空的，那一条随后才退回来（returned）。
// 至少撞上 3 次才算测到。
const seen: Record<string, number> = {};
let returned = 0;
for (let i = 0; i < 12 || returned < 3; i++) {
	check(i < 200, `① 200 次里只撞上 ${returned} 次退回队列，这一项没有测到`);
	send({ type: "prompt", message: `HOLD-r${i}x 旧${i}。` });
	const old = await streaming(`旧${i}。`);
	send({ type: "prompt", message: `新${i}。`, streamingBehavior: "followUp" });
	await queued(`新${i}。`);
	gate(`r${i}x`).resolve();
	const delay = i % 12 === 11 ? 20 : (i % 12) / 2;
	if (delay) await Bun.sleep(delay);
	const from = frames.length;
	const got = await stop(old);
	seen[got] = (seen[got] ?? 0) + 1;
	check((await outcomeOf(`新${i}。`)) === "stop", `① 窄窗口第 ${i} 次（${got}）误停了新回合`);
	await idle();
	const at = frames.findIndex((f, n) => n >= from && f.data?.result?.details?.outcome === "stopped");
	const before = frames.slice(0, at).findLast((f) => f.type === "queue_update");
	const after = frames.slice(at).find((f) => f.type === "queue_update");
	if (at >= 0 && before?.followUp.length === 0 && after?.followUp.length > 0) returned++;
	const runs = sessionLines().filter((l) => l.type === "message" && l.message.role === "user" && has(l, `新${i}。`)).length;
	check(runs === 1, `① 窄窗口第 ${i} 次：新消息执行了 ${runs} 次`);
}

// ② 中止时排着两条：依次执行，都正常跑完
send({ type: "prompt", message: "HOLD-b 乙一" });
const b1 = await streaming("乙一");
for (const m of ["乙二", "乙三"]) {
	send({ type: "prompt", message: m, streamingBehavior: "followUp" });
	await queued(m);
}
const before = bodies.length;
check((await stop(b1)) === "stopped", "② 应中止成功");
check((await outcomeOf("乙一")) === "aborted", "② 当前回合没有被中止");
check((await outcomeOf("乙二")) === "stop" && (await outcomeOf("乙三")) === "stop", "② 排队的消息没有正常跑完");
check((await begun("乙二")) < (await begun("乙三")), "② 排队的消息顺序乱了");
await idle();

// ③ 记录在会话文件里；中止之后的每个请求都不带它，重启并重新打开会话之后也不带
const notice = sessionLines().find((l) => l.customType === "oryn-coordinator-stop");
check(notice?.display === true && JSON.stringify(notice).includes(REASON), "③ 会话文件里没有中止记录");
check(bodies.length > before, "③ 中止之后没有模型请求");
child!.kill();
await child!.exited;
await start();
const restarted = bodies.length;
send({ type: "prompt", message: "丙" });
check((await outcomeOf("丙")) === "stop", "③ 重启后不能继续");
check(bodies.slice(restarted).some((b) => b.includes("乙三")), "③ 重启后没有带上之前的对话，这一项没有验证到");
check(!bodies.some((b) => b.includes(REASON) || b.includes("oryn-coordinator-stop")), "③ 中止记录进了模型上下文");

child!.kill();
await child!.exited;
rmSync(home, { recursive: true, force: true });
console.log(`窄窗口结果：${JSON.stringify(seen)}，其中退回队列 ${returned} 次`);
console.log("OK");
process.exit(0);
