/** 用量页顶上的四个数：估算花费、Token、请求、缓存命中率。前三个点一下就把整页换成按它看。 */

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useModelCatalog } from "../../../api/model-catalog-queries";
import type { UsageStat, UsageStats } from "../../../api/stats-queries";
import { SparkBars } from "../../charts/Spark";
import { InfoTip } from "../../ui/InfoTip";
import { Icon, type IconName } from "../../ui/icons";
import {
	formatChange,
	formatRatio,
	groupName,
	metricOf,
	OTHER_KEY,
	statCost,
	statCount,
	tokensOf,
} from "../format";
import { Swatch } from "../StatsCard";
import { useStatsSize } from "../size";
import type { Grain, MetricKey } from "../statsParams";

/** 缓存省下的钱：读缓存与重新输入的差价，减去写缓存多付的部分；没有价格的模型不算。 */
export function cacheSavings(
	groups: readonly UsageStat[],
	price: (
		model: string,
	) => { input?: number; cacheRead?: number; cacheWrite?: number } | undefined,
): number {
	let usd = 0;
	for (const g of groups) {
		const p = g.key === OTHER_KEY ? undefined : price(g.key);
		if (!p?.input) continue;
		usd += g.cacheReadTokens * (p.input - (p.cacheRead ?? p.input));
		if (p.cacheWrite) usd -= g.cacheWriteTokens * (p.cacheWrite - p.input);
	}
	return usd / 1e6;
}

function Figure({
	name,
	icon,
	label,
	tip,
	corner,
	value,
	aside,
	foot,
	pressed,
	onClick,
	children,
}: {
	name: string;
	icon: IconName;
	label: string;
	tip?: ReactNode;
	corner?: ReactNode;
	value: string;
	/** 大数字同一行的右端 */
	aside?: ReactNode;
	foot?: string;
	pressed?: boolean;
	onClick?: () => void;
	children: ReactNode;
}): ReactNode {
	return (
		<div
			data-testid={`kpi-${name}`}
			className={`relative flex h-[150px] min-w-0 flex-col rounded-2xl px-4 py-3 transition-[background-color,box-shadow] duration-150 ${pressed ? "bg-[var(--stats-picked)]" : "shadow-[inset_0_0_0_1px_var(--line)] has-[>button:hover]:bg-raised"}`}
		>
			{onClick && (
				<button
					type="button"
					aria-label={`${label} ${value}`}
					aria-pressed={pressed}
					data-metric={name}
					onClick={onClick}
					className="absolute inset-0 rounded-2xl"
				/>
			)}
			<div className="pointer-events-none relative flex h-[18px] items-center gap-1.5 text-xs">
				<Icon
					name={icon}
					size={14}
					className={`shrink-0 @max-[22rem]:hidden ${pressed ? "text-fg" : "text-faint"}`}
				/>
				<span
					className={`truncate ${pressed ? "font-medium text-fg" : "text-muted"}`}
				>
					{label}
				</span>
				{tip && <span className="pointer-events-auto flex">{tip}</span>}
				<span className="ml-auto shrink-0 text-[11px] text-faint">
					{corner}
				</span>
			</div>
			<p className="pointer-events-none mt-[3px] flex items-baseline justify-between whitespace-nowrap font-semibold text-[25px] leading-[31px] tracking-[-0.018em]">
				{value}
				{aside}
			</p>
			<div className="pointer-events-none flex min-h-0 flex-1 flex-col justify-end pb-1.5">
				{children}
			</div>
			{foot && (
				<p className="pointer-events-none truncate text-faint text-xs">
					{foot}
				</p>
			)}
		</div>
	);
}

export function Figures({
	total,
	models,
	noPrice,
	metric,
	grain,
	elapsed,
	counted,
	vs,
	live,
	onMetric,
}: {
	/** `groupBy=total`，带逐桶与前一段 */
	total: UsageStats;
	/** `groupBy=model` */
	models: UsageStats | undefined;
	/** 这段时间用的全是没有标价的模型 */
	noPrice: boolean;
	metric: MetricKey;
	grain: Grain;
	/** 已经开始的桶数 */
	elapsed: number;
	/** 算平均用的桶数 */
	counted: number;
	/** 「比之前 30 天」；没有可比的前一段时为说明或空 */
	vs: string;
	/** 最后一个桶还没过完 */
	live: boolean;
	onMetric: (m: MetricKey) => void;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const catalog = useModelCatalog();
	const cur = total.total;
	const prev = total.previous?.total;
	const points = (total.series ?? []).slice(0, elapsed);
	const per = (v: number, f: (n: number) => string) =>
		t(`stats.perUnit.${grain}`, { v: f(v / counted) });
	const corner = (m: MetricKey) => {
		const change = prev && formatChange(metricOf(m, cur), metricOf(m, prev));
		if (!prev) return compact ? "" : vs;
		return (
			change && (
				<>
					{!compact && `${vs} `}
					<b className="font-medium text-fg">{change}</b>
				</>
			)
		);
	};
	const spark = (m: MetricKey) => (
		<SparkBars
			values={points.map((p) => metricOf(m, p.total))}
			height={36}
			strong={metric === m}
			highlight={live ? points.length - 1 : undefined}
		/>
	);
	const tokens = tokensOf(cur);
	const unpriced = models?.unpricedTokens ?? 0;
	const free = (models?.groups ?? []).filter(
		(g) => g.key !== OTHER_KEY && g.costUsd === 0 && tokensOf(g) > 0,
	);
	const prompt = cur.cacheReadTokens + cur.cacheWriteTokens + cur.inputTokens;
	const saved = cacheSavings(
		models?.groups ?? [],
		(key) => catalog.data?.models.find((m) => m.selector === key)?.cost,
	);
	// 手机上标题那一行放不下
	const savedText = saved > 0 && (
		<span className="font-normal text-[11px] text-ok tracking-normal">
			{t("stats.fig.saved", { v: statCost(saved) })}
		</span>
	);
	const mix = [
		["read", cur.cacheReadTokens, "--viz-1"],
		["write", cur.cacheWriteTokens, "--viz-6"],
		["input", cur.inputTokens, "--viz-3"],
		["output", cur.outputTokens, "--viz-4"],
	] as const;
	return (
		<div className="grid grid-cols-2 gap-3 @4xl:grid-cols-4">
			<Figure
				name="cost"
				icon="coin"
				label={t("stats.fig.cost")}
				tip={
					<InfoTip label={t("stats.fig.hintLabel")}>
						<p>{t("stats.fig.costHint")}</p>
						{unpriced > 0 && (
							<p className="mt-1.5">
								{t("stats.fig.unpricedHint", {
									names: free
										.map((g) => groupName("model", g, t).name)
										.join("、"),
								})}
							</p>
						)}
					</InfoTip>
				}
				corner={noPrice ? undefined : corner("cost")}
				value={noPrice ? t("stats.detail.noPrice") : statCost(cur.costUsd)}
				foot={[
					cur.requests > 0 &&
						!noPrice &&
						t("stats.fig.perRequest", {
							v: statCost(cur.costUsd / cur.requests),
						}),
					!compact &&
						!noPrice &&
						(unpriced > 0
							? t("stats.fig.unpriced", { v: statCount(unpriced) })
							: per(cur.costUsd, statCost)),
				]
					.filter(Boolean)
					.join(" · ")}
				pressed={metric === "cost"}
				onClick={noPrice ? undefined : () => onMetric("cost")}
			>
				{!noPrice && spark("cost")}
			</Figure>
			<Figure
				name="tokens"
				icon="stack"
				label={t("stats.fig.tokens")}
				corner={corner("tokens")}
				value={statCount(tokens)}
				foot={per(tokens, statCount)}
				pressed={metric === "tokens"}
				onClick={() => onMetric("tokens")}
			>
				{spark("tokens")}
			</Figure>
			<Figure
				name="requests"
				icon="paperPlane"
				label={t("stats.fig.requests")}
				corner={corner("requests")}
				value={statCount(cur.requests)}
				foot={[
					per(cur.requests, (n) => t("stats.fig.times", { v: statCount(n) })),
					!compact &&
						cur.requests > 0 &&
						t("stats.fig.tokensPer", { v: statCount(tokens / cur.requests) }),
				]
					.filter(Boolean)
					.join(" · ")}
				pressed={metric === "requests"}
				onClick={() => onMetric("requests")}
			>
				{spark("requests")}
			</Figure>
			<Figure
				name="cache"
				icon="database"
				label={t("stats.fig.cache")}
				corner={!compact && savedText}
				aside={compact && savedText}
				value={formatRatio(cur.cacheReadTokens, prompt)}
			>
				<dl className="mb-2.5 grid grid-cols-2 gap-x-3 gap-y-1 whitespace-nowrap text-[11px]">
					{mix.map(([k, v, color]) => (
						<div key={k} className="flex items-center gap-1">
							<Swatch color={color} />
							<dt className="text-faint">{t(`stats.fig.${k}`)}</dt>
							<dd className="m-0 ml-auto font-medium text-muted">
								{statCount(v)}
							</dd>
						</div>
					))}
				</dl>
				<span aria-hidden className="flex h-1.5 gap-px">
					{tokens === 0 && <i className="flex-1 rounded-full bg-inset" />}
					{(tokens > 0 ? mix : []).map(([k, v, color]) => (
						<i
							key={k}
							className="min-w-0.5 rounded-[2px] transition-[flex-grow] duration-300 first:rounded-l-full last:rounded-r-full"
							style={{
								flex: `${v / tokens} 0 0`,
								background: `var(${color})`,
							}}
						/>
					))}
				</span>
			</Figure>
		</div>
	);
}
