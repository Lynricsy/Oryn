/**
 * 拦下返回手势 / 浏览器后退：`active` 期间压入一条带标记的历史记录，后退弹出它时重新压回并调用 `onBack`，
 * 由调用方决定是否离开（做法同 `SinkLayout` 的侧栏标记）。停用或卸载时标记仍在栈顶就弹掉；已因导航被盖住的不动。
 * 拦的是整页而不是弹窗时，确认后调用返回的函数，真正退回上一页。
 */
import { useCallback, useEffect, useRef } from "react";

const BACK_MARK = "orynBackGuard";

function marked(): boolean {
	const st = window.history.state as Record<string, unknown> | null;
	return !!st && st[BACK_MARK] === true;
}

function push() {
	window.history.pushState(
		{ ...(window.history.state ?? {}), [BACK_MARK]: true },
		"",
	);
}

/** `leave` 之后等历史记录退完的上限；前面没有页面可退时，过后恢复拦截。 */
const LEAVE_MS = 1000;

export function useBackGuard(active: boolean, onBack: () => void): () => void {
	const onBackRef = useRef(onBack);
	onBackRef.current = onBack;
	const leaving = useRef(false);
	useEffect(() => {
		if (!active) return;
		if (!marked()) push();
		const onPop = () => {
			if (marked() || leaving.current) return;
			push();
			onBackRef.current();
		};
		window.addEventListener("popstate", onPop);
		return () => {
			window.removeEventListener("popstate", onPop);
			if (marked()) window.history.back();
		};
	}, [active]);
	return useCallback(() => {
		leaving.current = true;
		setTimeout(() => {
			leaving.current = false;
		}, LEAVE_MS);
		// 标记与它下面的本页各一条
		window.history.go(-2);
	}, []);
}
