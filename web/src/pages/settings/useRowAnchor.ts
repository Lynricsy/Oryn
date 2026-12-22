/**
 * 设置行锚点：地址带 `#<id>`（设置搜索的结果、可分享的链接）时滚到那一行、把焦点移过去并短暂高亮。
 * 分区是懒加载的、组的内容要等接口，所以行可能晚于路由出现：用 MutationObserver 等它；落点上方的内容随后才到会把行推走，
 * 落定前的 SETTLE_MS 内内容高度变化就重新对齐。用户自己滚动或按键即停手。
 */
import { type RefObject, useEffect } from "react";
import { useLocation } from "react-router";
import { motionAllowed } from "../../lib/motion";
import { isSettingsRow } from "../../lib/settings-index";

/** 高亮时长，不长于 SETTLE_MS：之后不会再给新元素加高亮。 */
const HIT_MS = 1800;
const SETTLE_MS = 1800;
/** 行一直没出现（当前状态下不显示）就不再等。 */
const WAIT_MS = 10_000;

export function useRowAnchor(content: RefObject<HTMLElement | null>): void {
	// key：再次点同一条结果时 hash 不变，也要重新跳
	const { hash, key } = useLocation();
	// biome-ignore lint/correctness/useExhaustiveDependencies: key 只用来重新触发
	useEffect(() => {
		const id = hash.slice(1);
		const box = content.current;
		if (!box || !isSettingsRow(id)) return;
		const abort = new AbortController();
		const { signal } = abort;
		let row: HTMLElement | null = null;
		const timers: number[] = [];

		const unmark = () => delete row?.dataset.settingsHit;
		/** 对齐到行；加载中的占位换成正式内容时元素会换，重新认领。 */
		const align = () => {
			const found = document.getElementById(id);
			if (!found) return false;
			if (found !== row) {
				unmark();
				row = found;
				row.tabIndex = -1;
				row.focus({ preventScroll: true });
				row.dataset.settingsHit = "";
			}
			// 比视口高的组居中会把标题顶出去，改为对齐顶边
			row.scrollIntoView?.({
				block: row.offsetHeight > window.innerHeight / 2 ? "start" : "center",
				behavior: motionAllowed() ? "smooth" : "auto",
			});
			return true;
		};
		const land = () => {
			if (!align()) return;
			waiting.disconnect();
			resized?.observe(box);
			timers.push(
				window.setTimeout(unmark, HIT_MS),
				window.setTimeout(() => resized?.disconnect(), SETTLE_MS),
			);
		};
		const waiting = new MutationObserver(land);
		const resized =
			typeof ResizeObserver === "function" ? new ResizeObserver(align) : null;
		const stop = () => {
			waiting.disconnect();
			resized?.disconnect();
		};
		for (const type of ["wheel", "touchstart", "keydown", "pointerdown"])
			window.addEventListener(type, stop, { passive: true, signal });

		waiting.observe(box, { childList: true, subtree: true });
		timers.push(window.setTimeout(() => waiting.disconnect(), WAIT_MS));
		land();
		return () => {
			abort.abort();
			stop();
			for (const timer of timers) window.clearTimeout(timer);
			unmark();
		};
	}, [hash, key, content]);
}
