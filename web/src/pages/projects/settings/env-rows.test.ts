import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { envRows } from "./env-rows";

type Snapshot = Schemas["ProjectSnapshot"];
type Prebuild = Schemas["ProjectPrebuild"];

const snap = (over: Partial<Snapshot>): Snapshot => ({
	id: "s",
	providerId: "p1",
	providerName: "local",
	type: "medium",
	state: "ready",
	configHash: "h",
	depth: 0,
	lineageAt: 0,
	createdAt: 0,
	useCount: 0,
	...over,
});
const pre = (over: Partial<Prebuild>): Prebuild => ({
	providerId: "p1",
	providerName: "local",
	type: "medium",
	state: "idle",
	...over,
});
const ORDER = ["small", "medium", "large"];
const rank = (_: string, type: string) => {
	const i = ORDER.indexOf(type);
	return i < 0 ? 99 : i;
};

describe("envRows", () => {
	it("同一节点同一规格合成一行：取最新那份，正在做的和预构建都并进来", () => {
		const [row, ...rest] = envRows(
			[
				snap({ id: "old", readyAt: 1 }),
				snap({ id: "new", readyAt: 5 }),
				snap({ id: "mid", readyAt: 3 }),
				snap({ id: "b", state: "building" }),
				snap({ id: "gone", state: "retired", type: "small" }),
			],
			[pre({ state: "waiting", nextAt: 9 })],
			rank,
		);
		expect(rest).toEqual([]);
		expect(row?.ready?.id).toBe("new");
		expect(row?.building).toBe(true);
		expect(row?.prebuild?.nextAt).toBe(9);
	});

	it("同名规格在两个节点上是两行；先按节点、再按规格大小排，认不出的在后", () => {
		const rows = envRows(
			[
				snap({ type: "large" }),
				snap({ type: "custom" }),
				snap({ providerId: "p0", providerName: "a-node" }),
			],
			[pre({ type: "small" }), pre({ state: "building" })],
			rank,
		);
		expect(rows.map((r) => `${r.provider}/${r.type}`)).toEqual([
			"a-node/medium",
			"local/small",
			"local/medium",
			"local/large",
			"local/custom",
		]);
		expect(rows[2]?.building).toBe(true);
	});
});
