/** 菜单项摆进手机操作面板：一项都不能丢，也不能出现两次。 */
import { describe, expect, it } from "vitest";
import { blocksOf, layoutPanel } from "./menu-panel";
import type { MenuItem } from "./primitives";

const item = (key: string, over: Partial<MenuItem> = {}): MenuItem => ({
	key,
	label: key,
	...over,
});
const keys = (l: ReturnType<typeof layoutPanel>) => ({
	tiles: l.tiles.map((i) => i.key),
	groups: l.groups.map((g) => g.items.map((i) => i.key)),
	tail: l.tail?.key,
});

describe("layoutPanel", () => {
	it("格子和分块按写的顺序，菜单里没有的跳过，没写到的接在后面，危险的那项放最后", () => {
		const items = [
			item("a"),
			item("gone", { danger: true }),
			item("b"),
			item("later"),
			item("c"),
		];
		expect(
			keys(
				layoutPanel(items, {
					tiles: ["b", "missing", "a"],
					groups: [["c", "missing"], ["none"]],
				}),
			),
		).toEqual({ tiles: ["b", "a"], groups: [["c"], ["later"]], tail: "gone" });
	});

	it("只剩一格时不做格子，放回列表第一块", () => {
		expect(
			keys(
				layoutPanel([item("copy"), item("x")], {
					tiles: ["copy", "quote"],
					groups: [["x"]],
				}),
			),
		).toEqual({ tiles: [], groups: [["copy"], ["x"]], tail: undefined });
	});

	it("格子用短说法、去掉「…」，不改动原来的菜单项；带小标题的接在后面仍各成一块", () => {
		const items = [
			item("share", { label: "分享…" }),
			item("fork", { label: "从这里分叉" }),
			item("s1", { section: "来源" }),
			item("s2", { section: "依据" }),
		];
		const l = layoutPanel(items, {
			tiles: ["share", { key: "fork", label: "分叉" }],
		});
		expect(l.tiles.map((i) => i.label)).toEqual(["分享", "分叉"]);
		expect(items.map((i) => i.label)).toEqual([
			"分享…",
			"从这里分叉",
			"s1",
			"s2",
		]);
		expect(l.groups.map((g) => g.label)).toEqual(["来源", "依据"]);
	});

	it("没有小标题的挨在一起算一块，分隔线和小标题另起一块", () => {
		const got = blocksOf([
			item("1h"),
			item("3h"),
			item("clear", { divider: true }),
			item("web", { section: "来源" }),
			item("doc", { section: "来源" }),
		]);
		expect(got.map((g) => [g.label, g.items.map((i) => i.key)])).toEqual([
			[undefined, ["1h", "3h"]],
			[undefined, ["clear"]],
			["来源", ["web", "doc"]],
		]);
	});

	it("已经写在抬头里的说明不再列", () => {
		expect(
			keys(layoutPanel([item("a"), item("byAgent")], { told: ["byAgent"] })),
		).toEqual({ tiles: [], groups: [["a"]], tail: undefined });
	});
});
