import { type RefObject, useEffect, useRef } from "react";

/**
 * 元素进入可视区（含各层滚动容器的裁剪）时调用 `onReach`。`key` 变化（新的一页到了）时重新观察：
 * 元素仍在可视区里会立刻再触发一次，短列表能一直加载到填满或到底。没有 IntersectionObserver（测试环境）时不做事。
 */
export function useReachVisible(
	onReach: () => void,
	enabled: boolean,
	key: number,
): RefObject<HTMLDivElement | null> {
	const ref = useRef<HTMLDivElement | null>(null);
	const latest = useRef(onReach);
	latest.current = onReach;
	// biome-ignore lint/correctness/useExhaustiveDependencies: key 变化（新的一页到了）时要重新观察，让仍可见的元素再触发一次
	useEffect(() => {
		const el = ref.current;
		if (!enabled || !el || typeof IntersectionObserver === "undefined") return;
		const io = new IntersectionObserver((entries) => {
			if (entries.some((e) => e.isIntersecting)) latest.current();
		});
		io.observe(el);
		return () => io.disconnect();
	}, [enabled, key]);
	return ref;
}
