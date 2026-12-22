import type { Plugin } from "postcss";

/**
 * 让样式表里写死的 px 字号跟随「文字大小」：`font-size` / `line-height` / `font` 里的每个 `Npx` 改写成
 * `calc(Npx * var(--text-scale, 1))`。rem 字号随根字号缩放（index.css 的 `html`），这里补上 Tailwind 的
 * `text-[13px]`、Markdown 与工具卡片等几百处 px，写样式的人不用操心。
 * 不改第三方样式，也不改画布的内容层（便签字号是画布坐标，要与导出图一致）。
 */
const FONT_PROPS = /^(?:font|font-size|line-height)$/;
const PX = /(?<![\w.-])(\d*\.?\d+)px\b/g;
const SKIP = /[\\/](?:node_modules|artifacts[\\/]canvas)[\\/]/;

export function textScale(): Plugin {
	return {
		postcssPlugin: "oryn-text-scale",
		Once(root) {
			if (SKIP.test(root.source?.input.file ?? "")) return;
			root.walkDecls(FONT_PROPS, (decl) => {
				if (decl.value.includes("--text-scale")) return;
				decl.value = decl.value.replace(
					PX,
					"calc($1px * var(--text-scale, 1))",
				);
			});
		},
	};
}
