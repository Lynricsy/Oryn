import { afterEach, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { MAIN_THREAD } from "./fixtures";
import { MockServer } from "./server";

afterEach(() => vi.unstubAllGlobals());

it("旧卡不能停掉新一轮，停止等待后读取不到旧登记", async () => {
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
	expect((await read()).recovery).toBeUndefined();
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
