import type { CSSProperties } from "react";

export const THREAD_COLORS = [
	"red",
	"orange",
	"yellow",
	"green",
	"teal",
	"blue",
	"purple",
	"pink",
] as const;

/** 线程色 → 色相；配色在 index.css 的 `.thread-mark`（竖条与圆点）。 */
export const THREAD_HUE: Record<string, number> = {
	red: 25,
	orange: 55,
	yellow: 90,
	green: 150,
	teal: 190,
	blue: 255,
	purple: 300,
	pink: 350,
};

/** 线程色的色相；未设置或未知颜色时返回 undefined。 */
export function threadHue(color?: string | null): number | undefined {
	return color ? THREAD_HUE[color] : undefined;
}

/** 带 `--h` 的内联样式（`.thread-mark` / `.avatar` 读取）。 */
export function hueVar(hue: number): CSSProperties {
	return { "--h": hue } as CSSProperties;
}
