/** 一块代码（目录）的颜色，标签页与分析页共用：[亮度, 彩度, 色相]。 */
type Tone = readonly [l: number | string, c: number, h: number];

/** 深色模式下要亮一点，不然在底色上看不清 */
const DEEP = "var(--area-deep)";

const TONES: readonly Tone[] = [285, 205, 150, 60, 20, 340, 105, 248].map(
	(h) => [0.66, 0.13, h] as const,
);
/** 上面八种用完后依次取：深浅错开，和前面的、彼此之间都分得清 */
const MORE_TONES: readonly Tone[] = [
	[DEEP, 0.16, 310],
	[DEEP, 0.08, 175],
	[DEEP, 0.16, 35],
	[0.82, 0.08, 175],
	[0.82, 0.16, 80],
	[0.82, 0.1, 315],
	[DEEP, 0.16, 255],
	[DEEP, 0.08, 80],
];

const css = ([l, c, h]: Tone) => `oklch(${l} ${c} ${h})`;

/** 归不到哪一块的，以及颜色用完之后的 */
export const NO_AREA = css([0.66, 0.014, 230]);
/** 至多这么多块各有各的颜色 */
export const AREA_COLORS = TONES.length + MORE_TONES.length;

/**
 * 每块一种颜色，不重复；重要的放前面，超过 {@link AREA_COLORS} 块时后面的都是灰色。
 * 前八块按名字取色，换一版看时同一个目录多半还是同一种；撞色时顺延。乘数挑的是让常见目录名错开的一个。
 */
export function areaColors(names: readonly string[]): Map<string, string> {
	const used = new Set<number>();
	const out = new Map<string, string>();
	for (const name of names) {
		if (!name) {
			out.set(name, NO_AREA);
			continue;
		}
		let i = used.size;
		if (i < TONES.length) {
			let h = 7;
			for (const ch of name)
				h = (h * 2679 + (ch.codePointAt(0) ?? 0)) % 1_000_003;
			i = h % TONES.length;
			while (used.has(i)) i = (i + 1) % TONES.length;
		}
		used.add(i);
		const tone = TONES[i] ?? MORE_TONES[i - TONES.length];
		out.set(name, tone ? css(tone) : NO_AREA);
	}
	return out;
}
