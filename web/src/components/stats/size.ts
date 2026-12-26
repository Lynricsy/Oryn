/**
 * 统计页按内容区的实际宽度排版，不看窗口宽度：侧栏开着的窄窗与手机该用同一种版式。
 * 与类名里的容器断点一致：`s` = `@max-xl`（不足 576px），`l` = `@4xl`（896px 起）。
 */
import { createContext, useContext } from "react";

export type StatsSize = "s" | "m" | "l";

export function statsSize(width: number): StatsSize {
	return width < 576 ? "s" : width < 896 ? "m" : "l";
}

export const StatsSizeContext = createContext<StatsSize>("l");

export function useStatsSize(): StatsSize {
	return useContext(StatsSizeContext);
}
