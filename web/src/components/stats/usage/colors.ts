/** 分类色的分配：同一项在换时间范围、换指标时保持同一个颜色，同屏的几项不撞色。 */
import { useRef } from "react";
import { OTHER_KEY, vizColor } from "../format";

const SLOTS = 8;

/**
 * 给 `keys`（按名次排好）分配颜色槽，优先沿用 `prev` 里已有的。返回新的分配，不改 `prev`。
 */
export function assignColors(
	prev: ReadonlyMap<string, number>,
	keys: readonly string[],
): Map<string, number> {
	const out = new Map(prev);
	const used = new Set<number>();
	const pending: string[] = [];
	for (const k of keys) {
		const slot = prev.get(k);
		if (slot !== undefined && !used.has(slot)) used.add(slot);
		else pending.push(k);
	}
	for (const k of pending) {
		let slot = 0;
		while (used.has(slot)) slot++;
		used.add(slot);
		out.set(k, slot);
	}
	return out;
}

/** 当前分组维度下「键 → CSS 变量名」；`top` 之外的一律是「其他」色。 */
export function useSeriesColors(
	dim: string,
	top: readonly string[],
): (key: string) => string {
	const store = useRef(new Map<string, Map<string, number>>());
	const slots = assignColors(store.current.get(dim) ?? new Map(), top);
	store.current.set(dim, slots);
	const shown = new Set(top);
	return (key) => {
		const slot = shown.has(key) ? slots.get(key) : undefined;
		return vizColor(slot ?? SLOTS, slot === undefined ? OTHER_KEY : key);
	};
}
