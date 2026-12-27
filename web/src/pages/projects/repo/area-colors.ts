/** 顶层目录的颜色，标签页与分析页共用。 */
const HUES = [285, 205, 150, 60, 25, 340, 110, 235];

/** 目录的颜色按名字取，换一版看时同一个目录还是同一种；撞色时顺延。乘数挑的是让常见目录名错开的一个。 */
export function areaColors(names: readonly string[]): Map<string, string> {
	const used = new Set<number>();
	const out = new Map<string, string>();
	for (const name of names) {
		let h = 7;
		for (const ch of name)
			h = (h * 2679 + (ch.codePointAt(0) ?? 0)) % 1_000_003;
		let i = h % HUES.length;
		while (used.has(i) && used.size < HUES.length) i = (i + 1) % HUES.length;
		used.add(i);
		out.set(
			name,
			name ? `oklch(0.66 0.13 ${HUES[i]})` : "oklch(0.66 0.014 230)",
		);
	}
	return out;
}
