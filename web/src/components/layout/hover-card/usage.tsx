/**
 * 悬停卡片里的用量：线程给累计值（一行事实），项目 / 空间 / Bot 给近 7 天的合计与每日柱条。
 * 口径与统计页一致（成本已含子 agent，token 是四类之和）。卡片弹出时才取数，取数期间先占好位置，数到了卡片不跳动。
 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useThreadUsage } from "../../../api/queries";
import { type UsageStat, useUsageStats } from "../../../api/stats-queries";
import { useSharedClock } from "../../../lib/clock";
import { formatCost, formatTokens } from "../../../lib/format";
import { metricOf, tokensOf } from "../../stats/format";
import { daysWindow } from "../../stats/statsParams";

/** 还没取到（或取不到）时的占位。 */
const PENDING = "—";

/** 成本 · token · 回合；为 0 的项略去（没有定价的模型只有 token）。 */
function usageText(t: TFunction, s: UsageStat | null): string {
	const tokens = s ? tokensOf(s) : 0;
	const parts = s
		? [
				s.costUsd > 0 && formatCost(s.costUsd),
				tokens > 0 && t("hoverCard.tokens", { tokens: formatTokens(tokens) }),
				s.turns > 0 && t("hoverCard.turns", { count: s.turns }),
			].filter((p) => p !== false)
		: [];
	return parts.join(" · ") || t("hoverCard.noUsage");
}

/** 一条线程从创建到现在的用量。 */
export function ThreadUsage({
	id,
	since,
}: {
	id: string;
	since: number;
}): ReactNode {
	const { t } = useTranslation();
	const { data } = useThreadUsage(id, since);
	return (
		<span className="tabular-nums">
			{data === undefined ? PENDING : usageText(t, data)}
		</span>
	);
}

const DAYS = 7;

/** 近 7 天（含今天）的用量。Bot 传它主对话的线程。 */
export function WeekUsage({
	title,
	...scope
}: {
	title: string;
	project?: string;
	space?: string;
	thread?: string;
}): ReactNode {
	const { t } = useTranslation();
	const { from, to, tz } = daysWindow(DAYS, useSharedClock(60_000));
	const { data } = useUsageStats({ from, to, tz, groupBy: "day", ...scope });
	// 没有定价时成本全为 0，柱条改按 token 画
	const metric = data && data.total.costUsd > 0 ? "cost" : "tokens";
	const values =
		data?.groups.map((g) => metricOf(metric, g)) ??
		new Array<number>(DAYS).fill(0);
	const top = Math.max(...values);
	return (
		<div className="flex flex-col gap-1.5" data-testid="week-usage">
			<div className="flex items-baseline justify-between gap-3 text-2xs">
				<span className="shrink-0 text-faint">{title}</span>
				<span className="min-w-0 truncate text-muted tabular-nums">
					{data ? usageText(t, data.total) : PENDING}
				</span>
			</div>
			<div aria-hidden className="flex h-6 items-end gap-1">
				{values.map((v, i) => (
					<span
						// biome-ignore lint/suspicious/noArrayIndexKey: 固定 7 天，位置就是身份
						key={i}
						className={`min-h-0.5 flex-1 rounded-[2px] ${
							v === 0
								? "bg-fg/10"
								: i === values.length - 1
									? "bg-fg/60"
									: "bg-fg/25"
						}`}
						style={{ height: top > 0 ? `${(v / top) * 100}%` : 0 }}
					/>
				))}
			</div>
		</div>
	);
}
