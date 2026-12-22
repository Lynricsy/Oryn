import postcss from "postcss";
import { expect, it } from "vitest";
import { textScale } from "../../vite.text-scale";

const run = (css: string, from: string) =>
	postcss([textScale()]).process(css, { from }).css;

it("写死的 px 字号与行高乘上文字大小系数，其余声明与相对单位不动", () => {
	expect(
		run(
			"a{font-size:12.5px;line-height:20px;padding:4px}b{font:600 12px / 1.4 var(--mono);font-size:0.9em}",
			"/app/src/a.css",
		),
	).toBe(
		"a{font-size:calc(12.5px * var(--text-scale, 1));line-height:calc(20px * var(--text-scale, 1));padding:4px}b{font:600 calc(12px * var(--text-scale, 1)) / 1.4 var(--mono);font-size:0.9em}",
	);
});

it("第三方样式与画布内容层不改", () => {
	const css = "a{font-size:16px}";
	for (const from of [
		"/app/node_modules/x/x.css",
		"/app/src/components/artifacts/canvas/canvas.css",
	])
		expect(run(css, from)).toBe(css);
});
