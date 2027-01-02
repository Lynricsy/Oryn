/**
 * 拖动排序时松手会落在哪（纯函数）：先找离指针最近的一列，再按各行的中线定插在谁前面。
 * 一列、两列都适用；两列时先排满左边一列再排右边，和「上移」「下移」的方向一致。
 */
export interface RowBox {
	left: number;
	right: number;
	top: number;
	bottom: number;
}

export interface DropSlot {
	/** 插在第几个前面（0 到行数） */
	slot: number;
	/** 落点线画在哪一行的哪一边 */
	row: number;
	edge: "before" | "after";
}

export function dropSlot(
	rows: readonly RowBox[],
	x: number,
	y: number,
): DropSlot | null {
	const away = (r: RowBox) => Math.max(r.left - x, x - r.right, 0);
	let near: RowBox | undefined;
	for (const r of rows) if (!near || away(r) < away(near)) near = r;
	if (!near) return null;
	let last = -1;
	for (const [i, r] of rows.entries()) {
		if (Math.abs(r.left - near.left) > 1) continue;
		if (y < (r.top + r.bottom) / 2) return { slot: i, row: i, edge: "before" };
		last = i;
	}
	return { slot: last + 1, row: last, edge: "after" };
}
