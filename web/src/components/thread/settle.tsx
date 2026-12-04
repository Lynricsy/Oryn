/**
 * 信息面板里子 agent / 后台任务分组的「自动收起」：条目结束后静置 `SETTLE_MS` 没有新动静，就从列表里收进
 * 分组末尾的折叠行（「已结束 N 个」，点开再看）；运行中的与刚结束的照常列出。
 *
 * 结束时刻的取法：数据自带结束时刻（后台任务的 `endedAt`）时用它；否则本页看着它从运行变成结束的，记为看到的那一刻；
 * 第一次看到时就已结束的（刷新、冷加载、存档）记为很久以前，直接收起。
 */
import { type ReactNode, useEffect, useReducer } from "react";
import { useTranslation } from "react-i18next";

/** 已结束的条目静置这么久后收起。 */
export const SETTLE_MS = 60_000;

export interface SettleItem {
	key: string;
	/** 运行中或排队中。 */
	active: boolean;
	/** 数据自带的结束时刻（epoch ms）。 */
	endedAt?: number;
}

interface SettleScope {
	/** 看到过处于活动状态、还没结束的条目。 */
	active: Set<string>;
	/** 已结束条目的结束时刻。 */
	ended: Map<string, number>;
}

/** 以「线程 + 分组」为键：面板重挂载、切走线程再回来都接着算，不让收起的条目重新冒出来。 */
const scopes = new Map<string, SettleScope>();

function scopeOf(key: string): SettleScope {
	let scope = scopes.get(key);
	if (!scope) {
		scope = { active: new Set(), ended: new Map() };
		scopes.set(key, scope);
	}
	return scope;
}

/** 已静置（结束超过 `SETTLE_MS`）的条目 key；还有没到点的条目时到点重渲染一次。 */
export function useSettled(
	scopeKey: string,
	items: readonly SettleItem[],
): ReadonlySet<string> {
	const [, bump] = useReducer((n: number) => n + 1, 0);
	const scope = scopeOf(scopeKey);
	const now = Date.now();
	const settled = new Set<string>();
	let next: number | undefined;
	for (const item of items) {
		if (item.active) {
			// 同一 key 重新运行（复用的 id）：之前的结束时刻作废
			scope.active.add(item.key);
			scope.ended.delete(item.key);
			continue;
		}
		let at = scope.ended.get(item.key);
		if (at === undefined) {
			at =
				item.endedAt !== undefined
					? Math.min(item.endedAt, now)
					: scope.active.has(item.key)
						? now
						: 0;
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
	count,
	open,
	onToggle,
}: {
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
			className="mx-1.5 mt-px flex h-8 w-[calc(100%-12px)] items-center rounded-md px-2 text-left text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-muted"
		>
			{open ? t("panel.settledHide") : t("panel.settledShow", { n: count })}
		</button>
	);
}
