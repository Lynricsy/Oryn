/**
 * 首屏新建线程时的关联仓库勾选（M53）。`sel` 为 null 表示用户没动过：显示按关联的「新线程缺省挂载」，
 * 请求体不带 `linkedProjects`（由服务端取缺省挂载）；动过之后请求体带显式列表，全部取消即 `[]`（不挂）。
 */
import type { Schemas } from "../api/client";

type ProjectLink = Schemas["ProjectLink"];

/** 当前勾选的关联项目 id（按关联的顺序）：没动过取可用且缺省挂载的；显式勾选只保留仍可用的关联。 */
export function effectiveLinkedSel(
	sel: readonly string[] | null,
	links: readonly ProjectLink[],
): string[] {
	return links
		.filter(
			(l) =>
				l.available &&
				(sel === null ? l.autoMount : sel.includes(l.linkedProjectId)),
		)
		.map((l) => l.linkedProjectId);
}

/** 勾选或取消一条关联，结果是显式列表。 */
export function toggleLinkedSel(
	sel: readonly string[] | null,
	links: readonly ProjectLink[],
	linkedProjectId: string,
): string[] {
	const cur = effectiveLinkedSel(sel, links);
	const next = cur.includes(linkedProjectId)
		? cur.filter((id) => id !== linkedProjectId)
		: [...cur, linkedProjectId];
	return effectiveLinkedSel(next, links);
}

/**
 * 建线程请求体里的 `linkedProjects`：只有新 orb 的工作线程能选；没动过不带（服务端取缺省挂载）。
 * `links` 还没读到时原样发送显式勾选。
 */
export function linkedProjectsField(
	sel: readonly string[] | null,
	links: readonly ProjectLink[] | undefined,
	newOrb: boolean,
): { linkedProjects?: string[] } {
	if (!newOrb || sel === null) return {};
	return { linkedProjects: links ? effectiveLinkedSel(sel, links) : [...sel] };
}
