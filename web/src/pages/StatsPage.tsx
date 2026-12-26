/**
 * 统计页 `/stats/:tab`（M10 计划 5.3）：用量 / Orb / 产出三个标签，范围与筛选都在 URL 查询串里（刷新、分享后视图不变）。
 * 独立的全宽数据页（不进设置），整页懒加载。回填未完成时页头下方一条提示。
 * 用量标签挂载期间把通知 store 里未读的预算通知逐条按 id 标为已读（修订 R4.3：看到即已读）。预算只在设置里改：
 * 没设上限时页头的「预算…」链到「设置 → 花费提醒」。
 */

import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import {
	Navigate,
	useNavigate,
	useParams,
	useSearchParams,
} from "react-router";
import { statsExportUrl, useBudget, useStatsMeta } from "../api/stats-queries";
import { useElementWidth } from "../components/files/hooks";
import { PageTop } from "../components/layout/PageHeader";
import { PAGE_PAD, PAGE_WIDE } from "../components/layout/page-width";
import { BudgetSettingsLink, hasBudget } from "../components/stats/BudgetCard";
import { OrbsTab } from "../components/stats/OrbsTab";
import { OutputTab } from "../components/stats/OutputTab";
import { KpiSkeleton } from "../components/stats/parts";
import { QuotaTab } from "../components/stats/quota/QuotaTab";
import {
	type ExportLinks,
	StatsTitleBar,
	StatsToolbar,
} from "../components/stats/StatsHeader";
import { StatsNav } from "../components/stats/StatsNav";
import { StatsSizeContext, statsSize } from "../components/stats/size";
import {
	coarseGrain,
	type FilterKey,
	filterQuery,
	parseStatsParams,
	STATS_TABS,
	type StatsParams,
	type StatsTab,
	type StatsWindow,
	statsSearch,
	statsWindow,
} from "../components/stats/statsParams";
import { FiguresSkeleton, UsageTab } from "../components/stats/UsageTab";
import { Callout, Sheet } from "../components/ui/data";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { useBreakpoint } from "../lib/viewport";
import { notificationsStore, useNotifications } from "../state/notifications";

/** 各标签认的筛选：orb 只按项目，产出按项目与空间。 */
const TAB_FILTERS: Record<StatsTab, readonly FilterKey[]> = {
	usage: ["provider", "project", "space", "model", "thread"],
	quota: [],
	orbs: ["project"],
	output: ["project", "space"],
};

function exportLinks(
	tab: StatsTab,
	params: StatsParams,
	w: StatsWindow,
): ExportLinks {
	const filters = filterQuery(params);
	const win = { from: w.from, to: w.to, tz: w.tz };
	const view =
		tab === "usage"
			? {
					kind: "usage" as const,
					q: { ...win, ...filters, groupBy: params.by, series: w.grain },
				}
			: tab === "orbs"
				? {
						kind: "orbs" as const,
						q: {
							...win,
							project: filters.project,
							groupBy: coarseGrain(w.grain),
						},
					}
				: {
						kind: "output" as const,
						q: {
							...win,
							project: filters.project,
							space: filters.space,
							groupBy: coarseGrain(w.grain),
						},
					};
	return {
		viewCsv: statsExportUrl(view.kind, view.q, "csv"),
		viewJson: statsExportUrl(view.kind, view.q, "json"),
		recordsCsv: statsExportUrl(
			"records",
			{ from: w.from, to: w.to, ...filters },
			"csv",
		),
	};
}

/** 进入用量标签时，把未读的预算通知逐条按 id 标已读。 */
function useReadBudgetNotifications(active: boolean): void {
	const unread = useNotifications((s) =>
		s.items
			.filter((n) => n.kind === "budget" && !n.readAt)
			.map((n) => n.id)
			.join(","),
	);
	useEffect(() => {
		if (!active || !unread) return;
		for (const id of unread.split(","))
			void notificationsStore
				.getState()
				.markRead({ id })
				.catch(() => {});
	}, [active, unread]);
}

export function StatsPage(): ReactNode {
	const { tab: raw } = useParams();
	const tab = STATS_TABS.find((x) => x === raw);
	if (!tab) return <Navigate to="/stats/usage" replace />;
	return <StatsScreen tab={tab} />;
}

function StatsScreen({ tab }: { tab: StatsTab }): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const navigate = useNavigate();
	const wrap = useRef<HTMLDivElement>(null);
	const width = useElementWidth(wrap, 1000);
	const [sp] = useSearchParams();
	const params = parseStatsParams(sp);
	const meta = useStatsMeta();
	const budget = useBudget(tab === "usage" || tab === "quota");
	useReadBudgetNotifications(tab === "usage");
	// 最早的记录时刻决定「全部」的起点，也决定用量能不能和前一段比：等它回来再取数，免得整轮查询发两遍。
	// 没读到时「全部」不取（兜底窗只有 30 天，会被当成「全部」），其余范围照常，只是不比。
	const waiting =
		!meta.data &&
		(params.range === "all" || (tab === "usage" && meta.isPending));
	const w = statsWindow(params, Date.now(), meta.data?.earliestTs);
	const onChange = (patch: Partial<StatsParams>) => {
		const search = statsSearch({ ...params, ...patch });
		navigate(`/stats/${tab}${search ? `?${search}` : ""}`);
	};
	const scroller = useRef<HTMLDivElement>(null);
	const onDrill = (patch: Partial<StatsParams>) => {
		onChange(patch);
		scroller.current?.scrollTo?.({ top: 0 });
	};
	const backfill = meta.data?.backfill;
	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<StatsTitleBar tab={tab} params={params} />
			<div
				ref={scroller}
				data-testid="stats-scroll"
				className={`min-h-0 flex-1 overflow-y-auto overflow-x-hidden ${PAGE_PAD}`}
			>
				<PageTop />
				<StatsSizeContext value={statsSize(width)}>
					<div
						ref={wrap}
						className={`stats-viz @container ${PAGE_WIDE} flex flex-col gap-3 *:data-[testid=stats-toolbar]:-my-1.5`}
					>
						<StatsNav tab={tab} params={params} />
						{tab !== "quota" && (
							<StatsToolbar
								params={params}
								window={w}
								filterKeys={TAB_FILTERS[tab]}
								onChange={onChange}
								links={exportLinks(tab, params, w)}
								extra={
									tab === "usage" && budget.data && !hasBudget(budget.data) ? (
										<BudgetSettingsLink>
											{t("stats.budget.open")}
										</BudgetSettingsLink>
									) : undefined
								}
							/>
						)}
						{backfill && tab !== "quota" && (
							<Callout tone="neutral" role="status">
								{t("stats.backfill", {
									done: backfill.done,
									total: backfill.total,
								})}
							</Callout>
						)}
						{tab !== "quota" && <LoadError query={meta} />}
						{tab === "quota" ? (
							<QuotaTab budget={budget.data} />
						) : waiting ? (
							meta.isPending && (
								<>
									{tab === "usage" ? (
										<FiguresSkeleton />
									) : (
										<KpiSkeleton count={6} />
									)}
									<Skeleton variant="block" height={300} />
								</>
							)
						) : (
							<>
								{tab === "usage" && <LoadError query={budget} />}
								{tab === "usage" && (
									<UsageTab
										params={params}
										window={w}
										onChange={onChange}
										onDrill={onDrill}
										budget={budget.data}
										earliestTs={meta.data?.earliestTs}
									/>
								)}
								{tab === "orbs" && <OrbsTab params={params} window={w} />}
								{tab === "output" && (
									<OutputTab params={params} window={w} onChange={onChange} />
								)}
							</>
						)}
					</div>
				</StatsSizeContext>
			</div>
		</Sheet>
	);
}
