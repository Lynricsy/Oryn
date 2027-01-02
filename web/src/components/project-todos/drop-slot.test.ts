import { describe, expect, it } from "vitest";
import { dropSlot, type RowBox } from "./drop-slot";

const box = (col: number, row: number): RowBox => ({
	left: col * 220,
	right: col * 220 + 200,
	top: row * 40,
	bottom: row * 40 + 30,
});
// 左列 0 1 2，右列 3 4
const ROWS = [box(0, 0), box(0, 1), box(0, 2), box(1, 0), box(1, 1)];

describe("dropSlot", () => {
	it.each([
		["左列第一行上半：插到最前", 50, 5, 0, 0, "before"],
		["左列第一行下半：插到第二行前", 50, 25, 1, 1, "before"],
		["左列末尾：线画在左列最后一行下面", 50, 200, 3, 2, "after"],
		["右列顶上：同一个位置，线画在右列第一行上面", 300, 2, 3, 3, "before"],
		["右列两行之间", 300, 33, 4, 4, "before"],
		["右列下面的空格：插到最后", 300, 100, 5, 4, "after"],
		["两列之间的缝：归近的那一列", 216, 2, 3, 3, "before"],
	] as const)("%s", (_, x, y, slot, row, edge) => {
		expect(dropSlot(ROWS, x, y)).toEqual({ slot, row, edge });
	});

	it("没有行", () => {
		expect(dropSlot([], 0, 0)).toBeNull();
	});
});
