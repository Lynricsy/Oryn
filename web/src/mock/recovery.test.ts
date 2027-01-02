import { afterEach, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { MAIN_THREAD } from "./fixtures";
import { MockServer } from "./server";

afterEach(() => vi.unstubAllGlobals());

it("登录聚合关闭后单卡仍可继续，旧卡不能重复触发", async () => {
	vi.stubGlobal("localStorage", {
		getItem: (key: string) =>
			key === "oryn.mock.recovery" ? "login_ready" : null,
	});
	const server = new MockServer();
	const url = "http://x/api/v1";
	const read = async (): Promise<Thread> => {
		const r = await server.handleFetch(
			new Request(`${url}/threads/${MAIN_THREAD}`),
		);
		if (!r?.ok) throw new Error("没有样例");
		return r.json();
	};
	const r = (await read()).recovery;
	if (!r) throw new Error("登录卡缺失");
	const list = async () =>
		(
			await server.handleFetch(
				new Request(
					`${url}/recovery/login?provider=${encodeURIComponent(r.provider)}`,
				),
			)
		)?.json();
	const apply = async (action: string, items: unknown[]) =>
		(
			await server.handleFetch(
				new Request(`${url}/recovery/login`, {
					method: "POST",
					body: JSON.stringify({ provider: r.provider, action, items }),
				}),
			)
		)?.json();
	const rows = await list();
	expect(rows).toHaveLength(1);
	expect(await apply("dismiss", rows)).toEqual([
		{ threadId: MAIN_THREAD, status: "dismissed" },
	]);
	expect(await list()).toEqual([]);
	expect(await apply("continue", rows)).toEqual([
		{ threadId: MAIN_THREAD, status: "changed", reason: "recovery_changed" },
	]);
	const card = (await read()).recovery;
	expect(card?.actions).toContain("continue");
	expect(await apply("continue", [{ ...card, threadId: MAIN_THREAD }])).toEqual(
		[{ threadId: MAIN_THREAD, status: "continued" }],
	);
	expect((await read()).recovery?.phase).toBe("waiting");
});

it("旧卡不能停掉新一轮，停止等待后留一条主人停的", async () => {
	vi.stubGlobal("localStorage", {
		getItem: (key: string) => (key === "oryn.mock.recovery" ? "waiting" : null),
	});
	const server = new MockServer();
	const url = `http://x/api/v1/threads/${MAIN_THREAD}`;
	const read = async (): Promise<Thread> => {
		const response = await server.handleFetch(new Request(url));
		if (!response?.ok) throw new Error("读取模拟线程失败");
		return response.json();
	};
	const stop = async (id: string, revision: number) => {
		const res = await server.handleFetch(
			new Request(`${url}/recovery/stop`, {
				method: "POST",
				body: JSON.stringify({ id, revision }),
			}),
		);
		return res?.status;
	};
	const r = (await read()).recovery;
	if (!r) throw new Error("缺少恢复记录");
	expect(await stop(r.id, r.revision + 1)).toBe(409);
	expect(await stop("old", r.revision)).toBe(409);
	expect(await stop(r.id, r.revision)).toBe(204);
	const left = (await read()).recovery;
	expect(left?.reason).toBe("owner_stopped");
	expect(left?.actions).toEqual(["change_role", "retry"]);
	// 已经停了，同一张旧卡再点不会又做一遍
	expect(await stop(r.id, r.revision)).toBe(409);
});

it("额度等待与周窗停下的可用操作不同，切回普通样例不保留旧进度", async () => {
	let phase: string | null = "waiting";
	vi.stubGlobal("localStorage", {
		getItem: (key: string) => (key === "oryn.mock.recovery" ? phase : null),
	});
	const read = async () => {
		const server = new MockServer();
		const response = await server.handleFetch(
			new Request(`http://x/api/v1/threads/${MAIN_THREAD}`),
		);
		if (!response?.ok) throw new Error("读取模拟线程失败");
		const thread: Thread = await response.json();
		expect(thread.state).not.toBe("working");
		return thread.recovery;
	};
	const waiting = await read();
	expect(waiting?.actions).toContain("stop_waiting");
	expect(waiting?.checkAt).toBe(waiting?.resumeAt);
	phase = "stopped";
	const stopped = await read();
	expect(stopped?.actions).toContain("wait");
	expect(stopped?.checkAt).toBeUndefined();
	phase = null;
	expect(await read()).toBeUndefined();
});
