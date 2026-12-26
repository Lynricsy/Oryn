/** 明细：圆环加表格。分组与主图同步，颜色一致；点一行就只看这一项。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { UsageStat } from "../../../api/stats-queries";
import { Donut } from "../../charts/Donut";
import { ModelLogo } from "../../ui/ModelLogo";
import { Segmented } from "../../ui/Segmented";
import {
	formatMetric,
	formatShare,
	metricOf,
	OTHER_KEY,
	statCost,
	statCount,
	tokensOf,
} from "../format";
import { MoreButton, ROW, StatsCard, Swatch } from "../StatsCard";
import { BYS, type ByKey, type MetricKey } from "../statsParams";
import { type Named, TOP } from "./series";

const GRID = "grid grid-cols-[minmax(0,1fr)_60px_48px_36px] items-center gap-2";

export function Breakdown({
	by,
	picked,
	metric,
	groups,
	names,
	colorOf,
	hot,
	onHot,
	onBy,
	onOpen,
	dimmed,
}: {
	/** `groups` 的分组 */
	by: ByKey;
	/** 选中的分组；新数据到之前可能和 `by` 不同 */
	picked: ByKey;
	metric: MetricKey;
	/** 已按指标排好，折叠的「其他」在最后 */
	groups: UsageStat[];
	names: Map<string, Named>;
	colorOf: (key: string) => string;
	hot: string | null;
	onHot: (key: string | null) => void;
	onBy: (by: ByKey) => void;
	/** 只看这一项；用途不能筛 */
	onOpen?: (key: string) => void;
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [all, setAll] = useState(false);
	const total = groups.reduce((a, g) => a + metricOf(metric, g), 0);
	const top = groups.slice(0, TOP).filter((g) => g.key !== OTHER_KEY);
	const rest = groups.slice(top.length);
	const restValue = rest.reduce((a, g) => a + metricOf(metric, g), 0);
	const folded = rest.some((g) => g.key === OTHER_KEY);
	const shown = all ? groups : top;
	const parts = [
		...top.map((g) => ({
			key: g.key,
			value: metricOf(metric, g),
			color: colorOf(g.key),
		})),
		...(rest.length > 0
			? [{ key: OTHER_KEY, value: restValue, color: "--viz-other" }]
			: []),
	];
	const second = (cost: number, tokens: number) =>
		metric !== "tokens"
			? statCount(tokens)
			: cost === 0 && tokens > 0
				? "–"
				: statCost(cost);
	const open = (key: string) =>
		onOpen && key !== OTHER_KEY ? () => onOpen(key) : undefined;
	const hotValue = parts.find((p) => p.key === hot)?.value;
	return (
		<StatsCard
			testId="stats-breakdown"
			title={t("stats.detail.title")}
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""}`}
			action={
				<Segmented<ByKey>
					label={t("stats.by.label")}
					value={picked}
					options={BYS}
					attr="data-by"
					text={(k) => t(`stats.by.${k}`)}
					onChange={onBy}
				/>
			}
		>
			<div className="flex items-center gap-4 py-1.5">
				<Donut
					parts={parts}
					active={parts.some((p) => p.key === hot) ? hot : null}
					center={hotValue === undefined ? "" : formatShare(hotValue, total)}
					onActive={onHot}
					onOpen={(k) => open(k)?.()}
				/>
				<div className="min-w-0">
					<p className="font-semibold text-xl tracking-tight">
						{formatMetric(metric, total)}
					</p>
					<p className="text-muted text-xs">
						{t("stats.detail.count", {
							n: folded ? `${groups.length - 1}+` : groups.length,
						})}
					</p>
				</div>
			</div>
			<div className="flex flex-col text-xs">
				<div className={`${GRID} h-7 text-faint`}>
					<span>{t(`stats.by.${by}`)}</span>
					<span className="text-right">{t(`stats.metric.${metric}`)}</span>
					<span className="text-right">
						{t(
							metric === "tokens" ? "stats.metric.cost" : "stats.metric.tokens",
						)}
					</span>
					<span className="text-right">{t("stats.detail.share")}</span>
				</div>
				{shown.map((g) => {
					const n = names.get(g.key);
					const v = metricOf(metric, g);
					const onClick = open(g.key);
					const Row = onClick ? "button" : "div";
					return (
						<Row
							key={g.key}
							{...(onClick ? { type: "button" as const, onClick } : {})}
							data-group={g.key}
							title={n?.title}
							onPointerEnter={() => onHot(g.key)}
							onPointerLeave={() => onHot(null)}
							data-on={hot === g.key}
							className={`${ROW} ${GRID} min-h-8 border-border border-t text-left`}
						>
							<span className="flex min-w-0 items-center gap-1.5">
								<Swatch color={colorOf(g.key)} />
								{by === "model" && g.key !== OTHER_KEY && (
									<ModelLogo model={g.key} size={14} />
								)}
								{by === "provider" && g.key !== OTHER_KEY && (
									<ModelLogo model={`${g.key}/`} size={14} />
								)}
								<span className="min-w-0 py-1">
									<span className="block truncate text-fg text-sm">
										{n?.name}
									</span>
									{n?.extra && (
										<span className="-mt-0.5 block truncate text-[11px] text-faint">
											{n.extra}
										</span>
									)}
								</span>
							</span>
							<span className="text-right font-medium text-fg">
								{metric === "cost" && v === 0 && tokensOf(g) > 0
									? t("stats.detail.noPrice")
									: formatMetric(metric, v)}
							</span>
							<span className="text-right text-muted">
								{second(g.costUsd, tokensOf(g))}
							</span>
							<span className="text-right text-muted">
								{formatShare(v, total)}
							</span>
						</Row>
					);
				})}
				{!all && rest.length > 0 && (
					<div className={`${GRID} min-h-8 border-border border-t`}>
						<span className="flex items-center gap-1.5 text-muted text-sm">
							<Swatch color="--viz-other" />
							{t("stats.detail.rest", {
								n: folded ? `${rest.length - 1}+` : rest.length,
							})}
						</span>
						<span className="text-right font-medium text-fg">
							{formatMetric(metric, restValue)}
						</span>
						<span className="text-right text-muted">
							{second(
								rest.reduce((a, g) => a + g.costUsd, 0),
								rest.reduce((a, g) => a + tokensOf(g), 0),
							)}
						</span>
						<span className="text-right text-muted">
							{formatShare(restValue, total)}
						</span>
					</div>
				)}
			</div>
			{rest.length > 1 && (
				<MoreButton
					open={all}
					label={
						all
							? t("stats.detail.less")
							: t("stats.detail.all", { n: groups.length })
					}
					onClick={() => setAll((v) => !v)}
				/>
			)}
		</StatsCard>
	);
}
