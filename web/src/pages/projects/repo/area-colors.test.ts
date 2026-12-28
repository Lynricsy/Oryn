import { expect, it } from "vitest";
import { AREA_COLORS, areaColors, NO_AREA } from "./area-colors";

it("同时出现的每一块颜色都不同，用完之后才是灰色；没有名字的总是灰色", () => {
	const names = ["web", "internal", "docs", "schema", "cmd", "core", ".github"];
	names.push("scripts", "deploy", "images", "dev");
	while (names.length < AREA_COLORS) names.push(`m${names.length}`);
	const colors = areaColors(["", ...names, "over"]);
	const own = names.map((n) => colors.get(n));
	expect(new Set(own).size).toBe(AREA_COLORS);
	expect(own).not.toContain(NO_AREA);
	expect(colors.get("over")).toBe(NO_AREA);
	expect(colors.get("")).toBe(NO_AREA);
	// 次序变了、多了别的块，前面这些的颜色不变
	expect(areaColors(["web"]).get("web")).toBe(colors.get("web"));
});
