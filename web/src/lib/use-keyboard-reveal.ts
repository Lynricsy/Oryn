/**
 * 软键盘弹出后，把 `ref` 里正在写的输入框滚到键盘上面（留多少由它的 `scroll-margin-bottom` 定），再把被系统推走的页面归位。
 * iOS 会平移整个页面去露出输入框，贴底的条跟着离开键盘；滚动区自己让出键盘（`pb-page`）时不需要那段平移。
 */
import { type RefObject, useEffect } from "react";
import { settleViewport } from "./viewport";

export function useKeyboardReveal(ref: RefObject<HTMLElement | null>): void {
	useEffect(() => {
		const vv = window.visualViewport;
		if (!vv) return;
		let last = vv.height;
		// 排在 `installViewportTracking` 之后听：那时 `--kb-inset` 已经写好
		const onResize = () => {
			const shrunk = vv.height < last;
			last = vv.height;
			const at = document.activeElement;
			if (!shrunk || !at || !ref.current?.contains(at)) return;
			at.scrollIntoView?.({ block: "nearest" });
			settleViewport(window);
		};
		vv.addEventListener("resize", onResize);
		return () => vv.removeEventListener("resize", onResize);
	}, [ref]);
}
