import { describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import { briefDone, doneDay, groupDone } from "./done-work";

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

	it("前三件写完整，其余缩成一行；正在收起的不占名额，后一件随即补上", () => {
		const list = [
			item("a", {}, true),
			item("b"),
			item("c"),
			item("d"),
			item("e"),
			item("f"),
		];
		expect([...briefDone(list)]).toEqual(["e", "f"]);
		expect([...briefDone(list.slice(1))]).toEqual(["e", "f"]);
	});

	it("块的先后排好就不换：标看完一件不会和别的块对调，新来的块排在前面", () => {
		const of = (id: string, spaceId: string) => item(id, { spaceId });
		const keys = (
			list: readonly ReturnType<typeof item>[],
			seen?: readonly string[],
		) => groupDone(list, seen).map((g) => g.key);
		const list = [of("a", "s1"), of("b", "s2"), of("c", "s1")];
		expect(keys(list)).toEqual(["space:s1", "space:s2"]);
		expect(keys(list.slice(1))).toEqual(["space:s2", "space:s1"]);
		const seen = ["space:s1", "space:s2"];
		expect(keys(list.slice(1), seen)).toEqual(seen);
		expect(keys([of("n", "s3"), ...list.slice(1), item("o")], seen)).toEqual([
			"own",
			"space:s3",
			...seen,
		]);
	});

	it("正在收起的保持原来的样子：一整块都看完时，缩成一行的不会变回三行", () => {
		const away = ["a", "b", "c", "d", "e"].map((id) => item(id, {}, true));
		expect([...briefDone(away, new Set(["d", "e"]))]).toEqual(["d", "e"]);
	});

	it("要留意的超过三件也都写完整", () => {
		const [g] = groupDone([
			item("plain1"),
			item("plain2"),
			item("red1", pull("open", "failure")),
			item("open1", accepted(1)),
			item("red2", pull("open", "failure")),
			item("open2", accepted(3)),
		]);
		expect([...briefDone(g?.items ?? [])]).toEqual(["plain1", "plain2"]);
	});

	it("按本地日历分今天、昨天、更早", () => {
		const at = (d: number, h: number, m = 0) =>
			new Date(2026, 0, d, h, m).getTime();
		const now = at(10, 0, 30);
		expect(doneDay(at(10, 0), now)).toBe("today");
		expect(doneDay(at(9, 23, 59), now)).toBe("yesterday");
		expect(doneDay(at(9, 0), now)).toBe("yesterday");
		expect(doneDay(at(8, 23, 59), now)).toBe("earlier");
	});
});
