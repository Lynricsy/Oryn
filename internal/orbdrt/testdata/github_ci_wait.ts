// github_ci_wait / github_ci_ack 的真跑检查：用 bun 直接加载 oryn-orb.ts，给它一个假的 pi 和一个说 orbd.sock 协议的假服务端
//（github.call 按用例脚本回 github_ci_status 的结果）。断言：两个工具开局激活（不在按需加载的组里）；循环以上次的 version
// 长轮询、钉住第一次解析出的 PR，每轮用 onUpdate 推进度；没有排队或运行中的检查与 Actions 运行时隔 CI_SETTLE_MS 以
// final 再查一次，仍结束才 done；
// 头提交变化、PR 合并时以 closed 结束且不再 final；超时（timeout）、中止（aborted）与控制面错误（isError）各自结束。
// 等待中来了新消息（steeringSignal，或带 detachSignal 的中断）时转入后台任务：工具立即返回带 details.async 的快照，
// 等待在任务里继续，结果作为任务结果交付；取消任务停下等待；不带 detach 的中断照旧 aborted；任务数已满时留在前台。
// 用法：bun testdata/github_ci_wait.ts <oryn-orb.ts 的路径>（由 githubciwait_test.go 调用）。成功打印 OK，失败非零退出。
import { mkdtempSync, rmSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

function fail(msg: string): never {
	console.error(`FAIL: ${msg}`);
	process.exit(1);
}

type Params = Record<string, unknown>;
type Reply = {
	result?: { text: string; details: Record<string, unknown> };
	error?: { code: string; message: string; retryAt?: number };
	hold?: boolean;
};

const dir = mkdtempSync(join(tmpdir(), "oryn-ci-wait-"));
// fail() 直接 process.exit：在 exit 时清理，失败的运行也不留临时目录
process.on("exit", () => rmSync(dir, { recursive: true, force: true }));
const sock = join(dir, "orbd.sock");
let script: (p: Params, n: number) => Reply = () => fail("没有脚本");
let calls: { tool: string; params: Params }[] = [];

const server = createServer((conn: Socket) => {
	let buf = "";
	conn.setEncoding("utf8");
	conn.on("error", () => {});
	conn.on("data", (chunk: string) => {
		buf += chunk;
		const i = buf.indexOf("\n");
		if (i < 0) return;
		const req = JSON.parse(buf.slice(0, i));
		if (req.method !== "github.call") {
			conn.end(`${JSON.stringify({ type: "result", result: {} })}\n`);
			return;
		}
		calls.push({ tool: req.params.tool, params: req.params.params });
		const r = script(req.params.params, calls.length);
		if (r.hold) return; // 不回：等调用方中止
		conn.end(`${JSON.stringify(r.error ? { type: "error", ...r.error } : { type: "result", result: r.result })}\n`);
	});
});
const listening = Promise.withResolvers<void>();
server.listen(sock, listening.resolve);
await listening.promise;

process.env.ORYN_ARTIFACT_SOCK = sock;
process.env.ORYN_THREAD_ID = "T-ci";
process.env.HOME = dir;
delete process.env.ORYN_RUNNER;

const zod: unknown = new Proxy(() => {}, { get: () => zod, apply: () => zod });
type Result = { content: { text: string }[]; isError?: boolean; details?: Record<string, unknown> };
type Tool = {
	name: string;
	loadMode?: string;
	approval?: string;
	defaultInactive?: boolean;
	execute: (id: string, params: unknown, signal: AbortSignal | undefined, onUpdate?: (u: Result) => void, ctx?: unknown) => Promise<Result>;
};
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

for (const name of ["github_ci_wait", "github_ci_ack"]) {
	const t = tools.get(name) ?? fail(`没有注册 ${name}`);
	if (t.loadMode !== "essential" || t.approval !== "read") fail(`${name} 的 loadMode / approval 不对：${t.loadMode} / ${t.approval}`);
	if (t.defaultInactive) fail(`${name} 应开局激活`);
}
const wait = tools.get("github_ci_wait")!;

// 复查间隔 CI_SETTLE_MS（15 秒）缩成 0 并记次数；其余计时照常。
const realSetTimeout = globalThis.setTimeout;
let settles = 0;
const fastSettle = ((fn: () => void, ms?: number) => {
	if (ms === 15_000) {
		settles++;
		return realSetTimeout(fn, 0);
	}
	return realSetTimeout(fn, ms);
}) as unknown as typeof setTimeout;
globalThis.setTimeout = fastSettle;

const SHA_A = "a1".repeat(20);
const SHA_B = "b2".repeat(20);
// status 拼一份 CIStatusDetails：running / queued 个运行中 / 排队，failed 个失败，其余成功，共 total 个。
// runs 个未结束的 Actions 运行。
function status(o: {
	version: string;
	head?: string;
	prState?: string;
	running?: number;
	queued?: number;
	failed?: number;
	total?: number;
	final?: boolean;
	incomplete?: boolean;
	runs?: number;
}) {
	const running = o.running ?? 0;
	const queued = o.queued ?? 0;
	const failed = o.failed ?? 0;
	const total = o.total ?? 3;
	const runs = o.runs ?? 0;
	const details: Record<string, unknown> = {
		repo: "Acme/Widgets",
		number: 12,
		title: "Fix login",
		url: "https://github.com/Acme/Widgets/pull/12",
		headSha: o.head ?? SHA_A,
		prState: o.prState ?? "open",
		state: failed > 0 ? "failure" : running + queued + runs > 0 || o.incomplete ? "pending" : total === 0 ? "none" : "success",
		version: o.version,
		checks: [],
		counts: { total, queued, inProgress: running, success: total - running - queued - failed, failure: failed, skipped: 0, neutral: 0 },
	};
	if (o.incomplete) {
		details.incomplete = true;
	}
	if (runs > 0) {
		details.activeRuns = Array.from({ length: runs }, (_, i) => ({ id: 70 + i, name: "ci", status: "queued", attempt: 2, url: `https://ci.test/runs/${70 + i}` }));
	}
	if (o.final && failed > 0) {
		details.failures = [{ id: "check_run:7", name: "build", conclusion: "failure", url: "https://ci.test/7", logTail: "boom" }];
	}
	return { result: { text: `summary ${o.version}${o.final ? " final" : ""}`, details } };
}

async function run(params: Params, signal?: AbortSignal) {
	calls = [];
	settles = 0;
	const updates: Result[] = [];
	const res = await wait.execute("tc", params, signal, (u) => updates.push(u));
	return { res, updates };
}

// ---- done：两轮进度后 CI 结束，以 final 再查一次 ----
script = (p, n) => {
	if (p.final) return status({ version: "v3", failed: 1, final: true });
	return [status({ version: "v1", running: 2, queued: 1 }), status({ version: "v2", running: 1 }), status({ version: "v3", failed: 1 })][n - 1];
};
{
	const { res, updates } = await run({});
	if (calls.length !== 4) fail(`done 用例应调 4 次：${JSON.stringify(calls)}`);
	if (calls.some((c) => c.tool !== "github_ci_status")) fail("应调 github_ci_status");
	if (JSON.stringify(calls[0].params) !== "{}") fail(`第一次不带 since：${JSON.stringify(calls[0].params)}`);
	const second = calls[1].params;
	if (second.since !== "v1" || second.waitSeconds !== 45 || second.number !== 12 || second.repo !== "Acme/Widgets") {
		fail(`第二次应带上次的 version、长轮询并钉住 PR：${JSON.stringify(second)}`);
	}
	if (calls[3].params.final !== true || calls[3].params.head !== SHA_A) fail(`最后一次应为 final 并带钉住的头提交：${JSON.stringify(calls[3].params)}`);
	if (settles !== 1) fail(`final 之前应隔一次复查间隔：${settles}`);
	if (updates.length !== 2) fail(`应推 2 条进度：${updates.length}`);
	if (updates[0].details?.phase !== "waiting" || updates[0].details?.version !== "v1") fail(`进度 details 不对：${JSON.stringify(updates[0].details)}`);
	if (!updates[0].content[0].text.includes("0/3 checks done · 0 failed · 2 running · 1 queued")) fail(`进度行不对：${updates[0].content[0].text}`);
	const d = res.details ?? fail("没有 details");
	if (d.phase !== "done" || d.version !== "v3" || !Array.isArray(d.failures) || typeof d.startedAt !== "number" || typeof d.elapsedMs !== "number") {
		fail(`done 的 details 不对：${JSON.stringify(d)}`);
	}
	if (res.isError) fail("CI 失败不是工具错误");
	const text = res.content[0].text;
	for (const s of ["CI finished on a1a1a1a with 1 failed check(s)", "summary v3 final", "will not be delivered to you again"]) {
		if (!text.includes(s)) fail(`done 文本缺少 ${s}：${text}`);
	}
}

// ---- 期间有检查重跑：final 看到又在运行时继续等 ----
script = (p, n) => {
	if (n === 1) return status({ version: "v1", failed: 1 });
	if (n === 2) return status({ version: "v2", running: 1, final: true });
	if (p.final) return status({ version: "v3", final: true });
	return status({ version: "v3" });
};
{
	const { res, updates } = await run({ number: 12 });
	if (res.details?.phase !== "done" || res.details?.state !== "success") fail(`重跑后应以 done/success 结束：${JSON.stringify(res.details)}`);
	if (updates.length !== 1) fail(`重跑时应推一条进度：${updates.length}`);
	if (calls[2].params.since !== "v2") fail(`重跑后以 final 的 version 继续：${JSON.stringify(calls[2].params)}`);
	if (!res.content[0].text.startsWith("CI passed on a1a1a1a")) fail(`成功文本不对：${res.content[0].text}`);
}

// ---- 有未结束的 Actions 运行（重跑刚开始，检查列表里全是旧结果）：不 final，继续长轮询 ----
script = (p, n) => {
	if (p.final) return status({ version: "v2", final: true });
	return n === 1 ? status({ version: "v1", runs: 1 }) : status({ version: "v2" });
};
{
	const { res, updates } = await run({});
	if (res.details?.phase !== "done") fail(`运行结束后应 done：${JSON.stringify(res.details)}`);
	if (calls[1].params.final || calls[1].params.since !== "v1") fail(`有未结束的运行时应继续长轮询：${JSON.stringify(calls[1].params)}`);
	if (updates.length !== 1 || !updates[0].content[0].text.includes("3/3 checks done · 0 failed · 0 running · 0 queued · 1 workflow run(s) not finished")) {
		fail(`有未结束的运行时进度行不对：${JSON.stringify(updates)}`);
	}
}

// ---- 复查时运行才出现：第一次看似全部结束，final 看到未结束的运行时继续等，不判通过 ----
script = (p, n) => {
	if (n === 1) return status({ version: "v1" });
	if (n === 2) return status({ version: "v2", runs: 1, final: true });
	if (p.final) return status({ version: "v3", final: true });
	return status({ version: "v3" });
};
{
	const { res, updates } = await run({});
	if (calls[1].params.final !== true) fail(`看似结束后应以 final 复查：${JSON.stringify(calls[1].params)}`);
	if (calls[2].params.final || calls[2].params.since !== "v2") fail(`复查发现运行后应以 final 的 version 继续长轮询：${JSON.stringify(calls[2].params)}`);
	if (updates.length !== 1 || updates[0].details?.phase !== "waiting") fail(`复查发现运行时应推一条进度：${JSON.stringify(updates)}`);
	if (res.details?.phase !== "done" || res.details?.version !== "v3") fail(`运行结束后应 done：${JSON.stringify(res.details)}`);
	if (settles !== 2) fail(`每次判结束前都应隔复查间隔：${settles}`);
}

// ---- 复查时现状变了（旧失败消失、只剩别的检查成功）：不判通过，再隔一段确认一致后才 done ----
script = (p, n) => {
	if (n === 1) return status({ version: "v1", failed: 1, total: 4 });
	if (n === 2) return status({ version: "v2", total: 1, final: true });
	return status({ version: "v2", total: 1, final: p.final === true });
};
{
	const { res, updates } = await run({});
	if (calls.length !== 4 || calls[1].params.final !== true || calls[2].params.final || calls[2].params.since !== "v2" || calls[3].params.final !== true) {
		fail(`复查现状变了时应继续长轮询再复查：${JSON.stringify(calls)}`);
	}
	if (updates.length !== 1 || updates[0].details?.version !== "v2") fail(`复查现状变了时应推一条进度：${JSON.stringify(updates)}`);
	if (settles !== 2) fail(`应隔两次复查间隔：${settles}`);
	if (res.details?.phase !== "done" || res.details?.version !== "v2") fail(`两次一致后才 done：${JSON.stringify(res.details)}`);
}

// ---- 复查时检查全消失：不因 final 变成零项而绕过 3 分钟门槛直接结束 ----
script = (p, n) => {
	if (n === 1) return status({ version: "v1", failed: 1 });
	if (n === 2) return status({ version: "v0", total: 0, final: true });
	if (n === 3) {
		setTimeout(() => acZero.abort(), 10);
		return { hold: true };
	}
	return fail(`不应再调：${JSON.stringify(p)}`);
};
const acZero = new AbortController();
{
	const { res } = await run({}, acZero.signal);
	if (res.details?.phase !== "aborted" || res.details?.version !== "v0") fail(`检查全消失时应继续等而不是 done：${JSON.stringify(res.details)}`);
	if (calls[2].params.final || calls[2].params.since !== "v0") fail(`检查全消失后应继续长轮询：${JSON.stringify(calls[2].params)}`);
}

// ---- 中止：复查间隔中途取消，以 aborted 结束且不再 final ----
{
	const ac = new AbortController();
	globalThis.setTimeout = ((fn: () => void, ms?: number) => {
		if (ms === 15_000) {
			realSetTimeout(() => ac.abort(), 10);
			return realSetTimeout(fn, 60_000);
		}
		return realSetTimeout(fn, ms);
	}) as unknown as typeof setTimeout;
	script = () => status({ version: "v1" });
	const { res } = await run({}, ac.signal);
	globalThis.setTimeout = fastSettle;
	if (res.details?.phase !== "aborted" || res.details?.version !== "v1") fail(`复查间隔中止应为 aborted：${JSON.stringify(res.details)}`);
	if (calls.length !== 1) fail(`复查间隔中止后不应再调：${JSON.stringify(calls)}`);
}

// ---- 列表不完整（GitHub 报告的检查比列出的多）：不 final，继续等到列表完整 ----
script = (p, n) => {
	if (p.final) return status({ version: "v2", final: true });
	return n === 1 ? status({ version: "v1", incomplete: true }) : status({ version: "v2" });
};
{
	const { res, updates } = await run({});
	if (res.details?.phase !== "done") fail(`列表完整后应 done：${JSON.stringify(res.details)}`);
	if (calls[1].params.final || calls[1].params.since !== "v1") fail(`列表不完整时应继续长轮询：${JSON.stringify(calls[1].params)}`);
	if (updates.length !== 1) fail(`列表不完整时应推一条进度：${updates.length}`);
}

// ---- 头提交变化：closed + headChanged，不 final ----
script = (_p, n) => (n === 1 ? status({ version: "v1", running: 1 }) : status({ version: "v2", head: SHA_B, running: 1 }));
{
	const { res } = await run({});
	if (res.details?.phase !== "closed" || res.details?.headChanged !== true) fail(`头提交变化应为 closed：${JSON.stringify(res.details)}`);
	if (calls.some((c) => c.params.final)) fail("头提交变化时不应 final");
	if (!res.content[0].text.includes("changed from a1a1a1a to b2b2b2b")) fail(`文本不对：${res.content[0].text}`);
}

// ---- PR 合并：closed，没有 headChanged ----
script = (_p, n) => (n === 1 ? status({ version: "v1", running: 1 }) : status({ version: "v2", prState: "merged" }));
{
	const { res } = await run({});
	if (res.details?.phase !== "closed" || "headChanged" in (res.details ?? {})) fail(`合并应为 closed：${JSON.stringify(res.details)}`);
	if (calls.some((c) => c.params.final)) fail("合并时不应 final");
}

// ---- 超时：到点后不再长轮询；没有失败时不 final ----
script = () => status({ version: "v1", running: 1 });
{
	const realNow = Date.now;
	const t0 = realNow();
	let first = true;
	Date.now = () => (first ? t0 : t0 + 31 * 60_000);
	script = () => {
		first = false;
		return status({ version: "v1", running: 1 });
	};
	const { res } = await run({ timeout_minutes: 30 });
	Date.now = realNow;
	if (res.details?.phase !== "timeout") fail(`应超时：${JSON.stringify(res.details)}`);
	if (calls.length !== 1) fail(`超时后不应再调：${JSON.stringify(calls)}`);
	if (!res.content[0].text.includes("Call github_ci_wait again")) fail(`超时文本不对：${res.content[0].text}`);
}

// ---- 中止：长轮询中途取消 ----
{
	const ac = new AbortController();
	script = (_p, n) => {
		if (n === 1) return status({ version: "v1", running: 1 });
		setTimeout(() => ac.abort(), 10);
		return { hold: true };
	};
	const { res } = await run({}, ac.signal);
	if (res.details?.phase !== "aborted" || res.details?.version !== "v1") fail(`应为 aborted：${JSON.stringify(res.details)}`);
}

// ---- 中止：第一次现查还没回来就取消，仍以中止结束而不是工具错误 ----
{
	const ac = new AbortController();
	script = () => {
		setTimeout(() => ac.abort(), 10);
		return { hold: true };
	};
	const { res } = await run({}, ac.signal);
	if (res.isError || !res.content[0].text.includes("cancelled before the first status")) fail(`首个请求中止应正常结束：${JSON.stringify(res)}`);
}

// ---- 控制面错误：isError，code: message ----
script = () => ({ error: { code: "no_pr", message: "no open pull request is linked to this thread" } });
{
	const { res } = await run({});
	if (res.isError !== true || res.content[0].text !== "no_pr: no open pull request is linked to this thread") fail(`错误结果不对：${JSON.stringify(res)}`);
}

// ---- GitHub 额度用尽（错误带 retryAt）：在 orb 里等到恢复再继续，不当作工具错误 ----
const limited = (retryAt: number): Reply => ({ error: { code: "github_rate_limited", message: "the GitHub API quota is used up", retryAt } });
// quotaSleeps 把等额度的计时（不短于 5 秒、不是复查间隔）缩成 0 并记下原时长；onSleep 在每次开始等时调用。
function quotaSleeps(onSleep: () => void = () => {}) {
	const sleeps: number[] = [];
	globalThis.setTimeout = ((fn: () => void, ms = 0) => {
		if (ms >= 5_000 && ms !== 15_000) {
			sleeps.push(ms);
			onSleep();
			return realSetTimeout(fn, 0);
		}
		return fastSettle(fn, ms);
	}) as unknown as typeof setTimeout;
	return sleeps;
}
{
	// 长轮询与 final 各遇到一次：都等到恢复，之后照常 done
	const at = Date.now() + 19 * 60_000;
	script = (p, n) => {
		if (n === 1) return status({ version: "v1", running: 1 });
		if (n === 2) return limited(at);
		if (n === 4) return limited(at);
		return status({ version: "v2", failed: 1, final: p.final === true });
	};
	const sleeps = quotaSleeps();
	const { res, updates } = await run({});
	globalThis.setTimeout = fastSettle;
	if (res.isError || res.details?.phase !== "done" || res.details?.version !== "v2") fail(`额度恢复后应 done：${JSON.stringify(res)}`);
	if (sleeps.length !== 2 || sleeps.some((ms) => ms < 18 * 60_000 || ms > 19 * 60_000)) fail(`应等到恢复时刻：${sleeps}`);
	if (calls[2].params.since !== "v1") fail(`恢复后应以上次的 version 继续：${JSON.stringify(calls[2].params)}`);
	if (calls[3].params.final !== true || calls.at(-1)?.params.final !== true) fail(`final 遇限流后应重新复查：${JSON.stringify(calls)}`);
	const u = updates[1];
	if (u.details?.rateLimitedUntil !== at || u.details?.phase !== "waiting" || u.details?.version !== "v1") fail(`等额度时应推带恢复时刻的进度：${JSON.stringify(u)}`);
	if ("rateLimitedUntil" in (res.details ?? {})) fail("恢复后的结果不应带 rateLimitedUntil");
}
{
	// 第一次现查就用尽：没有现状可附，仍等到恢复
	script = (p, n) => (n === 1 ? limited(Date.now() - 1000) : status({ version: "v1", final: p.final === true }));
	const sleeps = quotaSleeps();
	const { res } = await run({});
	globalThis.setTimeout = fastSettle;
	if (res.details?.phase !== "done") fail(`首次限流后应继续：${JSON.stringify(res)}`);
	if (sleeps.length !== 1 || sleeps[0] !== 5_000) fail(`恢复时刻已过时至少隔 5 秒再试：${sleeps}`);
}
for (const withSnapshot of [true, false]) {
	// 恢复时刻晚于总时限：只等到总时限，之后不再请求
	const realNow = Date.now;
	const t0 = realNow();
	let now = t0;
	Date.now = () => now;
	script = (_p, n) => (withSnapshot && n === 1 ? status({ version: "v1", failed: 1, running: 1 }) : limited(t0 + 60 * 60_000));
	const sleeps = quotaSleeps(() => {
		now = t0 + 30 * 60_000;
	});
	const { res } = await run({ timeout_minutes: 30 });
	globalThis.setTimeout = fastSettle;
	Date.now = realNow;
	if (sleeps.length !== 1 || sleeps[0] !== 30 * 60_000) fail(`等额度不应超过总时限：${sleeps}`);
	if (calls.length !== (withSnapshot ? 2 : 1)) fail(`到时限后不应再请求：${JSON.stringify(calls)}`);
	if (withSnapshot) {
		if (res.details?.phase !== "timeout" || !res.content[0].text.includes("the GitHub API quota is used up")) fail(`应超时并说明额度：${JSON.stringify(res)}`);
	} else if (res.isError !== true || !res.content[0].text.startsWith("github_rate_limited: ")) {
		fail(`没有现状时应回限流错误：${JSON.stringify(res)}`);
	}
}
{
	// 等额度期间可以取消
	const ac = new AbortController();
	script = (_p, n) => {
		if (n === 1) return status({ version: "v1", running: 1 });
		realSetTimeout(() => ac.abort(), 20);
		return limited(Date.now() + 60_000);
	};
	const { res } = await run({}, ac.signal);
	if (res.details?.phase !== "aborted" || calls.length !== 2) fail(`等额度时取消应为 aborted：${JSON.stringify(res)}`);
}

// ---- 新消息：转入后台任务，等待在任务里继续，结果交付给任务 ----
type JobRun = { jobId: string; signal: AbortSignal; isShutdown(): boolean; reportProgress(text: string): Promise<void> };
type FakeJob = { label: string; progress: string[]; cancel: AbortController; outcome: Promise<{ ok: boolean; text: string }> };
// fakeCtx 是带 steeringSignal / detachSignal 与 startAsyncJob 的扩展上下文；full 为真时 startAsyncJob 像 Core 一样在任务数已满时抛错。
function fakeCtx(steer: AbortSignal, detach?: AbortSignal, full = false) {
	const jobs: FakeJob[] = [];
	const ctx = {
		toolContext: { toolCall: { steeringSignal: steer, detachSignal: detach } },
		startAsyncJob(label: string, body: (job: JobRun) => Promise<string>) {
			if (full) throw new Error("Background job limit reached (1).");
			const cancel = new AbortController();
			const job: FakeJob = { label, progress: [], cancel, outcome: Promise.resolve({ ok: true, text: "" }) };
			const jobId = `bg_${jobs.length + 1}`;
			job.outcome = body({
				jobId,
				signal: cancel.signal,
				isShutdown: () => false,
				reportProgress: async (text) => {
					job.progress.push(text);
				},
			}).then(
				(text) => ({ ok: true, text }),
				(err: Error) => ({ ok: false, text: err.message }),
			);
			jobs.push(job);
			return jobId;
		},
	};
	return { ctx, jobs };
}
async function runCtx(params: Params, ctx: unknown, signal?: AbortSignal) {
	calls = [];
	settles = 0;
	const updates: Result[] = [];
	const res = await wait.execute("tc", params, signal, (u) => updates.push(u), ctx);
	return { res, updates };
}
const asyncOf = (r: Result | undefined) => r?.details?.async as { state: string; jobId: string; type: string } | undefined;

{
	// 第二次长轮询期间来了新消息（请求一直不回）：立即返回转入时的快照；之后取消任务停下等待
	const steer = new AbortController();
	let held = false;
	script = (_p, n) => {
		if (n === 1) return status({ version: "v1", running: 1 });
		setTimeout(() => steer.abort("user"), 5);
		held = true;
		return { hold: true };
	};
	const { ctx, jobs } = fakeCtx(steer.signal);
	const { res, updates } = await runCtx({}, ctx);
	if (!held) fail("应在第二次长轮询时引导");
	const frame = asyncOf(res);
	if (frame?.state !== "running" || frame.jobId !== "bg_1" || frame.type !== "extension") fail(`返回应带运行中的任务帧：${JSON.stringify(res.details)}`);
	if (res.details?.phase !== "waiting" || res.details?.version !== "v1") fail(`返回应是转入时的快照：${JSON.stringify(res.details)}`);
	if (!res.content[0].text.includes("[backgrounded as bg_1 (incoming message)")) fail(`返回文本不对：${res.content[0].text}`);
	if (jobs.length !== 1 || jobs[0].label !== "Wait for the CI of Acme/Widgets#12") fail(`任务标签不对：${JSON.stringify(jobs.map((j) => j.label))}`);
	if (!jobs[0].progress[0]?.includes("Acme/Widgets#12")) fail(`任务应先报转入时的进度：${JSON.stringify(jobs[0].progress)}`);
	jobs[0].cancel.abort();
	const out = await jobs[0].outcome;
	if (!out.ok || !out.text.includes("Stopped waiting for the CI of Acme/Widgets#12 (cancelled)")) fail(`取消任务应停下等待：${JSON.stringify(out)}`);
	const last = updates.at(-1);
	if (asyncOf(last)?.state !== "cancelled" || last?.details?.phase !== "aborted") fail(`取消后应推终态帧：${JSON.stringify(last?.details)}`);
}

{
	// 引导后等待在任务里跑完：进度带任务帧，结果文本交付给任务，失败结论不是任务失败
	const steer = new AbortController();
	script = (p, n) => {
		if (n === 1) {
			steer.abort("user");
			return status({ version: "v1", running: 1 });
		}
		if (n === 2) return status({ version: "v2", running: 1 });
		if (p.final) return status({ version: "v3", failed: 1, final: true });
		return status({ version: "v3", failed: 1 });
	};
	const turn = new AbortController();
	const { ctx, jobs } = fakeCtx(steer.signal);
	const { res, updates } = await runCtx({}, ctx, turn.signal);
	if (asyncOf(res)?.state !== "running") fail(`应转入后台：${JSON.stringify(res.details)}`);
	// 回合中止不再停下后台的等待
	turn.abort();
	const out = await jobs[0].outcome;
	if (!out.ok || !out.text.includes("CI finished on a1a1a1a with 1 failed check(s)")) fail(`任务结果应是 CI 结论：${JSON.stringify(out)}`);
	if (calls.at(-1)?.params.final !== true) fail("后台里应照常以 final 复查");
	const running = updates.filter((u) => asyncOf(u)?.state === "running");
	if (running.length === 0 || running[0].details?.phase !== "waiting") fail(`转入后的进度应带任务帧：${JSON.stringify(updates.map((u) => u.details))}`);
	const last = updates.at(-1);
	if (asyncOf(last)?.state !== "completed" || last?.details?.phase !== "done") fail(`结束应推 completed 终态帧：${JSON.stringify(last?.details)}`);
	if (!jobs[0].progress.some((p) => p.includes("Acme/Widgets#12"))) fail("任务进度应随长轮询更新");
}

{
	// 带 detachSignal 的中断（同一拍先引导后中止）：转入后台而不是 aborted
	const steer = new AbortController();
	const detach = new AbortController();
	const turn = new AbortController();
	script = (p, n) => {
		if (n === 1) {
			detach.abort();
			steer.abort("user");
			turn.abort();
			return status({ version: "v1", running: 1 });
		}
		if (p.final) return status({ version: "v2", final: true });
		return status({ version: "v2" });
	};
	const { ctx, jobs } = fakeCtx(steer.signal, detach.signal);
	const { res } = await runCtx({}, ctx, turn.signal);
	if (asyncOf(res)?.state !== "running") fail(`detach 应转入后台：${JSON.stringify(res)}`);
	const out = await jobs[0].outcome;
	if (!out.ok || !out.text.startsWith("CI passed on a1a1a1a")) fail(`detach 后应在后台等完：${JSON.stringify(out)}`);
}

{
	// 不带 detach 的中断：照旧 aborted，不开任务
	const steer = new AbortController();
	const turn = new AbortController();
	script = (_p, n) => {
		if (n === 1) return status({ version: "v1", running: 1 });
		setTimeout(() => turn.abort(), 5);
		return { hold: true };
	};
	const { ctx, jobs } = fakeCtx(steer.signal);
	const { res } = await runCtx({}, ctx, turn.signal);
	if (res.details?.phase !== "aborted" || asyncOf(res) || jobs.length !== 0) fail(`普通中止应 aborted 且不开任务：${JSON.stringify(res.details)}`);
}

{
	// 任务数已满：留在前台等完，结果里没有任务帧
	const steer = new AbortController();
	script = (p, n) => {
		if (n === 1) {
			steer.abort("user");
			return status({ version: "v1", running: 1 });
		}
		if (p.final) return status({ version: "v2", final: true });
		return status({ version: "v2" });
	};
	const { ctx } = fakeCtx(steer.signal, undefined, true);
	const { res } = await runCtx({}, ctx);
	if (asyncOf(res) || res.details?.phase !== "done") fail(`任务数已满应在前台等完：${JSON.stringify(res.details)}`);
}

// ---- github_ci_ack 原样转发 ----
script = () => ({ result: { text: "acknowledged", details: { recorded: ["check_run:7"], ignored: [] } } });
{
	calls = [];
	const res = await tools.get("github_ci_ack")!.execute("tc", { ids: ["check_run:7"], number: 12 }, undefined);
	if (calls[0]?.tool !== "github_ci_ack" || JSON.stringify(calls[0].params) !== '{"ids":["check_run:7"],"number":12}') fail(`ack 请求不对：${JSON.stringify(calls)}`);
	if (JSON.stringify(res.details) !== '{"recorded":["check_run:7"],"ignored":[]}') fail(`ack 结果不对：${JSON.stringify(res)}`);
}

server.close();
console.log("OK");
process.exit(0);
