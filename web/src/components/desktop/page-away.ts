/**
 * 页面转入后台多久后断开桌面连接（Desktop 面板与对话里的实时预览卡共用）。
 * 单独成模块：预览卡在首屏的线程页里，不能为了这一个 hook 把按需加载的 Desktop 面板拉进首屏。
 */
import { useEffect, useState } from "react";
import { host } from "../../lib/host";

/** 页面转入后台多久后断开。 */
export const AWAY_MS = 60_000;

/**
 * 页面在后台满 `ms` 后为真；回到前台立即为假。挂载时已在后台则直接为真。
 * 「后台」按宿主判断：标签页不可见，或桌面壳的窗口隐藏 / 最小化。
 */
export function usePageAway(ms: number): boolean {
	const [away, setAway] = useState(() => !host.isForeground());
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let foreground = host.isForeground();
		const onChange = () => {
			// 壳的窗口事件与标签页的 visibilitychange 可能先后各触发一次：状态没变时不重置计时
			const now = host.isForeground();
			if (now === foreground) return;
			foreground = now;
			clearTimeout(timer);
			if (now) setAway(false);
			else timer = setTimeout(() => setAway(true), ms);
		};
		const off = host.onForegroundChange(onChange);
		return () => {
			clearTimeout(timer);
			off();
		};
	}, [ms]);
	return away;
}
