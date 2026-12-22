/**
 * 侧栏行与悬停卡片之间的约定：行把「我是什么」写在 `data-hc` 上（`<种类>:<id>`），宿主按事件委托找最近的一行。
 * 行自己不挂状态与定时器，长列表里多一个属性没有渲染开销。
 */
const KINDS = [
	"thread",
	/** id 是 `<线程 id>/<子 agent id>` */
	"subagent",
	"project",
	"space",
	"schedule",
	"bot",
	"room",
] as const;
export type HoverKind = (typeof KINDS)[number];

export interface HoverTarget {
	kind: HoverKind;
	id: string;
}

export const HOVER_ROW = "[data-hc]";

/** 行上的标记；展开到行的可点元素上。 */
export function hoverCard(kind: HoverKind, id: string): { "data-hc": string } {
	return { "data-hc": `${kind}:${id}` };
}

export function hoverTargetOf(row: HTMLElement): HoverTarget | null {
	const raw = row.dataset.hc ?? "";
	const at = raw.indexOf(":");
	const kind = KINDS.find((k) => k === raw.slice(0, at));
	return kind ? { kind, id: raw.slice(at + 1) } : null;
}
