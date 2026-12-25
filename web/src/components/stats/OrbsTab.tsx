/**
 * Orb 标签（M10 计划 5.3）：指标行（运行时长、冻结占比、orb 数、启动 / 唤醒 / 失败、setup 中位耗时与慢 setup、
 * 由快照启动的占比）、主图（每桶运行 / 冻结小时）、按类型表（规格、运行、冻结、核时）、orb 列表（运行 / 冻结 / 停机
 * 三段占比条，`data-orb-row`），点一行打开 `OrbDrawer`。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useOrbs } from "../../api/queries";
import {
	type OrbStat,
	useOrbStats,
	useStatsMeta,
} from "../../api/stats-queries";
import { formatDuration, formatOrbSpec } from "../../lib/format";
import { Legend } from "../charts/Legend";
import { StackedBars } from "../charts/StackedBars";
import { TIMELINE_COLOR } from "../charts/TimelineStrip";
import { Card } from "../ui/data";
import { PoolBadge } from "../ui/OrbBadges";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { bucketLabel, formatHours, formatRatio } from "./format";
import { OrbDrawer } from "./OrbDrawer";
import {
	type BreakdownRow,
	BreakdownTable,
	KpiGrid,
	KpiSkeleton,
	ShowAll,
	TOP,
} from "./parts";
import { coarseGrain, type StatsParams, type StatsWindow } from "./statsParams";

/** 运行 / 冻结 / 停机三段占比条（中性底色上按语义色分段）。 */
function StateBar({ o, label }: { o: OrbStat; label: string }): ReactNode {
	const sum = o.runningMs + o.frozenMs + o.stoppedMs;
	const parts = [
		{ key: "running", ms: o.runningMs, color: TIMELINE_COLOR.running },
		{ key: "frozen", ms: o.frozenMs, color: TIMELINE_COLOR.frozen },
		{ key: "stopped", ms: o.stoppedMs, color: TIMELINE_COLOR.stopped },
	];
	return (
		<span
			role="img"
			aria-label={label}
			className="flex h-1.5 w-full overflow-hidden rounded-full bg-inset"
		>
			{sum > 0 &&
				parts.map((p) =>
					p.ms > 0 ? (
						<span
							key={p.key}
							className="h-full"
							style={{
								width: `${(p.ms / sum) * 100}%`,
								background: `var(${p.color})`,
							}}
						/>
					) : null,
				)}
		</span>
	);
}

export function OrbsTab({
	params,
	window: w,
}: {
	params: StatsParams;
	window: StatsWindow;
}): ReactNode {
	const { t } = useTranslation();
	const scope = { from: w.from, to: w.to, tz: w.tz, project: params.project };
	const grain = coarseGrain(w.grain);
	const main = useOrbStats({ ...scope, groupBy: grain });
	const byType = useOrbStats({ ...scope, groupBy: "type" });
	const list = useOrbStats({ ...scope, groupBy: "orb" });
	const meta = useStatsMeta();
	const [all, setAll] = useState(false);
	const [open, setOpen] = useState<{ id: string; title: string } | null>(null);
	// 预热池 orb（M11a）带「预热」徽标、后台预构建 orb（M35）带「预构建」徽标；统计接口不带池状态，取自 `GET orbs`
	const pooled = new Map(
		(useOrbs().data?.orbs ?? []).flatMap((o) =>
			o.pool ? [[o.id, o.pool] as const] : [],
		),
	);
	const total = main.data?.total;
	const setup = main.data?.setup;
	const kpis =
		total && setup
			? [
					{
						name: "running",
						label: t("stats.kpi.running"),
						value: formatHours(total.runningMs),
					},
					{
						name: "frozen",
						label: t("stats.kpi.frozenShare"),
						value: formatRatio(
							total.frozenMs,
							total.runningMs + total.frozenMs,
						),
						sub: formatHours(total.frozenMs),
					},
					{
						name: "orbs",
						label: t("stats.kpi.orbs"),
						value: String(total.orbs),
					},
					{
						name: "spawns",
						label: t("stats.kpi.spawns"),
						value: `${total.spawns} / ${total.wakes} / ${total.failures}`,
					},
					{
						name: "setup",
						label: t("stats.kpi.setup"),
						value:
							setup.p50Ms !== undefined ? formatDuration(setup.p50Ms) : "—",
						sub: t("stats.kpi.slowSetups", { n: setup.slowRuns }),
					},
					{
						name: "snapshot",
						label: t("stats.kpi.snapshot"),
						value: formatRatio(total.snapshotSpawns, total.spawns),
					},
				]
			: [];
	const series = [
		{
			key: "running",
			label: t("stats.orbs.state.running"),
			color: TIMELINE_COLOR.running,
		},
		{
			key: "frozen",
			label: t("stats.orbs.state.frozen"),
			color: TIMELINE_COLOR.frozen,
		},
	];
	const buckets = main.data?.groups ?? [];
	const typeSum = byType.data?.total.runningMs ?? 0;
	const typeRows: BreakdownRow[] = (byType.data?.groups ?? []).map((g) => ({
		key: g.key,
		name: g.type ?? g.key,
		primary: formatHours(g.runningMs),
		share: typeSum > 0 ? g.runningMs / typeSum : 0,
		cells: [
			g.cpus !== undefined && g.memoryMB !== undefined
				? formatOrbSpec(g.cpus, g.memoryMB)
				: "—",
			formatHours(g.frozenMs),
			// 不限 CPU 的 orb 没有核数配额，核时无从计算
			g.cpus ? formatHours(g.runningMs * g.cpus) : "—",
		],
	}));
	const orbs = list.data?.groups ?? [];
	return (
		<div className="flex flex-col gap-3">
			<LoadError query={main} />
			{main.data ? (
				<KpiGrid items={kpis} />
			) : (
				main.isPending && <KpiSkeleton count={6} />
			)}
			{/* 没读到时不画空图，免得看成「没有运行过」 */}
			{(main.data || main.isPending) && (
				<Card title={t("stats.chart.orbs")}>
					{main.data ? (
						<div className="flex flex-col gap-2">
							<StackedBars
								ariaLabel={t("stats.chart.orbs")}
								buckets={buckets.map((g) => ({
									key: g.key,
									label: bucketLabel(g.key, g.start, grain),
								}))}
								series={series}
								values={buckets.map((g) => [
									g.runningMs / 3_600_000,
									g.frozenMs / 3_600_000,
								])}
								format={(h) => formatHours(h * 3_600_000)}
							/>
							<Legend items={series} />
						</div>
					) : (
						<Skeleton variant="block" height={240} />
					)}
				</Card>
			)}
			{/* 明细很长：类型表与明细各占一整行 */}
			<div className="flex min-w-0 flex-col gap-3">
				<BreakdownTable
					testId="table-type"
					title={t("stats.orbs.byType")}
					columns={[
						t("stats.orbs.spec"),
						t("stats.orbs.frozen"),
						t("stats.orbs.coreHours"),
					]}
					primaryLabel={t("stats.orbs.running")}
					rows={typeRows}
					query={byType}
				/>
				<Card title={t("stats.orbs.list")} className="min-w-0">
					<LoadError query={list} />
					{list.isPending && <Skeleton variant="rows" count={4} />}
					{list.data && orbs.length === 0 && (
						<div className="px-2">
							<EmptyLine>{t("stats.empty")}</EmptyLine>
						</div>
					)}
					<ul className="flex min-w-0 flex-col">
						{(all ? orbs : orbs.slice(0, TOP)).map((o) => {
							const title = o.label || t("stats.orbs.untitled");
							const pool = pooled.get(o.key);
							return (
								<li key={o.key}>
									<button
										type="button"
										data-orb-row={o.key}
										onClick={() => setOpen({ id: o.key, title })}
										className="flex w-full min-w-0 flex-col gap-1 rounded-md px-2 py-1.5 text-left transition-colors duration-150 hover:bg-hover"
									>
										<span className="flex w-full min-w-0 items-baseline gap-2 text-sm">
											<span className="min-w-0 flex-1 truncate" title={o.key}>
												{title}
											</span>
											{pool && <PoolBadge pool={pool} />}
											<span className="shrink-0 text-faint text-xs">
												{o.type ?? ""}
											</span>
											<span className="shrink-0 tabular-nums">
												{formatHours(o.runningMs)}
											</span>
										</span>
										<StateBar
											o={o}
											label={t("stats.orbs.barLabel", {
												running: formatHours(o.runningMs),
												frozen: formatHours(o.frozenMs),
												stopped: formatHours(o.stoppedMs),
											})}
										/>
									</button>
								</li>
							);
						})}
					</ul>
					{!all && orbs.length > TOP && (
						<ShowAll count={orbs.length} onClick={() => setAll(true)} />
					)}
				</Card>
			</div>
			{open && (
				<OrbDrawer
					orbId={open.id}
					title={open.title}
					from={w.from}
					to={w.to}
					samplesRetentionMs={meta.data?.retention.samplesMs ?? 0}
					onClose={() => setOpen(null)}
				/>
			)}
		</div>
	);
}
