/**
 * 托盘状态（M6 计划 6.1）：由线程索引算出「待你处理 / 未读」计数与至多 5 条线程，交给壳的 `host_set_status`。
 * 只看未归档线程；`awaiting_input` 计入待处理（即使同时未读也不再计入未读）；条目先待处理后未读，各按 `updatedAt` 降序。
 * 给了 `panel`（bridge ≥ 19 的桌面壳）时另算托盘面板的分组：待你处理、未读、进行中（各至多 {@link HOST_PANEL_ITEMS} 条），
 * 前三组都为空时给最近 {@link HOST_PANEL_RECENT} 条；不给时输出与旧实现完全相同。
 */
import type { Thread } from "../api/client";
import type { HostPanelThread, HostStatus, HostStatusItem } from "./host";

export const HOST_STATUS_ITEMS = 5;
export const HOST_PANEL_ITEMS = 6;
export const HOST_PANEL_RECENT = 3;

export interface HostPanelOptions {
	/** 项目 id → 名字。 */
	projects: ReadonlyMap<string, string>;
	theme: "light" | "dark";
	accent: string;
}

export function computeHostStatus(
	threads: Thread[],
	untitled: string,
	panel?: HostPanelOptions,
): HostStatus {
	const live = threads.filter((t) => !t.archivedAt);
	const newest = (a: Thread, b: Thread) => b.updatedAt - a.updatedAt;
	const awaiting = live
		.filter((t) => t.state === "awaiting_input")
		.sort(newest);
	const unread = live
		.filter((t) => t.state !== "awaiting_input" && t.unread)
		.sort(newest);
	const title = (t: Thread) => t.title.trim() || untitled;
	const item =
		(kind: HostStatusItem["kind"]) =>
		(t: Thread): HostStatusItem => ({
			threadId: t.id,
			title: title(t),
			kind,
		});
	const status: HostStatus = {
		awaiting: awaiting.length,
		unread: unread.length,
		items: [
			...awaiting.map(item("awaiting")),
			...unread.map(item("unread")),
		].slice(0, HOST_STATUS_ITEMS),
	};
	if (!panel) return status;
	const row = (t: Thread): HostPanelThread => {
		const project = t.projectId ? panel.projects.get(t.projectId) : undefined;
		const activity = t.activity?.trim();
		return {
			threadId: t.id,
			title: title(t),
			updatedAt: t.updatedAt,
			...(project ? { project } : {}),
			...(activity ? { activity } : {}),
		};
	};
	const working = live
		.filter(
			(t) => (t.state === "working" || t.state === "provisioning") && !t.unread,
		)
		.sort(newest);
	const quiet =
		awaiting.length === 0 && unread.length === 0 && working.length === 0;
	status.panel = {
		awaiting: awaiting.slice(0, HOST_PANEL_ITEMS).map(row),
		unread: unread.slice(0, HOST_PANEL_ITEMS).map(row),
		working: working.slice(0, HOST_PANEL_ITEMS).map(row),
		recent: quiet
			? [...live].sort(newest).slice(0, HOST_PANEL_RECENT).map(row)
			: [],
		workingCount: working.length,
		theme: panel.theme,
		accent: panel.accent,
	};
	return status;
}
