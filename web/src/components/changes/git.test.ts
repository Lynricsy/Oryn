import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MAIN_THREAD } from "../../mock/fixtures";
import { resetOrbFs } from "../../mock/orbfs";
import { MockServer } from "../../mock/server";
import {
	type GitTarget,
	getGitDiff,
	getGitStatus,
	getSnapshotDiff,
	requestSignal,
} from "./git";

let server: MockServer;
let target: GitTarget;

beforeEach(() => {
	server = new MockServer();
	server.delay = 0;
	const orbId = server.threads.get(MAIN_THREAD)?.orbId;
	if (!orbId) throw new Error("主线程没有 orb");
	target = {
		orbId,
		threadId: MAIN_THREAD,
		root: "/home/user/workspace/repo",
		scope: { scope: "all" },
	};
	vi.stubGlobal("fetch", async (req: Request) => {
		const response = await server.handleFetch(req);
		if (!response) throw new Error(`未知请求：${req.url}`);
		return response;
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	resetOrbFs();
});

async function review(prompt = "回看") {
	const start = server.entries.get(MAIN_THREAD)?.length ?? 0;
	await server.runPrompt(MAIN_THREAD, prompt);
	const turn = server.entries.get(MAIN_THREAD)?.[start]?.entryId;
	if (!turn) throw new Error("缺少本轮首条消息");
	return turn;
}

it("普通 diff 可只看改动行，切换上下文不改变内容版本", async () => {
	const file = { path: "src/main.ts" };
	const normal = await getGitDiff(target, file);
	const compact = await getGitDiff(target, file, true, undefined, 0);
	expect(normal.patch).toContain("\n }\n");
	expect(compact.patch).not.toContain("\n }\n");
	expect(compact.patch).toContain('+\tconsole.log(greet("oryn"));');
	expect(compact.contentVersion).toBe(normal.contentVersion);
	await expect(
		getGitDiff(target, file, false, undefined, 201),
	).rejects.toMatchObject({ status: 400 });
});

it("快照按回合和仓库读取，合并多次编辑、包含 bash 新文件，后续编辑不影响旧轮", async () => {
	const first = await review();
	const list = await getSnapshotDiff(first, target);
	const file = { path: "web/src/review/a.ts" };
	const change = list.files?.find((f) => f.path === file.path);
	expect(change).toMatchObject({
		additions: 2,
		deletions: 2,
		contentVersion: expect.any(String),
	});
	expect(list.files?.map((f) => f.path)).toContain("web/src/review/build.txt");
	const linked = { ...target, mount: "oryn-core" };
	expect(
		(await getSnapshotDiff(first, linked)).files?.map((f) => f.path),
	).toEqual(["src/session.ts"]);
	const moved = { path: "web/src/review/c.ts", oldPath: "web/src/review/b.ts" };
	expect((await getSnapshotDiff(first, target, moved)).diff?.oldPath).toBe(
		moved.oldPath,
	);
	const second = await review();
	expect((await getSnapshotDiff(second, linked)).files).toEqual([]);
	const latest = await getSnapshotDiff(second, target, file);
	const frozen = await getSnapshotDiff(first, target, file, undefined, 0);
	expect(latest.diff?.contentVersion).not.toBe(change?.contentVersion);
	expect(latest.diff?.patch).toContain("+export const version = 3;");
	expect(frozen.diff?.contentVersion).toBe(change?.contentVersion);
	expect(frozen.diff?.patch).toContain(
		"-export const version = 0;\n-export default name;\n+export const version = 2;\n+export default { name };",
	);
	expect(frozen.diff?.patch).not.toContain("export const name");
	const expanded = await getSnapshotDiff(first, target, file, undefined, 200);
	expect(expanded.diff?.patch).toContain("export const name");
});

it("快照不可用返回原因，参数错误和未就绪分别拒绝请求", async () => {
	const turn = await review("回看超时");
	expect(await getSnapshotDiff(turn, target)).toEqual({
		available: false,
		reason: "timeout",
	});
	expect(await getSnapshotDiff("unknown", target)).toEqual({
		available: false,
		reason: "missing",
	});
	await expect(getSnapshotDiff("bad/turn", target)).rejects.toMatchObject({
		status: 400,
	});
	await expect(
		getSnapshotDiff(turn, { ...target, threadId: "wrong-thread" }),
	).rejects.toMatchObject({ status: 400 });
	await expect(
		getSnapshotDiff(turn, target, undefined, undefined, -1),
	).rejects.toMatchObject({ status: 400 });
	const orb = server.orbs.get(target.orbId);
	if (!orb) throw new Error("找不到主线程 orb");
	server.orbs.set(orb.id, { ...orb, state: "stopped" });
	await expect(getSnapshotDiff(turn, target)).rejects.toMatchObject({
		status: 409,
		code: "orb_not_ready",
	});
});

/** iOS 16.4–17.3 没有 `AbortSignal.any`。 */
describe("请求信号：没有 AbortSignal.any 时", () => {
	const native = Object.getOwnPropertyDescriptor(AbortSignal, "any");
	beforeEach(() => {
		Reflect.deleteProperty(AbortSignal, "any");
	});
	afterEach(() => {
		if (native) Object.defineProperty(AbortSignal, "any", native);
		vi.restoreAllMocks();
	});

	it("带取消信号的请求照常发出", async () => {
		const status = await getGitStatus(
			target,
			false,
			new AbortController().signal,
		);
		expect(status.files.length).toBeGreaterThan(0);
	});

	it("调用方取消、请求超时各自保留原因", () => {
		const timer = new AbortController();
		vi.spyOn(AbortSignal, "timeout").mockReturnValue(timer.signal);

		const caller = new AbortController();
		const cancelled = requestSignal(caller.signal);
		const timedOut = requestSignal(new AbortController().signal);
		expect(cancelled.aborted).toBe(false);

		caller.abort();
		expect(cancelled.reason).toMatchObject({ name: "AbortError" });
		expect(timedOut.aborted).toBe(false);

		timer.abort(new DOMException("timed out", "TimeoutError"));
		expect(timedOut.reason).toMatchObject({ name: "TimeoutError" });
		expect(cancelled.reason).toMatchObject({ name: "AbortError" });
	});

	it("传进来时已经取消：立刻是取消状态", () => {
		expect(requestSignal(AbortSignal.abort()).reason).toMatchObject({
			name: "AbortError",
		});
	});
});
