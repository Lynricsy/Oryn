/** 用量页顶上的四个数：估算花费、Token、请求、缓存命中率。前三个点一下就把整页换成按它看。 */

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useModelCatalog } from "../../../api/model-catalog-queries";
import type { UsageStat, UsageStats } from "../../../api/stats-queries";
import { SparkBars } from "../../charts/Spark";
import { InfoTip } from "../../ui/InfoTip";
import { Figure } from "../Figure";
import {
	formatChange,
	formatRatio,
	groupName,
	metricOf,
	OTHER_KEY,
	statCost,
	statCount,
	tokensOf,
	unpricedKey,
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
	/** 这段时间的花费一点都算不出来：原因 */
	noPrice: "noPrice" | "unknown" | undefined;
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
	// 两种都有时只写 token 的，次数看提示里的模型名：一行放不下两个数
	const unpriced = models?.unpricedTokens
		? t("stats.fig.unpriced", { v: statCount(models.unpricedTokens) })
		: models?.unpricedRequests
			? t("stats.fig.unpricedTimes", { n: statCount(models.unpricedRequests) })
			: "";
	const free = (models?.groups ?? []).filter(
		(g) => g.key !== OTHER_KEY && (g.unknownCostErrors || unpricedKey([g])),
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
						{unpriced && (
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
				value={noPrice ? t(`stats.fig.none.${noPrice}`) : statCost(cur.costUsd)}
				muted={noPrice !== undefined}
				foot={
					!noPrice && (
						<>
							{cur.requests > 0 && (
								// 放不下时先收它，没有标价的那句要看得全
								<span
									className={
										unpriced && !compact ? "@4xl:@max-[66rem]:hidden" : ""
									}
								>
									{t("stats.fig.perRequest", {
										v: statCost(cur.costUsd / cur.requests),
									})}
									{!compact && " · "}
								</span>
							)}
							{!compact && (unpriced || per(cur.costUsd, statCost))}
						</>
					)
				}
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
