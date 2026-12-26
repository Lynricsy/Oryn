import { describe, expect, it } from "vitest";
import { layoutGraph } from "./commit-graph";

const at = (sha: string, ...parents: string[]) => ({ sha, parents });

describe("layoutGraph", () => {
	it("合进来的分支另开一条道，走到分叉点并回主线", () => {
		// M 合并了 b2 → b1，分叉点是 a
		const g = layoutGraph([
			at("M", "c", "b2"),
			at("b2", "b1"),
			at("c", "a"),
			at("b1", "a"),
			at("a"),
		]);
		expect(g.rows.map((r) => r.lane)).toEqual([0, 1, 0, 1, 0]);
		expect(g.lanes).toBe(2);
		expect(g.rows[0]?.bottom).toEqual([
			[0, 0],
			[0, 1],
		]);
		// b1 的父提交已经在 0 道上：线从 1 道并回去，不再另占
		expect(g.rows[3]?.bottom).toEqual([
			[1, 0],
			[0, 0],
		]);
		expect(g.rows[4]?.top).toEqual([[0, 0]]);
		expect(g.rows[4]?.bottom).toEqual([]);
	});

	it("父提交还没加载到时道一直占着，后面的提交不会接到它上面", () => {
		const g = layoutGraph([at("M", "x", "y"), at("z", "x")]);
		expect(g.rows[1]?.lane).toBe(2);
		expect(g.rows[1]?.top).toEqual([
			[0, 0],
			[1, 1],
		]);
	});

	it("空出来的道会被后面的分支重用", () => {
		const g = layoutGraph([
			at("M2", "M1", "p"),
			at("p", "M1"),
			at("M1", "r", "q"),
			at("q", "r"),
			at("r"),
		]);
		expect(g.lanes).toBe(2);
		expect(g.rows.map((r) => r.lane)).toEqual([0, 1, 0, 1, 0]);
	});
});
