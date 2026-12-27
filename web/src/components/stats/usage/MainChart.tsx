/** 主图：每桶一根堆叠柱。图例兼作读数：选中某一桶时，标题、图例都换成那一桶的数，图上不弹浮层。 */

import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { UsageStats } from "../../../api/stats-queries";
import { BarChart, type Bucket } from "../../charts/BarChart";
import {
	type ChartSeries,
	type Selection,
	useOutsideDismiss,
} from "../../charts/StackedBars";
import { ModelLogo } from "../../ui/ModelLogo";
import { Button, IconButton } from "../../ui/primitives";
import { axisMetric, dayText, formatMetric, rangeText } from "../format";
import { StatsCard, Swatch } from "../StatsCard";
import { useStatsSize } from "../size";
import type { Grain, MetricKey } from "../statsParams";
import type { Named } from "./series";

/** 桶的标签：日 `12/17`、今天写「今天」；周写首尾；小时写钟点。 */
export function bucketsOf(
	points: readonly { key: string; start: number }[],
	to: number,
	grain: Grain,
	now: number,
	lng: string,
	today: string,
): Bucket[] {
	const hour = new Intl.DateTimeFormat(lng, {
		hour: "2-digit",
		minute: "2-digit",
		hourCycle: "h23",
	});
	const month = new Intl.DateTimeFormat(lng, { month: "short" });
	const longMonth = new Intl.DateTimeFormat(lng, {
		year: "numeric",
		month: "short",
	});
	return points.map((p, i) => {
		const end = points[i + 1]?.start ?? to;
		if (grain === "hour")
			return {
				key: p.key,
				label: hour.format(p.start),
				long: `${dayText(p.start)} ${hour.format(p.start)}`,
			};
		if (grain === "month")
			return {
				key: p.key,
				label: month.format(p.start),
				long: longMonth.format(p.start),
			};
		if (grain === "week")
			return {
				key: p.key,
				label: dayText(p.start),
				long: rangeText(p.start, end),
			};
		const wd = new Date(p.start).getDay();
		return {
			key: p.key,
			label: p.start <= now && now < end ? today : dayText(p.start),
			long: dayText(p.start, true),
			weekend: wd === 0 || wd === 6,
		};
	});
}

export function MainChart({
	total,
	values,
	series,
	names,
	metric,
	grain,
	to,
	now,
	elapsed,
	counted,
	compareLabel,
	markLabel,
	compared,
	onCompare,
	marks,
	peakThread,
	hot,
	onHot,
	onOpen,
	animationKey,
	dimmed,
}: {
	/** `groupBy=total` 的逐桶合计 */
	total: UsageStats;
	values: number[][];
	series: ChartSeries[];
	names: Map<string, Named>;
	metric: MetricKey;
	grain: Grain;
	to: number;
	now: number;
	elapsed: number;
	/** 算平均用的桶数：已经开始、又不早于最早记录的 */
	counted: number;
	/** 前一段的称呼；没有可比的前一段时不给，按钮不出现 */
	compareLabel?: string;
	/** 柱上短横线代表哪一段 */
	markLabel?: string;
	compared: boolean;
	onCompare: (on: boolean) => void;
	marks?: (number | undefined)[];
	/** 某一桶里占大头的线程标题 */
	peakThread: (i: number) => string | undefined;
	/** 与圆环、明细表联动的那一项 */
	hot: string | null;
	onHot: (key: string | null) => void;
	/** 打开某一桶（换成那段时间） */
	onOpen?: (i: number) => void;
	animationKey: string;
	dimmed: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const compact = useStatsSize() === "s";
	const card = useRef<HTMLElement>(null);
	const [sel, setSel] = useState<Selection | null>(null);
	const [only, setOnly] = useState<string | null>(null);
	const [table, setTable] = useState(false);
	useOutsideDismiss(card, sel, () => setSel(null));
	// 换了范围或筛选，原来那一格已经是另一天了
	const [shownKey, setShownKey] = useState(animationKey);
	if (shownKey !== animationKey) {
		setShownKey(animationKey);
		setSel(null);
	}
	const points = (total.series ?? []).map((p) => ({
		key: p.key,
		start: p.start,
	}));
	const buckets = bucketsOf(
		points,
		to,
		grain,
		now,
		i18n.language,
		t("stats.main.today"),
	);
	const fmt = (v: number) => formatMetric(metric, v);
	const alone = series.some((s) => s.key === only) ? only : null;
	const shown =
		alone !== null
			? values.map((row) =>
					row.map((v, k) => (series[k]?.key === alone ? v : 0)),
				)
			: values;
	const sums = shown.map((r) => r.reduce((a, b) => a + b, 0));
	const all = sums.reduce((a, b) => a + b, 0);
	const average = counted > 1 ? all / counted : undefined;
	const order = sums
		.map((v, i) => ({ v, i }))
		.sort((a, b) => b.v - a.v)
		.filter((x) => x.v > 0);
	const peak = order[0];
	const median = order[Math.floor(order.length / 2)]?.v ?? 0;
	const second = order[1];
	// 第二个高点只在确实突出、又离第一个够远时才标
	const notes =
		alone !== null
			? []
			: [
					peak,
					second &&
					peak &&
					second.v > median * 2.4 &&
					Math.abs(second.i - peak.i) > buckets.length / (compact ? 3 : 6)
						? second
						: undefined,
				]
					.filter((x) => x !== undefined)
					.map((x) => ({ i: x.i, text: peakThread(x.i) }));
	const cur = sel && sel.i < elapsed ? sel.i : null;
	const title = t(`stats.perBucket.${grain}`, {
		metric: t(`stats.metricTitle.${metric}`),
	});
	const start = points[elapsed - 1]?.start;
	const span = (points[elapsed]?.start ?? to) - (start ?? to);
	const nowAt =
		grain === "hour" && start !== undefined && now < to && span > 0
			? elapsed - 1 + (now - start) / span
			: undefined;
	const text = (key: string) => names.get(key);
	/** 图例数值的位数不随选中变化，免得图例换行、图跟着跳 */
	const digits = Math.max(
		0,
		...series.map((_, k) =>
			Math.max(
				fmt(shown.reduce((a, r) => a + (r[k] ?? 0), 0)).length,
				...shown.map((r) => fmt(r[k] ?? 0).length),
			),
		),
	);
	return (
		<StatsCard
			ref={card}
			testId="stats-main"
			title={cur === null ? title : (buckets[cur]?.long ?? title)}
			sub={
				cur !== null && (
					<b className="font-semibold text-fg tabular-nums">
						{fmt(sums[cur] ?? 0)}
					</b>
				)
			}
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""}`}
			action={
				<>
					{sel?.pinned && onOpen && cur !== null ? (
						<Button size="sm" onClick={() => onOpen(cur)}>
							{t(
								grain === "day" ? "stats.main.openDay" : "stats.main.openSpan",
							)}
						</Button>
					) : (
						compareLabel && (
							<Button
								size="sm"
								variant="ghost"
								aria-pressed={compared}
								onClick={() => onCompare(!compared)}
								className={compared ? "bg-accent-soft text-accent" : ""}
							>
								{t("stats.main.compare", { name: markLabel })}
							</Button>
						)
					)}
					<IconButton
						icon="table"
						box="sm"
						label={t("stats.main.table")}
						active={table}
						onClick={() => setTable((v) => !v)}
					/>
				</>
			}
		>
			<ul
				data-testid="stats-legend"
				className={
					compact
						? "grid grid-cols-2 gap-x-3"
						: "flex flex-wrap gap-x-3 gap-y-0.5"
				}
			>
				{series.map((s, k) => {
					const n = text(s.key);
					const v =
						cur === null
							? values.reduce((a, r) => a + (r[k] ?? 0), 0)
							: (values[cur]?.[k] ?? 0);
					return (
						<li key={s.key} className="min-w-0">
							<button
								type="button"
								aria-pressed={alone === s.key}
								title={n?.title}
								onClick={() => setOnly(alone === s.key ? null : s.key)}
								onPointerEnter={(e) =>
									e.pointerType === "mouse" && onHot(s.key)
								}
								onPointerLeave={() => onHot(null)}
								className={`-mx-1.5 flex h-6 w-[calc(100%+0.75rem)] min-w-0 items-center gap-1.5 rounded-md px-1.5 text-xs transition-opacity hover:bg-hover ${alone !== null && alone !== s.key ? "opacity-45" : ""} ${cur !== null && v === 0 ? "opacity-45" : ""}`}
							>
								<Swatch color={s.color} />
								{s.model && !compact && <ModelLogo model={s.model} size={12} />}
								<span className="min-w-0 truncate text-muted">
									{s.label}
									{n?.extra && <span className="text-faint"> {n.extra}</span>}
								</span>
								<span
									className={`shrink-0 text-left font-medium text-fg ${compact ? "ml-auto" : "tabular-nums"}`}
									style={compact ? undefined : { minWidth: `${digits}ch` }}
								>
									{fmt(v)}
								</span>
							</button>
						</li>
					);
				})}
			</ul>
			<div className="mt-2 flex min-h-0 flex-1 flex-col *:flex-1">
				{table ? (
					<div
						className="max-h-72 overflow-auto rounded-md text-xs"
						// biome-ignore lint/a11y/noNoninteractiveTabindex: 能横向滚动的表格要能用键盘滚
						tabIndex={0}
					>
						<table className="w-full border-separate border-spacing-0 tabular-nums">
							<thead className="sticky top-0 bg-[var(--stats-card)] text-faint">
								<tr>
									<th className="py-1.5 pr-3 text-left font-normal">
										{t("stats.main.time")}
									</th>
									<th className="px-2 text-right font-normal">
										{t("stats.main.total")}
									</th>
									{series.map((s) => (
										<th
											key={s.key}
											title={text(s.key)?.title}
											className="max-w-32 truncate px-2 text-right font-normal"
										>
											{s.label}
										</th>
									))}
								</tr>
							</thead>
							<tbody>
								{buckets.slice(0, elapsed).map((b, i) => (
									<tr key={b.key} className="*:border-border *:border-t">
										<td className="whitespace-nowrap py-1.5 pr-3">{b.long}</td>
										<td className="px-2 text-right font-medium">
											{fmt(sums[i] ?? 0)}
										</td>
										{series.map((s, k) => (
											<td key={s.key} className="px-2 text-right text-muted">
												{fmt(shown[i]?.[k] ?? 0)}
											</td>
										))}
									</tr>
								))}
							</tbody>
						</table>
					</div>
				) : (
					<BarChart
						buckets={buckets}
						series={series}
						values={shown}
						format={fmt}
						formatAxis={(v) => axisMetric(metric, v)}
						minHeight={compact ? 218 : 260}
						elapsed={elapsed}
						average={average}
						marks={compared && alone === null ? marks : undefined}
						notes={notes}
						now={nowAt}
						nowLabel={t("stats.main.now")}
						dim={hot}
						selected={sel}
						onSelect={setSel}
						onOpen={onOpen}
						ariaLabel={`${title}，${t("stats.main.total")} ${fmt(all)}${peak ? `，${t("stats.main.peak", { when: buckets[peak.i]?.long, v: fmt(peak.v) })}` : ""}`}
						animationKey={animationKey}
					/>
				)}
			</div>
			<div className="mt-auto flex flex-wrap items-center gap-x-4 gap-y-0.5 pt-2 text-faint text-xs tabular-nums">
				{peak && (
					<span>
						{t("stats.main.peak", {
							when: buckets[peak.i]?.long,
							v: fmt(peak.v),
						})}
					</span>
				)}
				{average !== undefined && (
					<span className="flex items-center gap-1.5">
						<i
							aria-hidden
							className="w-3.5 border-[var(--text-muted)] border-t border-dashed"
						/>
						{t(`stats.average.${grain}`, { v: fmt(average) })}
					</span>
				)}
				{compared && marks && alone === null && (
					<span className="flex items-center gap-1.5">
						<i
							aria-hidden
							className="w-2.5 border-[var(--text-muted)] border-t-2"
						/>
						{markLabel}
					</span>
				)}
			</div>
		</StatsCard>
	);
}
