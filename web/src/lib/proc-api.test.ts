import {
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { ApiError } from "../api/client";
import { M39_IDS, MAIN_THREAD, threads } from "../mock/fixtures";
import { resetOrbFs } from "../mock/orbfs";
import { MockServer } from "../mock/server";
import { getOrbProcTop } from "./proc-api";

afterEach(() => vi.unstubAllGlobals());

describe("工作区进程排行", () => {
	const main = threads.find((t) => t.id === MAIN_THREAD);
	if (!main?.orbId) throw new Error("主线程缺少工作区");
	const id = main.orbId;
	let server: MockServer;
	beforeAll(() => {
		server = new MockServer();
		return resetOrbFs;
	});
	beforeEach(() => {
		vi.stubGlobal("fetch", async (req: Request) => {
			const response = await server.handleFetch(req);
			if (!response) throw new Error(`mock 未处理 ${req.url}`);
			return response;
		});
	});

	it("默认按 CPU 取前十，平局依次按 RSS 降序、PID 升序", async () => {
		const { processes } = await getOrbProcTop(id);
		expect(processes).toHaveLength(10);
		expect(processes.slice(0, 5).map((p) => p.owner)).toEqual([
			{ kind: "agent", threadId: MAIN_THREAD },
			{ kind: "service", serviceName: "web" },
			{ kind: "background", threadId: MAIN_THREAD, terminalId: "build" },
			{ kind: "terminal", threadId: MAIN_THREAD, terminalId: "t1" },
			{ kind: "other" },
		]);
	});

	it("按 RSS 排序后再截取，RSS 相同时优先 CPU 占用高的进程", async () => {
		const { processes } = await getOrbProcTop(id, { sort: "rss", limit: 2 });
		expect(processes.map((p) => p.name)).toEqual(["bun", "omp"]);
		expect(processes[0]).toEqual({
			pid: 4121,
			name: "bun",
			cpuPct: 8,
			rssBytes: 512 * 1024 * 1024,
			owner: { kind: "service", serviceName: "web" },
		});
	});

	it("超过上限只返回 50 条", async () => {
		const { processes } = await getOrbProcTop(id, { limit: 51 });
		expect(processes).toHaveLength(50);
	});

	it.each([0, -1])("拒绝非正数 limit=%i", async (limit) => {
		await expect(getOrbProcTop(id, { limit })).rejects.toMatchObject({
			status: 400,
			code: "invalid_request",
		});
	});

	it.each([
		["sort=pid", "invalid_request"],
		["limit=1.5", "bad_request"],
		["sort=cpu&sort=rss", "bad_request"],
	])("拒绝无效参数 %s", async (query, code) => {
		const res = await server.handleFetch(
			new Request(`http://x/api/v1/orbs/${id}/proc/top?${query}`),
		);
		expect(res?.status).toBe(400);
		expect(await res?.json()).toMatchObject({ code });
	});

	it("停机时保留服务端错误，不唤醒工作区", async () => {
		const stopped = M39_IDS.reclaimSoonOrb;
		const result = getOrbProcTop(stopped);
		await expect(result).rejects.toBeInstanceOf(ApiError);
		await expect(result).rejects.toMatchObject({
			status: 409,
			code: "orb_not_ready",
			message: "stopped",
		});
		expect(server.orbs.get(stopped)?.state).toBe("stopped");
	});

	it("请求发出后取消，不包装成 API 错误", async () => {
		const ac = new AbortController();
		vi.stubGlobal("fetch", async (req: Request, init?: RequestInit) => {
			ac.abort(new DOMException("取消采样", "AbortError"));
			(init?.signal ?? req.signal).throwIfAborted();
			return Response.json({ processes: [] });
		});
		const pending = getOrbProcTop(id, undefined, ac.signal);
		await expect(pending).rejects.toMatchObject({
			name: "AbortError",
			message: "取消采样",
		});
	});
});
