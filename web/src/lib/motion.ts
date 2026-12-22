/**
 * 减少动效 / 减少透明的唯一判定处。结果写在 `<html data-motion data-transparency>`（`reduce` / `full`），CSS 与 JS 都读它：
 * 设置选「跟随系统」时由媒体查询解析，首帧由 public/theme-init.js 按同样规则写。
 * JS 驱动的动效（逐帧滚动、高度过渡、逐字显现）组件里用 {@link useReducedMotion}，事件与副作用里用
 * {@link reducedMotion} / {@link motionAllowed}，不要另查媒体查询。
 */
import { useSyncExternalStore } from "react";

export const REDUCE_PREFS = ["system", "reduce", "full"] as const;
export type ReducePref = (typeof REDUCE_PREFS)[number];

const MOTION_QUERY = "(prefers-reduced-motion: reduce)";
const TRANSPARENCY_QUERY = "(prefers-reduced-transparency: reduce)";
const MOTION_EVENT = "oryn:motionchange";

function resolve(pref: ReducePref, query: string): "reduce" | "full" {
	if (pref !== "system") return pref;
	return window.matchMedia?.(query)?.matches ? "reduce" : "full";
}

/** 解析两项偏好并写到根元素；动效的结果变了才通知 {@link useReducedMotion}。 */
export function applyReduce(
	motion: ReducePref,
	transparency: ReducePref,
): void {
	const { dataset } = document.documentElement;
	const before = dataset.motion;
	dataset.motion = resolve(motion, MOTION_QUERY);
	dataset.transparency = resolve(transparency, TRANSPARENCY_QUERY);
	if (dataset.motion !== before) window.dispatchEvent(new Event(MOTION_EVENT));
}

/** 系统的减少动效 / 减少透明开关变化时调 `cb`。 */
export function onSystemReduceChange(cb: () => void): void {
	for (const q of [MOTION_QUERY, TRANSPARENCY_QUERY])
		window.matchMedia?.(q)?.addEventListener("change", cb);
}

/** 没有外观设置的页面（托盘面板、沙箱里的文档查看器）：始终跟随系统。 */
export function followSystemReduce(): void {
	const apply = () => applyReduce("system", "system");
	apply();
	onSystemReduceChange(apply);
}

/** 此刻是否减少动效；根元素上还没有结果时（组件单独使用）直接问系统。 */
export function reducedMotion(win: Window = window): boolean {
	const resolved = win.document?.documentElement.dataset.motion;
	if (resolved) return resolved === "reduce";
	return win.matchMedia?.(MOTION_QUERY)?.matches ?? false;
}

/** JS 动效能不能播：减少动效、或环境没有 `matchMedia`（jsdom、老 WebView）时一律直接到位。 */
export function motionAllowed(): boolean {
	return (
		typeof window !== "undefined" &&
		typeof window.matchMedia === "function" &&
		!reducedMotion()
	);
}

function subscribe(cb: () => void) {
	window.addEventListener(MOTION_EVENT, cb);
	return () => window.removeEventListener(MOTION_EVENT, cb);
}

/** 组件里用的判定：设置或系统开关变化时重渲染。 */
export function useReducedMotion(): boolean {
	return useSyncExternalStore(subscribe, reducedMotion, () => false);
}
