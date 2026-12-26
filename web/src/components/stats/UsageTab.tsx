/**
 * 用量标签：四个数、主图与明细、为什么变多、运行情况、线程、活动与按小时。整页按 `metric` 选的指标看，主图与明细按 `by` 分组；
 * 点明细、线程、变化里的一行就只看它（写进 URL，浏览器后退能回来），点一根柱子就只看那段时间。
 * 每一块各取各的数：一处读不到只影响那一块。
 */

import { type UseQueryResult, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type BudgetStatus,
	statsKeys,
	useUsageStats,
} from "../../api/stats-queries";
import { useSharedClock } from "../../lib/clock";
import { useIndex } from "../../state/stores";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { BudgetCard, hasBudget } from "./BudgetCard";
import {
	axisMetric,
	formatMetric,
	type GroupDim,
	groupName,
	metricOf,
	modelOf,
	OTHER_KEY,
	shortModelLabels,
	tokensOf,
} from "./format";
import { useStatsSize } from "./size";
import {
	alignPrevious,
	type ByKey,
	comparisonOf,
	dayRange,
	daysWindow,
	type FilterKey,
	filterQuery,
	localDate,
	type StatsParams,
	type StatsWindow,
	weeksWindow,
} from "./statsParams";
import { Breakdown } from "./usage/Breakdown";
import { Changes } from "./usage/Changes";
import { useSeriesColors } from "./usage/colors";
import { Figures } from "./usage/Figures";
import { MainChart } from "./usage/MainChart";
import { Performance } from "./usage/Performance";
import { Activity, Hours } from "./usage/Rhythm";
import { headOf, nameGroups, rankGroups, seriesValues } from "./usage/series";
import { ThreadHead, Threads } from "./usage/Threads";

const MINUTE = 60_000;
/** 活动、按小时与长时间范围十分钟重取一次：它们扫的行多，一分钟内也变不了多少 */
const SLOW_POLL_MS = 10 * MINUTE;
/** 组内最多取这么多项，其余由服务端合成「其他」 */
const LIMIT = 50;

const NONE: readonly string[] = [];

/** 窄屏图例用的模型短名。同名的模型（两家供应商）短名也相同，靠旁边的供应商名区分。 */
function shortNames(names: readonly string[]): [string, string][] {
	const unique = [...new Set(names)];
	return shortModelLabels(unique).map((s, i) => [unique[i] ?? s, s]);
}

/** 这份查询已有结论：拿到了当前条件的数据，或者读失败了 */
const settled = (q: UseQueryResult): boolean =>
	q.isError || (q.isSuccess && !q.isPlaceholderData);

export function UsageTab({
	params,
	window: w,
	onChange,
	onDrill,
	budget,
	earliestTs,
}: {
	params: StatsParams;
	window: StatsWindow;
	onChange: (patch: Partial<StatsParams>) => void;
	/** 从图表、表格里点进去：同 `onChange`，另外回到页首 */
	onDrill: (patch: Partial<StatsParams>) => void;
	budget: BudgetStatus | undefined;
	/** 最早的用量记录（`StatsMeta.earliestTs`） */
	earliestTs: number | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const size = useStatsSize();
	const qc = useQueryClient();
	const now = Math.floor(useSharedClock(MINUTE) / MINUTE) * MINUTE;
	const filters = filterQuery(params);
	const scope = { from: w.from, to: w.to, tz: w.tz, ...filters };
	const single = w.days === 1;
	const live = w.from <= now && now < w.to;

	const cmp = comparisonOf(params.range, w, now, earliestTs);
	const compare =
		cmp && cmp !== "short"
			? { compareFrom: cmp.from, compareTo: cmp.to }
			: undefined;
	const prevLabel =
		cmp && cmp !== "short"
			? t(`stats.prev.${cmp.kind}`, { n: w.days })
			: undefined;
	const vs = prevLabel
		? t("stats.vs", { name: prevLabel })
		: cmp === "short"
			? t("stats.short")
			: "";

	const opts = { keep: true, pollMs: w.days > 31 ? SLOW_POLL_MS : undefined };
	const totalQ = useUsageStats(
		{ ...scope, ...compare, groupBy: "total", series: w.grain },
		true,
		opts,
	);
	const modelQ = useUsageStats(
		{ ...scope, groupBy: "model", series: w.grain, limit: LIMIT, tools: false },
		true,
		opts,
	);
	const otherQ = useUsageStats(
		{
			...scope,
			groupBy: params.by,
			series: w.grain,
			limit: LIMIT,
			tools: false,
		},
		params.by !== "model",
		opts,
	);
	const mainQ = params.by === "model" ? modelQ : otherQ;
	// 先取首屏的合计与主图，再取下面几块，活动与按小时最后：大账本上同时发会互相拖慢
	const headReady = settled(totalQ) && settled(mainQ);
	const threadQ = useUsageStats(
		{
			...scope,
			...compare,
			groupBy: "thread",
			series: w.grain,
			limit: LIMIT,
			models: true,
			tools: false,
		},
		headReady,
		opts,
	);
	const restReady = headReady && settled(threadQ);
	// 一天的分布看不出规律：只看一天时换成截至那天的 30 天
	const hourWin = single ? daysWindow(30, w.from) : w;
	const hourQ = useUsageStats(
		{
			...scope,
			from: hourWin.from,
			to: hourWin.to,
			groupBy: "hourOfDay",
			tools: false,
		},
		restReady,
		{ keep: true, pollMs: SLOW_POLL_MS },
	);
	const year = weeksWindow(size === "s" ? 18 : 53, now);
	const yearQ = useUsageStats(
		{ ...scope, from: year.from, to: year.to, groupBy: "day", tools: false },
		restReady,
		{ keep: true, pollMs: SLOW_POLL_MS },
	);

	// 单看一天时缺省就带上前一天的同一小时
	const [comparing, setComparing] = useState<boolean | null>(null);
	const compared = Boolean(compare) && (comparing ?? single);
	const marksQ = useUsageStats(
		{
			...scope,
			from: compare?.compareFrom ?? w.from,
			// 当天的前一段只到同一时刻；短横线要画满，所以取到本段开始为止
			to: compare ? w.from : w.to,
			groupBy: w.grain,
			tools: false,
		},
		compared,
		opts,
	);

	const [hot, setHot] = useState<string | null>(null);
	const total = totalQ.data;
	// 用的全是没有标价的模型时按花费看只有一片 $0，改按 token 看
	const noPrice =
		total !== undefined &&
		total.total.costUsd === 0 &&
		tokensOf(total.total) > 0;
	const metric = noPrice && params.metric === "cost" ? "tokens" : params.metric;
	const main = mainQ.data;
	// 刚换分组、新数据还没到时留着的是上一个分组的数：名字、颜色和点开后的筛选都按数据自己的分组算
	const by = (main?.groupBy ?? params.by) as ByKey;
	const groups = main ? rankGroups(main, metric) : [];
	const names = nameGroups(by, groups, t);
	const top = headOf(groups)
		.filter((g) => metricOf(metric, g) > 0)
		.map((g) => g.key);
	const colorOf = useSeriesColors(by, main ? top : NONE);
	const hasRest = groups.some(
		(g) => !top.includes(g.key) && metricOf(metric, g) > 0,
	);
	const short = new Map(
		by === "model" && size === "s"
			? shortNames(top.map((k) => names.get(k)?.name ?? k))
			: [],
	);
	const series = [
		...top.map((key) => ({
			key,
			label:
				short.get(names.get(key)?.name ?? "") ?? names.get(key)?.name ?? key,
			color: colorOf(key),
			model: modelOf(by, key),
		})),
		...(hasRest
			? [{ key: OTHER_KEY, label: t("stats.other"), color: "--viz-other" }]
			: []),
	];
	const values = main ? seriesValues(main, metric, top, hasRest) : [];
	const points = total?.series ?? [];
	const elapsed = points.filter((p) => p.start <= now).length;
	// 最早的记录之前没有数据，不算进平均
	const counted = Math.max(
		1,
		points
			.slice(0, elapsed)
			.filter((_, i) => (points[i + 1]?.start ?? w.to) > (earliestTs ?? 0))
			.length,
	);
	const dimmed = mainQ.isPlaceholderData || totalQ.isPlaceholderData;

	const open = (dim: FilterKey, key: string) => {
		const id = key || "none";
		if (params[dim] === id) return onDrill({ [dim]: undefined });
		const next: StatsParams["by"] =
			params.by !== dim
				? params.by
				: dim === "model" || dim === "provider"
					? "project"
					: "model";
		onDrill({ [dim]: id, by: next });
	};
	const openDim = (dim: GroupDim, key: string) => {
		if (dim !== "purpose") open(dim, key);
	};
	const openBucket = (i: number) => {
		const from = points[i]?.start;
		if (from === undefined) return;
		if (w.grain === "day") return onDrill(dayRange(from));
		onDrill({
			range: "custom",
			from: localDate(from),
			to: localDate((points[i + 1]?.start ?? w.to) - 1),
		});
	};

	const threadId = params.thread;
	const indexed = useIndex((s) => (threadId ? s.threads[threadId] : undefined));
	const threadTitle = threadId
		? indexed?.title ||
			groupName("thread", threadQ.data?.groups[0] ?? { key: threadId }, t).name
		: "";
	const peakThread = (i: number): string | undefined => {
		if (threadId) return undefined;
		const p = threadQ.data?.series?.[i];
		if (!p) return undefined;
		const best = p.groups
			.filter((g) => g.key !== OTHER_KEY && g.key !== "")
			.sort((a, b) => metricOf(metric, b) - metricOf(metric, a))[0];
		return best && metricOf(metric, best) > 0.4 * metricOf(metric, p.total)
			? threadQ.data?.groups.find((g) => g.key === best.key)?.label
			: undefined;
	};
	const dims = (["thread", "model", "project"] as const).filter(
		(d) => !params[d],
	);
	const changesShown = compare !== undefined && dims.length > 0;
	const unused = total !== undefined && total.total.requests === 0;
	const key = `${by}:${metric}:${w.from}:${w.to}:${JSON.stringify(filters)}`;

	return (
		<div className="flex flex-col gap-3">
			{threadId && <ThreadHead id={threadId} title={threadTitle} />}
			{/* 连总数都读不到时只报这一条，重试把每一块都重新读一遍 */}
			<LoadError
				query={totalQ}
				onRetry={() => void qc.refetchQueries({ queryKey: statsKeys.all })}
			/>
			{total ? (
				<div
					className={`transition-opacity duration-150 ${totalQ.isPlaceholderData ? "opacity-60" : ""}`}
				>
					<Figures
						total={total}
						// 换范围时两份数不一起到：只用与合计同一段的
						models={
							modelQ.isPlaceholderData === totalQ.isPlaceholderData
								? modelQ.data
								: undefined
						}
						noPrice={noPrice}
						metric={metric}
						grain={w.grain}
						elapsed={elapsed}
						counted={counted}
						vs={vs}
						live={live}
						onMetric={(m) => onChange({ metric: m })}
					/>
				</div>
			) : (
				totalQ.isPending && <FiguresSkeleton />
			)}
			{budget && hasBudget(budget) && <BudgetCard status={budget} />}
			{unused ? (
				<div className="rounded-2xl bg-[var(--stats-card)] px-4 py-10 text-center">
					<EmptyLine testId="stats-empty">
						{t(
							earliestTs === undefined
								? "stats.noUsage.title"
								: "stats.noUsage.period",
						)}
					</EmptyLine>
				</div>
			) : !total && totalQ.error ? null : (
				<>
					<LoadError query={mainQ} />
					<div className="grid gap-3 @4xl:grid-cols-3">
						{total && main ? (
							<>
								<div className="flex min-w-0 @4xl:col-span-2 *:flex-1">
									<MainChart
										points={points}
										title={t(`stats.perBucket.${w.grain}`, {
											metric: t(`stats.metricTitle.${metric}`),
										})}
										values={values}
										series={series}
										names={names}
										format={(v) => formatMetric(metric, v)}
										formatAxis={(v) => axisMetric(metric, v)}
										grain={w.grain}
										to={w.to}
										now={now}
										elapsed={Math.max(1, elapsed)}
										counted={counted}
										compareLabel={prevLabel}
										markLabel={
											cmp && cmp !== "short" && cmp.kind === "yesterday"
												? t("stats.prev.yesterdayAll")
												: prevLabel
										}
										compared={compared}
										onCompare={setComparing}
										marks={
											compare && marksQ.data && !marksQ.isPlaceholderData
												? alignPrevious(
														points,
														w.from,
														marksQ.data.groups,
														compare.compareFrom,
														w.grain,
														(g) => metricOf(metric, g),
													)
												: undefined
										}
										peakThread={peakThread}
										hot={hot}
										onHot={setHot}
										onOpen={w.grain === "hour" ? undefined : openBucket}
										animationKey={key}
										dimmed={dimmed}
									/>
								</div>
								<Breakdown
									key={params.by}
									by={by}
									picked={params.by}
									metric={metric}
									groups={groups}
									names={names}
									colorOf={colorOf}
									hot={hot}
									onHot={setHot}
									onBy={(next) => onChange({ by: next })}
									onOpen={by === "purpose" ? undefined : (k) => open(by, k)}
									dimmed={dimmed}
								/>
							</>
						) : (
							(mainQ.isPending || totalQ.isPending) && (
								<>
									<div className="@4xl:col-span-2">
										<Skeleton variant="block" height={400} />
									</div>
									<Skeleton variant="block" height={400} />
								</>
							)
						)}
					</div>
					<div className="grid gap-3 @4xl:grid-cols-3">
						{changesShown && (
							<Changes
								className="@4xl:col-span-2"
								scope={scope}
								compare={compare}
								metric={metric}
								dims={dims}
								prevLabel={prevLabel ?? ""}
								currentLabel={
									params.range === "today" || params.range === "month"
										? t(`stats.range.${params.range}`)
										: params.range === "custom"
											? t("stats.changes.current")
											: t("stats.changes.last", { n: w.days })
								}
								onOpen={openDim}
								ready={headReady}
								pollMs={opts.pollMs}
							/>
						)}
						{total && (
							<Performance
								className={changesShown ? "" : "@4xl:col-span-3"}
								total={total}
								elapsed={elapsed}
								scope={scope}
								wide={!changesShown}
								dimmed={totalQ.isPlaceholderData}
							/>
						)}
					</div>
					{!threadId && (
						<>
							<LoadError query={threadQ} />
							{threadQ.data ? (
								<Threads
									data={threadQ.data}
									metric={metric}
									elapsed={elapsed}
									vsLabel={compare ? vs : undefined}
									onOpen={(k) => open("thread", k)}
									dimmed={threadQ.isPlaceholderData}
								/>
							) : (
								threadQ.isPending && <Skeleton variant="block" height={320} />
							)}
						</>
					)}
					<LoadError query={yearQ} />
					<LoadError query={hourQ} />
					<div className="grid gap-3 @4xl:grid-cols-3">
						{yearQ.data ? (
							<Activity
								className="@4xl:col-span-2"
								data={yearQ.data.groups.map((g) => ({
									start: g.start ?? 0,
									value: metricOf(metric, g),
									active: g.requests > 0,
								}))}
								format={(v) => formatMetric(metric, v)}
								firstDay={
									daysWindow(
										1,
										// 不知道最早的记录时，从图里第一天有用量的算起
										earliestTs ??
											yearQ.data.groups.find((g) => g.requests > 0)?.start ??
											now,
									).from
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
						{hourQ.data ? (
							<Hours
								data={hourQ.data}
								metric={metric}
								sub={single ? t("stats.hours.last30") : undefined}
								dimmed={hourQ.isPlaceholderData}
							/>
						) : (
							hourQ.isPending && <Skeleton variant="block" height={210} />
						)}
					</div>
				</>
			)}
		</div>
	);
}

export function FiguresSkeleton(): ReactNode {
	return (
		<div className="grid grid-cols-2 gap-3 @4xl:grid-cols-4">
			{[0, 1, 2, 3].map((i) => (
				<Skeleton key={i} variant="block" height={150} />
			))}
		</div>
	);
}
