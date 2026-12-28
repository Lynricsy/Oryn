/**
 * 设置页的滚动位置：换页、换标签从头看起，返回时回到离开前的位置。返回包括浏览器的后退 / 前进，和页面上回到上一级的
 * 返回键（它是一次新的导航）。分区是懒加载的、列表要等接口，内容还不够高时等它长出来再滚到位；用户自己滚动或按键即停手。
 */
import { type RefObject, useLayoutEffect } from "react";
import { useLocation, useNavigationType } from "react-router";

const WAIT_MS = 10_000;

/** 每条历史记录、每一页最近一次离开时的位置，只在内存里 */
const byEntry = new Map<string, number>();
const byPlace = new Map<string, number>();
/** 正在看的页与它之前的一页：区分返回上一级与点进新的一页 */
let current = "";
let previous = "";

export function useScrollMemory(
	scroller: RefObject<HTMLElement | null>,
	content: RefObject<HTMLElement | null>,
	/** 页的身份（路径加标签），与滚动容器的 key 一致 */
	place: string,
): void {
	const { hash, key } = useLocation();
	const action = useNavigationType();
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在换了历史记录时恢复
	useLayoutEffect(() => {
		const el = scroller.current;
		const box = content.current;
		if (!el || !box) return;
		if (current !== place) {
			previous = current;
			current = place;
		}
		const saved =
			action === "POP"
				? byEntry.get(key)
				: previous.startsWith(`${place}/`)
					? byPlace.get(place)
					: undefined;
		// 地址带锚点时滚到那一行（useRowAnchor）
		const want = hash ? 0 : (saved ?? 0);
		const save = (top: number) => {
			byEntry.set(key, top);
			byPlace.set(place, top);
		};
		const abort = new AbortController();
		const { signal } = abort;
		let waiting = false;
		const restore = () => {
			el.scrollTop = want;
			waiting = el.scrollTop < want - 1;
			if (!waiting) grown?.disconnect();
		};
		const stop = () => {
			waiting = false;
			grown?.disconnect();
		};
		const grown =
			typeof ResizeObserver === "function" ? new ResizeObserver(restore) : null;
		if (want > 0) {
			grown?.observe(box);
			restore();
		}
		if (!waiting) save(el.scrollTop);
		const timer = window.setTimeout(stop, WAIT_MS);
		for (const type of ["wheel", "touchstart", "keydown", "pointerdown"])
			window.addEventListener(type, stop, { passive: true, signal });
		el.addEventListener(
			"scroll",
			() => {
				if (!waiting) save(el.scrollTop);
			},
			{ passive: true, signal },
		);
		return () => {
			abort.abort();
			window.clearTimeout(timer);
			grown?.disconnect();
		};
	}, [place, key]);
}
