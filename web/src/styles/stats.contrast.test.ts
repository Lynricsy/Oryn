/** 统计页图表色：与卡片底分得开；主图同屏的几种颜色在常见色弱下也两两分得开。 */
import { describe, expect, it } from "vitest";
import { contrast, rgb, tokens } from "../test/contrast";

const fs = (await import("node:fs" as string)) as {
	readFileSync(path: string, encoding: "utf8"): string;
};
const CSS = fs.readFileSync("src/styles/stats.css", "utf8");

type Rgb = [number, number, number];

function palette(dark: boolean): Map<string, string> {
	const env = new Map(tokens(dark, "default"));
	const blocks = [...CSS.matchAll(/([^{}]*\.stats-viz)\s*\{([^{}]*)\}/g)];
	for (const [, sel = "", body = ""] of blocks) {
		if (sel.includes('data-theme="dark"') && !dark) continue;
		for (const [, k = "", v = ""] of body.matchAll(
			/(--[\w-]+)\s*:\s*([^;]+);/g,
		))
			env.set(k, v.trim());
	}
	return env;
}

/** Machado 等（2009），严重程度 1.0；作用在线性 RGB 上 */
const CVD: Record<string, number[][]> = {
	normal: [
		[1, 0, 0],
		[0, 1, 0],
		[0, 0, 1],
	],
	protan: [
		[0.152286, 1.052583, -0.204868],
		[0.114503, 0.786281, 0.099216],
		[-0.003882, -0.048116, 1.051998],
	],
	deutan: [
		[0.367322, 0.860646, -0.227968],
		[0.280085, 0.672501, 0.047413],
		[-0.01182, 0.04294, 0.968881],
	],
	tritan: [
		[1.255528, -0.076749, -0.178779],
		[-0.078411, 0.930809, 0.147602],
		[0.004733, 0.691367, 0.3039],
	],
};

function lab(c: Rgb, m: number[][]): Rgb {
	const lin = c.map((v) =>
		v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4,
	);
	const [r, g, b] = m.map((row) =>
		Math.min(
			1,
			Math.max(
				0,
				row.reduce((a, k, i) => a + k * (lin[i] ?? 0), 0),
			),
		),
	) as Rgb;
	const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
	const n = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
	const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
	return [
		0.2104542553 * l + 0.793617785 * n - 0.0040720468 * s,
		1.9779984951 * l - 2.428592205 * n + 0.4505937099 * s,
		0.0259040371 * l + 0.7827717662 * n - 0.808675766 * s,
	];
}

describe.each([false, true])("统计页图表色 / dark=%s", (dark) => {
	const env = palette(dark);
	const card = rgb("var(--stats-card)", env);
	const main = [1, 2, 3, 4, 5].map((i) => rgb(`var(--viz-${i})`, env));

	it("主图的五种颜色与卡片底 ≥ 3:1", () => {
		for (const c of main) expect(contrast(c, card)).toBeGreaterThanOrEqual(3);
	});

	it.each(Object.keys(CVD))("%s：五种颜色两两分得开", (kind) => {
		const m = CVD[kind] ?? [];
		const ls = main.map((c) => lab(c, m));
		for (let i = 0; i < ls.length; i++)
			for (let j = i + 1; j < ls.length; j++) {
				const d = Math.hypot(
					...[0, 1, 2].map((k) => (ls[i]?.[k] ?? 0) - (ls[j]?.[k] ?? 0)),
				);
				expect(d, `viz-${i + 1} / viz-${j + 1}`).toBeGreaterThan(0.05);
			}
	});
});
