import { describe, expect, it } from "vitest";
import type { Thread } from "../../api/client";
import { groupSpaceThreads } from "./SpaceThreads";

const DAY = 24 * 3600_000;
const NOW = 100 * DAY;

const thread = (id: string, state: Thread["state"], over?: Partial<Thread>) =>
	({
		id,
		state,
		kind: "work",
		spaceId: "sp",
		updatedAt: NOW,
		...over,
	}) as Thread;

const ids = (g: ReturnType<typeof groupSpaceThreads>) =>
	Object.fromEntries(
		Object.entries(g).map(([k, v]) => [k, v.map((t: Thread) => t.id)]),
	);

describe("groupSpaceThreads", () => {
	it("按实际状态分段：只有在跑、在启动的算运行中，跑完没归档的算已停下", () => {
		expect(
			ids(
				groupSpaceThreads(
					[
						thread("ask", "awaiting_input"),
						thread("err", "error", { updatedAt: NOW - 1 }),
						thread("run", "working"),
						thread("boot", "provisioning", { updatedAt: NOW - 1 }),
						thread("idle-old", "idle", { updatedAt: NOW - 30 * DAY }),
						thread("idle", "idle"),
						thread("other", "working", { spaceId: "sp2" }),
						thread("chat", "working", { kind: "space" }),
					],
					"sp",
					NOW,
				),
			),
		).toEqual({
			needYou: ["ask", "err"],
			running: ["run", "boot"],
			stopped: ["idle", "idle-old"],
			archived: [],
		});
	});

	it("归档的只列近 7 天、按归档时间，不管归档时是什么状态", () => {
		expect(
			ids(
				groupSpaceThreads(
					[
						thread("a", "idle", { archivedAt: NOW - 3 * DAY }),
						thread("b", "error", { archivedAt: NOW - DAY }),
						thread("old", "idle", { archivedAt: NOW - 8 * DAY }),
					],
					"sp",
					NOW,
				),
			),
		).toEqual({ needYou: [], running: [], stopped: [], archived: ["b", "a"] });
	});
});
