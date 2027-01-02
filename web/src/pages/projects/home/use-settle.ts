/**
 * 行换位置时从原处滑过去，新出现的淡入。位置只在 `order` 变了才量：agent 干活时线程频繁更新，不跟着重排。
 * 用 `offsetTop`（行上没有定位祖先，只有 `box`）：量不到正在播的位移，连着变也不会跳。
 */
import { type RefObject, useLayoutEffect, useRef } from "react";
import { motionAllowed } from "../../../lib/motion";

const EASE = "cubic-bezier(0.2, 0.8, 0.2, 1)";
/** 隔得再远也只滑这么多：满屏飞的行看不清 */
const MAX = 120;

export function useSettle(
	box: RefObject<HTMLElement | null>,
	order: string,
): void {
	const last = useRef<Map<string, number> | null>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 行序变了才量
	useLayoutEffect(() => {
		const rows = box.current?.querySelectorAll<HTMLElement>("[data-move]");
		if (!rows) return;
		const before = last.current;
		const at = new Map<string, number>();
		for (const row of rows) at.set(row.dataset.move ?? "", row.offsetTop);
		last.current = at.size > 0 ? at : null;
		if (!before || !motionAllowed()) return;
		for (const row of rows) {
			const from = before.get(row.dataset.move ?? "");
			const to = row.offsetTop;
			if (from === undefined)
				row.animate([{ opacity: 0 }, { opacity: 1 }], {
					duration: 200,
					easing: "ease-out",
				});
			else if (from !== to) {
				const dy = Math.max(-MAX, Math.min(MAX, from - to));
				// 滑动时垫上卡片的底色，跳得远的压在上面：两行交错时字不会叠在一起
				const on = {
					backgroundColor: "var(--panel)",
					zIndex: Math.abs(from - to) > row.offsetHeight * 1.5 ? 2 : 1,
				};
				row.animate(
					[
						{ ...on, transform: `translateY(${dy}px)` },
						{ ...on, transform: "none" },
					],
					{ duration: 260, easing: EASE },
				);
			}
		}
	}, [box, order]);
}
