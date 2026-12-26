import { describe, expect, it } from "vitest";
import type { Project, Thread } from "../api/client";
import {
	byPrompted,
	lastActive,
	lastPrompted,
	projectActivity,
} from "./project-activity";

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

function prj(id: string, name: string, createdAt = 1): Project {
	return {
		id,
		name,
		shallowClone: false,
		keepUnpushed: true,
		snapshots: true,
		warmOrbs: 0,
		untrustedCredentials: [],
		createdAt,
		updatedAt: createdAt,
	};
}

describe("projectActivity", () => {
	it("只算未归档的工作线程，取最后活动与最后提示的最大值", () => {
		const m = projectActivity([
			th("a", { projectId: "p", lastMessageAt: 5, lastPromptAt: 4 }),
			th("b", { projectId: "p", kind: "space", lastMessageAt: 9 }),
			th("c", { projectId: "p", archivedAt: 1, lastMessageAt: 8 }),
			th("d", { lastMessageAt: 20 }),
		]);
		expect(m.get("p")).toEqual({
			threads: 1,
			lastActiveAt: 5,
			lastPromptedAt: 4,
		});
		expect(m.size).toBe(1);
	});

	it("多个线程累加，没有消息时取 updatedAt，没有提示时取 createdAt", () => {
		const m = projectActivity([
			th("a", { projectId: "p", lastMessageAt: 5, lastPromptAt: 3 }),
			th("b", { projectId: "p", updatedAt: 7, createdAt: 6 }),
		]);
		expect(m.get("p")).toEqual({
			threads: 2,
			lastActiveAt: 7,
			lastPromptedAt: 6,
		});
	});
});

describe("lastActive / lastPrompted / byPrompted", () => {
	it("没有线程时回落到创建时间；最近收到提示的在前（不看最后活动），同值按名称", () => {
		const a = prj("a", "alpha", 3);
		const b = prj("b", "beta", 3);
		const c = prj("c", "gamma", 1);
		const d = prj("d", "delta", 1);
		const m = new Map([
			["c", { threads: 1, lastActiveAt: 10, lastPromptedAt: 10 }],
			["d", { threads: 1, lastActiveAt: 50, lastPromptedAt: 2 }],
		]);
		expect(lastActive(a, m.get("a"))).toBe(3);
		expect(lastActive(d, m.get("d"))).toBe(50);
		expect(lastPrompted(a, m.get("a"))).toBe(3);
		expect(lastPrompted(c, m.get("c"))).toBe(10);
		expect([d, b, a, c].toSorted(byPrompted(m)).map((p) => p.id)).toEqual([
			"c",
			"a",
			"b",
			"d",
		]);
	});
});
