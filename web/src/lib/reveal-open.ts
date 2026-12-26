/**
 * 定位到某一行时自动展开：Transcript 给被定位的行（查找命中、命令面板的对话命中、密钥扫描的「定位」）置真。
 * 行里会把正文收起来的部件用 `useRevealOpen(open)` 登记怎么展开，不需要知道是谁在定位。
 */
import { createContext, useContext, useEffect, useRef } from "react";

export const RowRevealedContext = createContext(false);

/** 所在的转录行被定位到时调用 `open`；挂载时已在定位中也算。 */
export function useRevealOpen(open: () => void): void {
	const revealed = useContext(RowRevealedContext);
	const latest = useRef(open);
	latest.current = open;
	useEffect(() => {
		if (revealed) latest.current();
	}, [revealed]);
}
