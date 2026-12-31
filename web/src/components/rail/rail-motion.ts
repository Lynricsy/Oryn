/** 手机上侧栏是盖住对话的一整页：换页签、返回对话时的短过渡（样式在 `rail.css`）。 */
import { useEffect, useState } from "react";
import { backByHistory } from "../../lib/back-guard";
import { useNativePage } from "../layout/PageHeader";

/** 换页签那段过渡放完（最长 0.3 秒）之后。 */
const SWAPPED_MS = 400;

/**
 * 换了一页才让新的一页淡入：栏刚露出来时有整页的过渡，两层叠着头几帧是空白。
 * 过后就摘掉，栏收起再露出来时不重放。不等 animationend：放到一半收起侧栏时它不会来。
 */
export function useSwap(id: string): boolean {
	const [s, set] = useState({ id, on: false });
	if (s.id !== id) set({ id, on: true });
	useEffect(() => {
		if (!s.on) return;
		const timer = setTimeout(() => set({ ...s, on: false }), SWAPPED_MS);
		return () => clearTimeout(timer);
	}, [s]);
	return s.on;
}

/**
 * 点返回回到对话时，对话从左边移回来，和打开侧栏的方向相反。返回对话那一面的类名。`place`：哪一条对话，换了一条不算返回。
 * 系统的返回手势自己有动画，iOS 原生页头按网页里的位置对齐，这两种都不动。
 */
export function useReturnMotion(
	covered: boolean,
	page: boolean,
	place = "",
): string {
	const native = useNativePage();
	const [s, set] = useState({ covered, place, back: false });
	if (s.covered === covered) return s.back ? "rail-return" : "";
	const back =
		!covered && page && !native && s.place === place && !backByHistory();
	set({ covered, place, back });
	return back ? "rail-return" : "";
}
