/**
 * 菜单项 → 手机上的操作面板（`MenuSheet`）。菜单项只有一份，电脑的下拉与右键照旧用它；手机按 {@link PanelSpec} 重新摆：
 * 常用的三四项做大格子，其余分块，会删除东西的那一项单独放在最后。没写进 spec 的项接在后面自成一块，不会漏掉。
 */
import type { ReactNode } from "react";
import type { MenuItem } from "./primitives";

export interface PanelSpec {
	/** 对谁操作 */
	title: string;
	sub?: ReactNode;
	picture?: ReactNode;
	/** 大格子，按这个顺序；菜单里没有的跳过。`label`：格子里放得下的短说法 */
	tiles?: readonly (string | { key: string; label: string })[];
	/** 分块，每块按这个顺序 */
	groups?: readonly (readonly string[])[];
	/** 已经写进 `sub` 的说明项，不再列 */
	told?: readonly string[];
	/** 翻进子菜单（`page` 是父项的 key）后每一行的样子，如颜色前的色样 */
	row?: (page: string, item: MenuItem) => MenuItem;
}

export interface PanelBlock {
	label: string | undefined;
	items: MenuItem[];
}

export interface PanelLayout {
	tiles: MenuItem[];
	groups: PanelBlock[];
	tail: MenuItem | undefined;
}

/** 菜单项分块：同一小标题（或都没有）挨着的放进同一块，`divider` 起新的一块。 */
export function blocksOf(items: readonly MenuItem[]): PanelBlock[] {
	const out: PanelBlock[] = [];
	for (const item of items) {
		const last = out.at(-1);
		if (last && last.label === item.section && !item.divider)
			last.items.push(item);
		else out.push({ label: item.section, items: [item] });
	}
	return out;
}

export function layoutPanel(
	items: readonly MenuItem[],
	spec: Pick<PanelSpec, "tiles" | "groups" | "told">,
): PanelLayout {
	const left = new Map(items.map((i) => [i.key, i]));
	const take = (key: string): MenuItem[] => {
		const item = left.get(key);
		left.delete(key);
		return item ? [item] : [];
	};
	for (const key of spec.told ?? []) left.delete(key);
	const last = items.findLast((i) => i.danger && left.has(i.key));
	const tail = last && take(last.key)[0];
	const tiles = (spec.tiles ?? []).flatMap((x) =>
		typeof x === "string"
			? take(x).map((i) => ({ ...i }))
			: take(x.key).map((i) => ({ ...i, label: x.label })),
	);
	// 格子里的词后面不跟「…」：又短又没有下文可省
	for (const i of tiles)
		if (typeof i.label === "string") i.label = i.label.replace(/…$/, "");
	const groups: PanelBlock[] = (spec.groups ?? [])
		.map((keys) => keys.flatMap(take))
		.filter((g) => g.length > 0)
		.map((g) => ({ label: undefined, items: g }));
	groups.push(...blocksOf([...left.values()]));
	// 只剩一格时撑满一整行不像格子：放回列表
	if (tiles.length === 1)
		groups.unshift({ label: undefined, items: tiles.splice(0) });
	return { tiles, groups, tail };
}
