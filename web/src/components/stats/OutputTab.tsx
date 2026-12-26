/**
 * 产出标签：四个数、逐桶交付与归档、按项目或空间的明细、近一年每天的交付、最近交付的线程。
 * 已归档不含已交付的；花费是交付的线程从头到尾的估算，不是这段时间里花掉的。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Schemas } from "../../api/client";
import { type OutputStat, useOutputStats } from "../../api/stats-queries";
import { useSharedClock } from "../../lib/clock";
import { SparkBars } from "../charts/Spark";
import { InfoTip } from "../ui/InfoTip";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { Segmented } from "../ui/Segmented";
import { Figure } from "./Figure";
import {
	dayText,
	formatChange,
	formatRatio,
	groupName,
	OTHER_KEY,
	statCost,
	statCount,
} from "./format";
import { ShareCard } from "./ShareCard";
import { StatsCard } from "./StatsCard";
import { useStatsSize } from "./size";
import {
	coarseGrain,
	comparisonOf,
	dayRange,
	daysWindow,
	localDate,
	type StatsParams,
	type StatsWindow,
	weeksWindow,
} from "./statsParams";
import { FiguresSkeleton } from "./UsageTab";
import { useSeriesColors } from "./usage/colors";
import { MainChart } from "./usage/MainChart";
import { Activity } from "./usage/Rhythm";
import { TOP } from "./usage/series";

const MINUTE = 60_000;
const KEEP = { keep: true };
const DIMS = ["project", "space"] as const;
type Dim = (typeof DIMS)[number];

const GRAINS = ["day", "week", "month"] as const;

/** 记录从哪天开始。最早的用量记录可能已经过了保留期，图里更早就有交付的以它为准 */
function began(
	groups: readonly OutputStat[],
	earliestTs: number | undefined,
): number {
	const first = groups.find(
		(g) => g.threadsShipped + g.threadsArchived + g.threadsCreated > 0,
	)?.start;
	return Math.min(earliestTs ?? Infinity, first ?? Infinity);
}

const perShipped = (cost: number, shipped: number): string =>
	shipped > 0 ? statCost(cost / shipped) : "–";

export function OutputTab({
	params,
	window: w,
	onDrill,
	earliestTs,
}: {
	params: StatsParams;
	window: StatsWindow;
	/** 从图表、表格里点进去：换条件并回到页首 */
	onDrill: (patch: Partial<StatsParams>) => void;
	/** 最早的记录（`StatsMeta.earliestTs`） */
	earliestTs: number | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const now = Math.floor(useSharedClock(MINUTE) / MINUTE) * MINUTE;
	const filters = { tz: w.tz, project: params.project, space: params.space };
	const scope = { ...filters, from: w.from, to: w.to };
	const grain = coarseGrain(w.grain);
	const mainQ = useOutputStats({ ...scope, groupBy: grain }, KEEP);

	const cmp = comparisonOf(params.range, w, now, earliestTs);
	const compare = cmp !== null && cmp !== "short" ? cmp : undefined;
	const prevQ = useOutputStats(
		{
			...filters,
			from: compare?.from ?? w.from,
			to: compare?.to ?? w.to,
			groupBy: grain,
		},
		{
			enabled: compare !== undefined,
			sliding: now < w.to ? `${w.from}-${w.to}` : undefined,
		},
	);
	const prev =
		compare && !mainQ.isPlaceholderData ? prevQ.data?.total : undefined;
	const vs = compare
		? prev
			? t("stats.vs", {
					name: t(`stats.prev.${compare.kind}`, { n: w.days }),
				})
			: ""
		: cmp === "short"
			? t("stats.short")
			: "";

	// 一两天只有一两根柱子，看不出多少：图换成截至那天的 14 天
	const short = w.days < 3;
	const chartWin = short ? daysWindow(14, w.to - 1) : w;
	const chartQ = useOutputStats(
		{
			...filters,
			from: chartWin.from,
			to: chartWin.to,
			groupBy: grain,
		},
		KEEP,
	);
	const year = weeksWindow(compact ? 18 : 53, now);
	const yearQ = useOutputStats(
		{
			...filters,
			from: year.from,
			to: year.to,
			groupBy: "day",
		},
		KEEP,
	);

	// 已经只看一个项目（空间）时按另一个分
	const dims = DIMS.filter((d) => !params[d]);
	const [picked, setPicked] = useState<Dim>("project");
	const dim = dims.includes(picked) ? picked : (dims[0] ?? "project");
	const shareQ = useOutputStats(
		{ ...scope, groupBy: dim },
		{ ...KEEP, enabled: dims.length > 0 },
	);
	const [hot, setHot] = useState<string | null>(null);

	const total = mainQ.data?.total;
	const none =
		total !== undefined &&
		total.threadsCreated + total.threadsShipped + total.threadsArchived === 0 &&
		total.commits === 0;
	const chart = chartQ.data?.groups ?? [];
	// 换范围时留着的是上一份：桶的长短和终点按它自己的算
	const chartGrain = GRAINS.find((g) => g === chartQ.data?.groupBy) ?? grain;
	const chartTo = chartQ.data?.to ?? chartWin.to;
	const points = chart.map((g) => ({ key: g.key, start: g.start ?? 0 }));
	const elapsed = Math.max(1, points.filter((p) => p.start <= now).length);
	const counted = Math.max(
		1,
		points
			.slice(0, elapsed)
			.filter(
				(_, i) => (points[i + 1]?.start ?? chartTo) > began(chart, earliestTs),
			).length,
	);

	return (
		<div className="flex flex-col gap-3">
			<LoadError query={mainQ} />
			{short && <LoadError query={chartQ} />}
			{compare && <LoadError query={prevQ} />}
			{mainQ.data ? (
				<div
					className={`transition-opacity duration-150 ${mainQ.isPlaceholderData ? "opacity-60" : ""}`}
				>
					<OutputFigures
						total={mainQ.data.total}
						prev={prev}
						vs={vs}
						grain={grain}
						counted={
							mainQ.data.groups.filter(
								(g) => (g.start ?? 0) <= now && w.to > (g.start ?? 0),
							).length
						}
						buckets={mainQ.data.groups.filter((g) => (g.start ?? 0) <= now)}
						live={now < w.to}
					/>
				</div>
			) : (
				mainQ.isPending && <FiguresSkeleton />
			)}
			{none ? (
				<div className="rounded-2xl bg-[var(--stats-card)] px-4 py-10 text-center">
					<EmptyLine testId="stats-empty">{t("stats.out.none")}</EmptyLine>
				</div>
			) : (
				<div className="grid gap-3 @4xl:grid-cols-3">
					<div
						className={`flex min-w-0 flex-col gap-3 *:flex-1 ${dims.length > 0 ? "@4xl:col-span-2" : "@4xl:col-span-3"}`}
					>
						{chartQ.data ? (
							<MainChart
								points={points}
								title={t(`stats.perBucket.${chartGrain}`, {
									metric: t("stats.out.both"),
								})}
								sub={short ? t("stats.out.last14") : undefined}
								series={[
									{
										key: "shipped",
										label: t("stats.kpi.shipped"),
										color: "--viz-3",
									},
									{
										key: "archived",
										label: t("stats.kpi.archived"),
										color: "--viz-other",
									},
								]}
								values={chart.map((g) => [g.threadsShipped, g.threadsArchived])}
								format={(v) =>
									Number.isInteger(v) ? statCount(v) : v.toFixed(1)
								}
								formatAxis={(v) => (Number.isInteger(v) ? statCount(v) : "")}
								grain={chartGrain}
								to={chartTo}
								now={now}
								elapsed={elapsed}
								counted={counted}
								onOpen={(i) => {
									const from = points[i]?.start;
									if (from === undefined) return;
									onDrill(
										chartGrain === "day"
											? dayRange(from)
											: {
													range: "custom",
													from: localDate(from),
													to: localDate((points[i + 1]?.start ?? chartTo) - 1),
												},
									);
								}}
								animationKey={`${grain}:${chartWin.from}:${params.project}:${params.space}`}
								dimmed={chartQ.isPlaceholderData}
							/>
						) : (
							chartQ.isPending && <Skeleton variant="block" height={380} />
						)}
					</div>
					{dims.length > 0 &&
						(shareQ.data ? (
							<OutputShares
								groups={shareQ.data.groups}
								dim={shareQ.data.groupBy === "space" ? "space" : "project"}
								picked={dim}
								dimmed={shareQ.isPlaceholderData}
								dims={dims}
								onDim={setPicked}
								hot={hot}
								onHot={setHot}
								onOpen={(key) =>
									onDrill({ [shareQ.data.groupBy]: key || "none" })
								}
							/>
						) : shareQ.isPending ? (
							<Skeleton variant="block" height={380} />
						) : (
							<LoadError query={shareQ} />
						))}
				</div>
			)}
			<LoadError query={yearQ} />
			<div className="grid gap-3 @4xl:grid-cols-3">
				{yearQ.data ? (
					<Activity
						kind="output"
						className="@4xl:col-span-2"
						data={yearQ.data.groups.map((g) => ({
							start: g.start ?? 0,
							value: g.threadsShipped,
							active: g.threadsShipped > 0,
						}))}
						format={(v) => String(Number(v.toFixed(1)))}
						firstDay={
							daysWindow(1, Math.min(now, began(yearQ.data.groups, earliestTs)))
								.from
						}
						from={w.from}
						to={w.to}
						onOpen={(d) => onDrill(dayRange(d))}
						dimmed={yearQ.isPlaceholderData}
					/>
				) : (
					yearQ.isPending && (
						<div className="@4xl:col-span-2">
							<Skeleton variant="block" height={210} />
						</div>
					)
				)}
				{mainQ.data && !none && (
					<Recent
						rows={mainQ.data.recent ?? []}
						dimmed={mainQ.isPlaceholderData}
					/>
				)}
			</div>
		</div>
	);
}

function OutputFigures({
	total,
	prev,
	vs,
	buckets,
	live,
	grain,
	counted,
}: {
	total: OutputStat;
	/** 前一段同样长的合计；没有可比的时为空 */
	prev: OutputStat | undefined;
	vs: string;
	/** 已经开始的桶 */
	buckets: OutputStat[];
	/** 最后一个桶还没过完 */
	live: boolean;
	grain: (typeof GRAINS)[number];
	counted: number;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useStatsSize() === "s";
	const corner = (of: (o: OutputStat) => number | null) => {
		if (!prev) return compact ? "" : vs;
		const [now, was] = [of(total), of(prev)];
		const change = now !== null && was !== null && formatChange(now, was);
		return (
			change && (
				<>
					{!compact && `${vs} `}
					<b className="font-medium text-fg">{change}</b>
				</>
			)
		);
	};
	const spark = (of: (o: OutputStat) => number | null) => (
		<SparkBars
			values={buckets.map((o) => of(o) ?? 0)}
			height={36}
			highlight={live ? buckets.length - 1 : undefined}
		/>
	);
	const each = (o: OutputStat) =>
		o.threadsShipped > 0 ? o.shippedCostUsd / o.threadsShipped : null;
	return (
		<div className="grid grid-cols-2 gap-3 @4xl:grid-cols-4">
			<Figure
				name="shipped"
				icon="paperPlane"
				label={t("stats.kpi.shipped")}
				corner={corner((o) => o.threadsShipped)}
				value={statCount(total.threadsShipped)}
				foot={t("stats.out.created", { n: statCount(total.threadsCreated) })}
			>
				{spark((o) => o.threadsShipped)}
			</Figure>
			<Figure
				name="archived"
				icon="archive"
				label={t("stats.kpi.archived")}
				corner={corner((o) => o.threadsArchived)}
				value={statCount(total.threadsArchived)}
				foot={t("stats.out.rate", {
					v: formatRatio(
						total.threadsShipped,
						total.threadsShipped + total.threadsArchived,
					),
				})}
			>
				{spark((o) => o.threadsArchived)}
			</Figure>
			<Figure
				name="commits"
				icon="commit"
				label={t("stats.kpi.commits")}
				corner={corner((o) => o.commits)}
				value={statCount(total.commits)}
				foot={
					counted > 1
						? t(`stats.perUnit.${grain}`, {
								v: t("stats.fig.times", {
									v: (total.commits / counted).toFixed(1),
								}),
							})
						: undefined
				}
			>
				{spark((o) => o.commits)}
			</Figure>
			<Figure
				name="costPerShipped"
				icon="coin"
				label={t("stats.out.perShipped")}
				tip={
					<InfoTip label={t("stats.out.costTitle")}>
						{t("stats.out.perShippedHint")}
					</InfoTip>
				}
				corner={corner(each)}
				value={perShipped(total.shippedCostUsd, total.threadsShipped)}
				foot={t("stats.out.costSum", { v: statCost(total.shippedCostUsd) })}
			>
				{spark(each)}
			</Figure>
		</div>
	);
}

function OutputShares({
	groups,
	dim,
	picked,
	dimmed,
	dims,
	onDim,
	hot,
	onHot,
	onOpen,
}: {
	groups: OutputStat[];
	/** `groups` 的分组；新数据到之前可能和 `picked` 不同 */
	dim: Dim;
	picked: Dim;
	dimmed: boolean;
	dims: readonly Dim[];
	onDim: (d: Dim) => void;
	hot: string | null;
	onHot: (key: string | null) => void;
	onOpen: (key: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const list = groups
		.filter(
			(g) =>
				g.threadsShipped + g.threadsArchived + g.threadsCreated + g.commits > 0,
		)
		.toSorted(
			(a, b) =>
				Number(a.key === OTHER_KEY) - Number(b.key === OTHER_KEY) ||
				b.threadsShipped - a.threadsShipped ||
				b.shippedCostUsd - a.shippedCostUsd,
		);
	const top = list.length === TOP + 1 ? TOP + 1 : TOP;
	const colorOf = useSeriesColors(
		dim,
		list.slice(0, top).map((g) => g.key),
	);
	const rest = list.slice(top);
	const restShipped = rest.reduce((a, g) => a + g.threadsShipped, 0);
	const restCost = rest.reduce((a, g) => a + g.shippedCostUsd, 0);
	return (
		<ShareCard
			testId="output-breakdown"
			action={
				dims.length > 1 && (
					<Segmented<Dim>
						label={t("stats.by.label")}
						value={picked}
						options={dims}
						attr="data-by"
						text={(k) => t(`stats.by.${k}`)}
						onChange={onDim}
					/>
				)
			}
			columns={[
				t(`stats.by.${dim}`),
				t("stats.out.shipped"),
				t("stats.out.each"),
			]}
			items={list.map((g) => ({
				key: g.key,
				...groupName(dim, g, t),
				value: g.threadsShipped,
				cells: [
					statCount(g.threadsShipped),
					perShipped(g.shippedCostUsd, g.threadsShipped),
				],
			}))}
			top={top}
			rest={[statCount(restShipped), perShipped(restCost, restShipped)]}
			big={statCount(list.reduce((a, g) => a + g.threadsShipped, 0))}
			colorOf={colorOf}
			hot={hot}
			onHot={onHot}
			onOpen={onOpen}
			dimmed={dimmed}
		/>
	);
}

function Recent({
	rows,
	dimmed,
}: {
	rows: Schemas["ShippedThread"][];
	/** 留着的是上一个条件的数：先不能点 */
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<StatsCard
			testId="output-recent"
			title={t("stats.out.recent")}
			className={dimmed ? "pointer-events-none opacity-60" : ""}
		>
			{rows.length === 0 && <EmptyLine>{t("stats.out.recentNone")}</EmptyLine>}
			<ul className="flex flex-col text-xs">
				{rows.map((r) => (
					<li key={r.id} className="border-border border-t first:border-t-0">
						<Link
							to={`/t/${r.id}`}
							title={r.title}
							className="-mx-2 grid min-h-8 grid-cols-[minmax(0,1fr)_auto_56px] items-center gap-3 rounded-md px-2 py-1 hover:bg-hover"
						>
							<span className="truncate text-fg text-sm">
								{r.title || t("stats.out.untitled")}
							</span>
							<span className="text-faint">{dayText(r.shippedAt)}</span>
							<span className="text-right font-medium text-fg">
								{statCost(r.costUsd)}
							</span>
						</Link>
					</li>
				))}
			</ul>
		</StatsCard>
	);
}
