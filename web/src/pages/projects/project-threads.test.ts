import { describe, expect, it } from "vitest";
import type { Thread } from "../../api/client";
import {
	matchesQuery,
	mergeProjectThreads,
	STATUS_FILTERS,
} from "./project-threads";

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		...p,
	};
}

describe("mergeProjectThreads", () => {
	it("只留本项目的非协调线程，同 id 以索引为准，按最后一次提示降序（不看最后活动）", () => {
		const index = {
			a: th("a", {
				projectId: "p",
				lastPromptAt: 5,
				lastMessageAt: 50,
				title: "live",
			}),
			b: th("b", { projectId: "q", lastPromptAt: 9 }),
			c: th("c", { projectId: "p", kind: "space", lastPromptAt: 9 }),
		};
		const archived = [
			th("a", { projectId: "p", lastPromptAt: 1, title: "stale" }),
			th("d", { projectId: "p", lastPromptAt: 7, archivedAt: 7 }),
		];
		const out = mergeProjectThreads(index, archived, "p");
		expect(out.map((t) => t.id)).toEqual(["d", "a"]);
		expect(out[1]?.title).toBe("live");
	});

	it("归档列表未到时只用索引", () => {
		expect(
			mergeProjectThreads({ a: th("a", { projectId: "p" }) }, undefined, "p"),
		).toHaveLength(1);
	});

	it("挂载了本项目仓库的别的项目的线程也收；两份归档列表里重复的只留一条", () => {
		const mount = (projectId: string) => ({
			projectId,
			projectName: projectId,
			mountName: projectId,
			state: "ready" as const,
		});
		const index = {
			x: th("x", {
				projectId: "q",
				linkedRepos: [mount("p")],
				lastPromptAt: 3,
			}),
			y: th("y", {
				projectId: "q",
				linkedRepos: [mount("r")],
				lastPromptAt: 4,
			}),
		};
		const own = [th("a", { projectId: "p", archivedAt: 1, lastPromptAt: 1 })];
		const viaLink = [
			th("z", {
				projectId: "q",
				linkedRepos: [mount("p")],
				archivedAt: 2,
				lastPromptAt: 2,
			}),
		];
		// z 在两份归档列表里各出现一次；y 挂的是别的项目，不收
		const out = mergeProjectThreads(
			index,
			[...own, ...viaLink, ...viaLink],
			"p",
		);
		expect(out.map((t) => t.id)).toEqual(["x", "z", "a"]);
	});
});

describe("STATUS_FILTERS", () => {
	it("各档可以重叠", () => {
		const shippedLive = th("s", { shippedAt: 3 });
		const shippedArchived = th("t", { shippedAt: 3, archivedAt: 4 });
		expect(STATUS_FILTERS.active(shippedLive)).toBe(true);
		expect(STATUS_FILTERS.shipped(shippedLive)).toBe(true);
		expect(STATUS_FILTERS.archived(shippedArchived)).toBe(true);
		expect(STATUS_FILTERS.active(shippedArchived)).toBe(false);
		expect(STATUS_FILTERS.shipped(th("x"))).toBe(false);
		expect(STATUS_FILTERS.all(shippedArchived)).toBe(true);
	});
});

describe("matchesQuery", () => {
	const t = th("a", { title: "🐞 BUGX: Fix Login", labels: ["Urgent"] });
	it("每个词都要命中标题文字或标签，不分大小写", () => {
		expect(matchesQuery(t, "")).toBe(true);
		expect(matchesQuery(t, "  login  ")).toBe(true);
		expect(matchesQuery(t, "fix urgent")).toBe(true);
		expect(matchesQuery(t, "fix missing")).toBe(false);
	});
	it("不匹配标题卡的代码前缀", () => {
		expect(matchesQuery(t, "bugx")).toBe(false);
	});
});
