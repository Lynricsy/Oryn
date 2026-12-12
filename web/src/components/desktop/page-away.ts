/**
 * 页面转入后台多久后断开桌面连接（Desktop 面板与对话里的实时预览卡共用）。
 * 单独成模块：预览卡在首屏的线程页里，不能为了这一个 hook 把按需加载的 Desktop 面板拉进首屏。
 */
import { useEffect, useState } from "react";

/** 页面转入后台多久后断开。 */
export const AWAY_MS = 60_000;

/** 页面在后台满 `ms` 后为真；回到前台立即为假。挂载时已在后台则直接为真。 */
export function usePageAway(ms: number): boolean {
	const [away, setAway] = useState(
		() => document.visibilityState !== "visible",
	);
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const onChange = () => {
			clearTimeout(timer);
			if (document.visibilityState === "visible") setAway(false);
			else timer = setTimeout(() => setAway(true), ms);
		};
		document.addEventListener("visibilitychange", onChange);
		return () => {
			clearTimeout(timer);
			document.removeEventListener("visibilitychange", onChange);
		};
	}, [ms]);
	return away;
}
