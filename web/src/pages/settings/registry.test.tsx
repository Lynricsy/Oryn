import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { Icon } from "../../components/ui/icons";
import { SETTINGS_ENTRIES } from "./registry";

// 按画出来的字形比：不同的图标名可能指向同一个 Phosphor 图标
it("每个设置分区的图标都不一样", () => {
	const byGlyph = new Map<string, string[]>();
	for (const { id, icon } of SETTINGS_ENTRIES) {
		const glyph = renderToStaticMarkup(<Icon name={icon} />);
		byGlyph.set(glyph, [...(byGlyph.get(glyph) ?? []), id]);
	}
	expect([...byGlyph.values()].filter((ids) => ids.length > 1)).toEqual([]);
});
