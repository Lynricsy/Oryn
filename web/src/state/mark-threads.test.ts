/** 一批线程一起标已读：先整批改本地，再发请求；没成的改回去。 */
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { markThreads } from "./actions";
import { indexStore } from "./stores";

const ids = Array.from({ length: 40 }, (_, i) => `t${i}`);
const unread = () =>
	ids.filter((id) => indexStore.getState().threads[id]?.unread);

function seed(): void {
	indexStore.getState().setAll(
		ids.map((id) => ({ id, title: id, unread: true }) as unknown as Thread),
		1,
	);
}

afterEach(() => vi.unstubAllGlobals());

describe("一批线程一起标已读", () => {
	it("应答还没来就全部改好，列表只重画一次；同时发出去的不超过八个", async () => {
		seed();
		let flying = 0;
		let most = 0;
		const waiting: (() => void)[] = [];
		vi.stubGlobal("fetch", async () => {
			most = Math.max(most, ++flying);
			await new Promise<void>((ok) => waiting.push(ok));
			flying--;
			return Response.json({ id: "x", unread: false });
		});
		let writes = 0;
		const off = indexStore.subscribe(() => writes++);
		const all = markThreads(ids, false);
		expect(unread()).toEqual([]);
		for (let sent = 0; sent < ids.length; ) {
			await vi.waitFor(() => expect(waiting.length).toBeGreaterThan(0));
			for (const go of waiting.splice(0)) {
				go();
				sent++;
			}
		}
		expect((await all).done).toHaveLength(ids.length);
		off();
		expect(writes).toBe(1);
		expect(most).toBe(8);
	});

	it("没标成的改回未读，其余照样算数", async () => {
		seed();
		vi.stubGlobal("fetch", async (req: Request) =>
			/\/t(3|17)$/.test(new URL(req.url).pathname)
				? Response.json({ code: "internal", message: "坏了" }, { status: 500 })
				: Response.json({ id: "x", unread: false }),
		);
		const { done, error } = await markThreads(ids, false);
		expect(unread()).toEqual(["t3", "t17"]);
		expect(done).toHaveLength(38);
		expect(error).toBeDefined();
	});
});
