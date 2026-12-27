/** 右侧栏开合后，原来的焦点若已不在（按钮卸载，或在盖住的那一面里），交给露出来的那一面。 */
import { type RefObject, useEffect, useRef } from "react";

export function useRailFocus(
	shown: boolean,
	chat: RefObject<HTMLElement | null>,
	side: RefObject<HTMLElement | null>,
): void {
	const was = useRef(shown);
	useEffect(() => {
		if (was.current === shown) return;
		was.current = shown;
		const at = document.activeElement;
		if (at && at !== document.body && !at.closest("[inert],[hidden]")) return;
		const move = () => {
			const el = shown
				? (side.current?.querySelector<HTMLElement>(
						"[role=tab][aria-selected=true]",
					) ??
					side.current?.querySelector<HTMLElement>(
						"[data-testid=rail-collapse],[data-testid=rail-to-chat]",
					))
				: chat.current?.querySelector<HTMLElement>("[data-testid=rail-toggle]");
			el?.focus({ preventScroll: true });
			// 还藏着的元素拿不到焦点
			return el != null && document.activeElement === el;
		};
		if (move()) return;
		// 侧栏带进场动画时晚一次渲染才露出来
		const id = setTimeout(move);
		return () => clearTimeout(id);
	}, [shown, chat, side]);
}
