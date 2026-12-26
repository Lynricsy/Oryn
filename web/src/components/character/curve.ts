/** 角色动作用的缓动、关键帧与定值随机。 */
import type { Track } from "./format";

export const { sin, cos, PI } = Math;

export const clamp = (v: number, a = 0, b = 1): number =>
	Math.min(b, Math.max(a, v));
export const mix = (a: number, b: number, k: number): number => a + (b - a) * k;
export function ease(k: number): number {
	const c = clamp(k);
	return c * c * (3 - 2 * c);
}
/** 一遍式动作的包络：`a` 毫秒内进去，从 `b` 起到 `end` 出来。 */
export const envelope = (t: number, a: number, b: number, end: number) =>
	ease(t / a) * (1 - ease((t - b) / (end - b)));

/** 关键帧在 0..1 处的取值。 */
export function trackAt(track: Track, k: number): number {
	if (typeof track === "number") return track;
	const p = clamp(k) * (track.length - 1);
	const i = Math.max(0, Math.min(track.length - 2, Math.floor(p)));
	const from = track[i] ?? 0;
	return mix(from, track[i + 1] ?? from, ease(p - i));
}

/** 两位小数的文本。 */
export const num = (v: number): string =>
	(Math.round(v * 100) / 100).toString();

/** 0..1 的定值随机：同一个角色同一格总得到同一个值。 */
export function random(seed: number, i: number): number {
	const v = sin(seed * 91.7 + i * 127.1 + 11.3) * 43758.5453;
	return v - Math.floor(v);
}

/** 把时间切成长短不一的格子：第几格、格内过了多久。 */
export function slotAt(seed: number, t: number, base: number, spread: number) {
	const start = (j: number) => j * base + random(seed, j) * spread;
	let i = Math.floor(t / base);
	if (t < start(i)) i--;
	return { i, at: t - start(i) };
}
