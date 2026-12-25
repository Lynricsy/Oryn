/**
 * 令牌的对比度计算（测试用）：jsdom 不算样式，直接读 styles/tokens.css 与 index.css 原文，按层叠顺序解析
 * `oklch()`、`color-mix(in oklab, …)`、`var()`，换算到 sRGB（超色域裁剪）后按 WCAG 相对亮度计算。
 */

// 前端 tsconfig 不带 Node 类型，只声明用到的函数
const fs = (await import("node:fs" as string)) as {
	readFileSync(path: string, encoding: "utf8"): string;
};

/** 令牌在前、index.css（Tailwind 主题映射）在后，同实际的导入顺序。vitest 把 CSS 导入处理成空串，所以读源文件（工作目录是 web/）。 */
export const CSS = ["src/styles/tokens.css", "src/index.css"]
	.map((p) => fs.readFileSync(p, "utf8"))
	.join("\n")
	.replace(/\/\*[\s\S]*?\*\//g, "");

export const ACCENTS = [
	"default",
	"cobalt",
	"violet",
	"berry",
	"fox",
	"graphite",
];

/** 某主题 + 主题色下 `:root` 上生效的自定义属性（逐条匹配选择器列表，再按源码顺序层叠）。 */
export function tokens(dark: boolean, accent: string): Map<string, string> {
	const out = new Map<string, string>();
	for (const [, sel = "", body = ""] of CSS.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
		// 选择器前可能还挂着 `@import …;` 这类语句，只取最后一段
		const matchesRoot = sel
			.split(";")
			.at(-1)
			?.split(",")
			.some((selector) => {
				const s = selector.trim();
				if (!s.startsWith(":root")) return false;
				return (
					s
						.slice(":root".length)
						.replaceAll(`[data-accent="${accent}"]`, "")
						.replaceAll(`:not([data-theme="dark"])`, dark ? "✗" : "")
						.replaceAll(`[data-theme="dark"]`, dark ? "" : "✗") === ""
				);
			});
		if (!matchesRoot) continue;
		for (const [, k = "", v = ""] of body.matchAll(
			/(--[\w-]+)\s*:\s*([^;]+);/g,
		))
			out.set(k, v.trim());
	}
	return out;
}

type Lab = [number, number, number];

function resolve(expr: string, env: Map<string, string>): string {
	return expr.replace(/var\((--[\w-]+)\)/g, (_, k: string) =>
		resolve(env.get(k) ?? "", env),
	);
}

function color(expr: string, env: Map<string, string>): Lab {
	const e = resolve(expr, env).trim();
	const ok = /^oklch\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)\s*\)$/.exec(e);
	if (ok) {
		const [L, C, h] = ok.slice(1).map(Number) as [number, number, number];
		const r = (h * Math.PI) / 180;
		return [L, C * Math.cos(r), C * Math.sin(r)];
	}
	const mix = /^color-mix\(in oklab,\s*(.+?)\s+([\d.]+)%,\s*(.+)\)$/.exec(e);
	if (mix) {
		const p = Number(mix[2]) / 100;
		const [a0, a1, a2] = color(mix[1] ?? "", env);
		const [b0, b1, b2] = color(mix[3] ?? "", env);
		return [
			p * a0 + (1 - p) * b0,
			p * a1 + (1 - p) * b1,
			p * a2 + (1 - p) * b2,
		];
	}
	throw new Error(`unsupported color: ${e}`);
}

type Rgb = [number, number, number];

/** OKLab → sRGB 编码值（0..1，裁剪到色域）。 */
function toRgb([L, a, b]: Lab): Rgb {
	const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3;
	const m = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3;
	const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3;
	return [
		4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
		-1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
		-0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
	].map((c) => {
		const v = Math.min(1, Math.max(0, c));
		return v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055;
	}) as Rgb;
}

/** WCAG 相对亮度。 */
export function luminance(rgb: Rgb): number {
	const [r, g, b] = rgb.map((c) =>
		c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4,
	) as Rgb;
	return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

/** 表达式的 sRGB 值；`alpha` < 1 时叠在 `under` 上（Tailwind 的 `bg-ok/12` 这类淡底）。 */
export function rgb(
	expr: string,
	env: Map<string, string>,
	alpha = 1,
	under: Rgb = [1, 1, 1],
): Rgb {
	return toRgb(color(expr, env)).map(
		(c, i) => c * alpha + (under[i] ?? 0) * (1 - alpha),
	) as Rgb;
}

export function contrast(a: Rgb, b: Rgb): number {
	const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [
		number,
		number,
	];
	return (hi + 0.05) / (lo + 0.05);
}
