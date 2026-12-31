/** 统计页顶上的入口卡：既是用量 / 额度 / orb / 产出的切换，又各带一句最要紧的数。数字不随下面的筛选变。 */

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { NavLink } from "react-router";
import { useLiveOrbs } from "../../api/queries";
import {
	useOrbStats,
	useOutputStats,
	useUsageStats,
} from "../../api/stats-queries";
import { useSharedClock } from "../../lib/clock";
import { SparkBars } from "../charts/Spark";
import { Icon, type IconName } from "../ui/icons";
import { formatHours, statCost } from "./format";
import { levelOf, spanText } from "./quota/quota";
import { Rings } from "./quota/Rings";
import { type QuotaView, useQuota } from "./quota/useQuota";
import { useStatsSize } from "./size";
import {
	daysWindow,
	STATS_TABS,
	type StatsParams,
	type StatsTab,
	statsSearch,
} from "./statsParams";

const ICON: Record<StatsTab, IconName> = {
	usage: "chart",
	quota: "gauge",
	orbs: "box",
	output: "paperPlane",
};

interface Tile {
	value: string;
	unit: string;
	sub: string;
	bars?: number[];
	/** 数字要醒目：有额度不够用 */
	alert?: boolean;
	rings?: QuotaView[];
}

function useTiles(): Record<StatsTab, Tile | undefined> {
	const { t, i18n } = useTranslation();
	const { from, to, tz } = daysWindow(30, useSharedClock(60_000));
	const win = { from, to, tz };
	const usage = useUsageStats({
		...win,
		groupBy: "day",
		tools: false,
	}).data;
	const orbDays = useOrbStats({ ...win, groupBy: "day" }).data;
	const output = useOutputStats({ ...win, groupBy: "day" }).data;
	const { accounts, now } = useQuota();
	const short = (accounts ?? [])
		.flatMap((a) => a.windows)
		.filter((w) => levelOf(w) !== "ok");
	// 密钥不能用、只剩名字的不知道用了多少，不能说成「0 个快用完」
	const readable = accounts?.some((a) => !a.lost);
	const nextReset = Math.min(...(accounts ?? []).map((a) => a.nextReset));
	// 协调用的 orb 不算运行时长，也不算台数
	const running = useLiveOrbs().filter(
		(o) => o.state === "ready" && !o.coordinator,
	).length;
	return {
		usage: usage && {
			value: statCost(usage.groups.at(-1)?.costUsd ?? 0),
			unit: t("stats.tile.today"),
			sub: t("stats.tile.last30", { v: statCost(usage.total.costUsd) }),
			bars: usage.groups.map((g) => g.costUsd),
		},
		quota: accounts && {
			value: readable ? String(short.length) : "–",
			unit: readable ? t("stats.tile.short") : "",
			sub:
				accounts.length === 0
					? t("stats.tile.noAccount")
					: !readable
						? t("stats.quota.stale")
						: nextReset < Infinity
							? t("stats.tile.soonest", {
									v: spanText(nextReset - now, i18n.language, 1),
								})
							: "",
			alert: short.length > 0,
			rings: accounts
				.filter((a) => a.windows.some((w) => w.used !== undefined))
				.toSorted((a, b) => b.urgency - a.urgency)
				.slice(0, 3),
		},
		orbs: orbDays && {
			value: String(running),
			unit: t("stats.tile.running"),
			sub: t("stats.tile.runtime", {
				v: formatHours(orbDays.groups.at(-1)?.runningMs ?? 0),
			}),
			bars: orbDays.groups.slice(-10).map((g) => g.runningMs),
		},
		output: output && {
			value: String(output.groups.at(-1)?.threadsShipped ?? 0),
			unit: t("stats.tile.shipped"),
			sub: t("stats.tile.shipped30", { n: output.total.threadsShipped }),
			bars: output.groups.slice(-10).map((g) => g.threadsShipped),
		},
	};
}

export function statsTabPath(tab: StatsTab, params: StatsParams): string {
	const search = statsSearch(params);
	return `/stats/${tab}${search ? `?${search}` : ""}`;
}

export function StatsNav({
	tab,
	params,
}: {
	tab: StatsTab;
	params: StatsParams;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const tiles = useTiles();
	return (
		<nav
			aria-label={t("stats.title")}
			// 字先占够，图用剩下的；四张排一行要这么宽才放得下额度的三个圆环
			className="grid grid-cols-2 gap-2.5 @5xl:grid-cols-[1.55fr_1.45fr_0.85fr_0.85fr]"
		>
			{STATS_TABS.map((k) => {
				const on = k === tab;
				const tile = tiles[k];
				const wide = k === "usage" || k === "quota";
				return (
					<NavLink
						key={k}
						to={statsTabPath(k, params)}
						data-tile={k}
						className={`relative flex h-[112px] min-w-0 gap-3 overflow-hidden rounded-2xl px-4 py-3.5 transition-[background-color,box-shadow] duration-150 ${on ? "bg-[var(--stats-picked)]" : "shadow-[inset_0_0_0_1px_var(--line)] hover:bg-raised"}`}
					>
						<span
							className={`min-w-0 grow ${wide && !compact ? "shrink-0" : ""}`}
						>
							<span
								className={`flex h-[18px] items-center gap-1.5 text-sm ${on ? "font-medium text-fg" : "text-muted"}`}
							>
								<Icon
									name={ICON[k]}
									size={15}
									className={on ? "text-fg" : "text-faint"}
								/>
								{t(`stats.tabs.${k}`)}
								{!on && (
									<Icon name="chevronRight" size={11} className="text-faint" />
								)}
							</span>
							<span className="mt-3 flex items-baseline gap-1.5 whitespace-nowrap font-semibold text-[26px] leading-[30px] tracking-[-0.02em]">
								<span className={tile?.alert ? "text-warn-ink" : ""}>
									{tile?.value ?? "–"}
								</span>
								<small className="truncate font-normal text-muted text-xs tracking-normal">
									{tile?.unit}
								</small>
							</span>
							<span className="mt-1 block truncate text-faint text-xs">
								{tile?.sub ?? "\u00a0"}
							</span>
						</span>
						{tile?.rings && !compact && <Rings accounts={tile.rings} />}
						{tile?.bars && !compact && (
							<SparkBars
								values={tile.bars}
								height={wide ? 40 : 18}
								strong={on}
								highlight={tile.bars.length - 1}
								className={
									wide
										? "w-48 min-w-0 self-end"
										: "absolute top-3.5 right-4 w-10"
								}
							/>
						)}
					</NavLink>
				);
			})}
		</nav>
	);
}
