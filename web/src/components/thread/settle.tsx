/**
 * 信息面板里子 agent / 后台任务分组的「自动收起」：条目结束后静置 `SETTLE_MS` 没有新动静，就从列表里收进
 * 分组末尾的折叠行（「已结束 N 个」，点开再看）；运行中的与刚结束的照常列出。
 *
 * 结束时刻的取法：数据带了最后活动时刻（后台任务的 `endedAt`、子 agent 的帧 / 快照时刻）就每次都按它算，复活后
 * 再结束、哪怕面板当时没挂载也会重新冒出来；没有时，本页看着它从运行变成结束的记为看到的那一刻，
 * 第一次看到时就已结束的（刷新、冷加载、存档）记为很久以前，直接收起。重新运行（复活）的条目随时照常列出。
 */
import { type ReactNode, useEffect, useReducer } from "react";
import { useTranslation } from "react-i18next";
import type { StoreApi } from "zustand";
import { getThreadStore, type ThreadStore } from "../../state/stores";
import { Icon } from "../ui/icons";

/** 已结束的条目静置这么久后收起。 */
export const SETTLE_MS = 60_000;

export interface SettleItem {
	key: string;
	/** 运行中或排队中。 */
	active: boolean;
	/** 数据自带的最后活动时刻（epoch ms）。 */
	endedAt?: number;
}

interface SettleScope {
	/** 看到过处于活动状态、还没结束的条目。 */
	active: Set<string>;
	/** 没有数据时刻的已结束条目：本页记下的结束时刻。 */
	ended: Map<string, number>;
}

/**
 * 以线程 store 为键、分组名再分：面板重挂载、切走线程再回来都接着算，不让收起的条目重新冒出来；
 * store 被 LRU 淘汰或丢弃后随之回收（与 `jobs-hooks` 的合成槽位同一做法）。
 */
const scopes = new WeakMap<StoreApi<ThreadStore>, Map<string, SettleScope>>();

function scopeOf(threadId: string, group: string): SettleScope {
	const store = getThreadStore(threadId);
	let groups = scopes.get(store);
	if (!groups) {
		groups = new Map();
		scopes.set(store, groups);
	}
	let scope = groups.get(group);
	if (!scope) {
		scope = { active: new Set(), ended: new Map() };
		groups.set(group, scope);
	}
	return scope;
}

/** 已静置（结束超过 `SETTLE_MS`）的条目 key；还有没到点的条目时到点重渲染一次。 */
export function useSettled(
	threadId: string,
	group: "jobs" | "subagents",
	items: readonly SettleItem[],
): ReadonlySet<string> {
	const [, bump] = useReducer((n: number) => n + 1, 0);
	const scope = scopeOf(threadId, group);
	const now = Date.now();
	const settled = new Set<string>();
	let next: number | undefined;
	for (const item of items) {
		if (item.active) {
			// 同一 key 重新运行（复用的 id、复活）：之前记下的结束时刻作废
			scope.active.add(item.key);
			scope.ended.delete(item.key);
			continue;
		}
		let at =
			item.endedAt !== undefined
				? Math.min(item.endedAt, now)
				: scope.ended.get(item.key);
		if (at === undefined) {
			at = scope.active.has(item.key) ? now : 0;
			scope.ended.set(item.key, at);
			scope.active.delete(item.key);
		}
		const due = at + SETTLE_MS;
		if (due <= now) settled.add(item.key);
		else if (next === undefined || due < next) next = due;
	}
	useEffect(() => {
		if (next === undefined) return;
		const timer = setTimeout(bump, Math.max(0, next - Date.now()));
		return () => clearTimeout(timer);
	}, [next]);
	return settled;
}

/** 分组末尾的折叠行：收起时报已结束的条数，展开后可再收起。 */
export function SettledFold({
	lead,
	count,
	open,
	onToggle,
}: {
	/** 行首的小图标或头像 */
	lead?: ReactNode;
	count: number;
	open: boolean;
	onToggle: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			aria-expanded={open}
			onClick={onToggle}
			className="mt-px flex min-h-9 w-full items-center gap-2.5 rounded-md px-2 pointer-coarse:min-h-11 text-left text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-muted"
		>
			{lead}
			{open ? t("panel.settledHide") : t("panel.settledShow", { n: count })}
			<Icon
				name="chevronRight"
				size={12}
				aria-hidden
				className={`-ml-1 transition-[rotate] duration-150 motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
			/>
		</button>
	);
}
