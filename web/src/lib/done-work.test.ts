import { describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { groupDone, peekDone } from "./done-work";

const item = (id: string, p: Partial<Thread> = {}, leaving = false) => ({
	thread: { id, ...p } as Thread,
	leaving,
});
const ids = (list: readonly { thread: Thread }[]) =>
	list.map((i) => i.thread.id);

const accepted = (items: number): Partial<Thread> => ({
	review: { enabled: true, state: "accepted", backs: 2, items, changedAt: 0 },
});
const pull = (
	state: "open" | "merged",
	checks: "failure" | "success",
): Partial<Thread> => ({
	pulls: [
		{
			repo: "o/r",
			number: 1,
			title: "",
			state,
			draft: false,
			url: "",
			checks,
			listening: true,
		},
	],
});

describe("做完的按谁派的分块", () => {
	it("自己开的最前，其余按最近做完的先后；Space 里由 Bot 派的归 Space", () => {
		const groups = groupDone([
			item("a", { spaceId: "s1", originBotId: "b1" }),
			item("b", { originBotId: "b1" }),
			item("c"),
			item("d", { spaceId: "s1" }),
		]);
		expect(groups.map((g) => [g.key, ids(g.items)])).toEqual([
			["own", ["c"]],
			["space:s1", ["a", "d"]],
			["bot:b1", ["b"]],
		]);
	});

	it("没谈拢的、开着的 PR 检查没过的排在块内最前；已合并的旧失败不算", () => {
		const [g] = groupDone([
			item("plain"),
			item("merged", pull("merged", "failure")),
			item("red", pull("open", "failure")),
			item("clean", accepted(0)),
			item("open", accepted(2)),
		]);
		expect(ids(g?.items ?? [])).toEqual([
			"red",
			"open",
			"plain",
			"merged",
			"clean",
		]);
	});

	it("先露三件：正在收起的不占名额，后一件随即补上；点开的那条总在", () => {
		const list = [
			item("a", {}, true),
			item("b"),
			item("c"),
			item("d"),
			item("e"),
			item("f"),
		];
		expect(ids(peekDone(list, null))).toEqual(["a", "b", "c", "d"]);
		expect(ids(peekDone(list, "f"))).toEqual(["a", "b", "c", "d", "f"]);
	});

	it("要留意的超过三件也都露着，只收起其余的", () => {
		const list = [
			...Array.from({ length: 6 }, (_, i) => item(`plain${i}`)),
			item("red1", pull("open", "failure")),
			item("open1", accepted(1)),
			item("red2", pull("open", "failure")),
			item("open2", accepted(3)),
		];
		const [g] = groupDone(list);
		expect(ids(peekDone(g?.items ?? [], null))).toEqual([
			"red1",
			"open1",
			"red2",
			"open2",
		]);
	});
});
