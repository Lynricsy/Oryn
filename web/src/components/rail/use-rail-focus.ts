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
		(shown
			? side.current?.querySelector<HTMLElement>(
					"[role=tab][aria-selected=true]",
				)
			: chat.current?.querySelector<HTMLElement>("[data-testid=rail-toggle]")
		)?.focus({ preventScroll: true });
	}, [shown, chat, side]);
}
