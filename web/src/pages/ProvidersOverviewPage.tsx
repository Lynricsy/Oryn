/**
 * Provider 算力与资源总览页 `/providers`：
 * 展示全集群节点在线状态、运行中/总 Orb 分布、宿主机与 Orb 内存/存储/CPU 占用、快照缓存与任务队列健康度，
 * 并可逐节点展开查看下属 Orb 实时采样、钻取历史曲线（OrbDrawer）及执行快捷运维操作。
 */

import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useProvidersOverview } from "../api/queries";
import { useStatsMeta } from "../api/stats-queries";
import { PageHeader, PageTop } from "../components/layout/PageHeader";
import { PAGE_PAD, PAGE_WIDE } from "../components/layout/page-width";
import {
	OrbDistributionBar,
	ProviderCard,
	StackedResourceBar,
	VolumeUsageBar,
} from "../components/providers/ProviderCard";
import { OrbDrawer } from "../components/stats/OrbDrawer";
import { Sheet } from "../components/ui/data";
import { Icon } from "../components/ui/icons";
import { KpiCard } from "../components/ui/KpiCard";
import {
	Button,
	EmptyState,
	IconButton,
	TextInput,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { Segmented } from "../components/ui/Segmented";
import {
	cpuShare,
	formatBytes,
	formatCpus,
	formatMemoryMB,
	formatPercent,
	formatRelative,
	withUnlimitedCount,
} from "../lib/format";
import { useBreakpoint } from "../lib/viewport";

const NODE_FILTERS = ["all", "online", "offline", "disabled"] as const;
type NodeFilter = (typeof NODE_FILTERS)[number];

export function ProvidersOverviewPage(): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const bp = useBreakpoint();

	const overview = useProvidersOverview();
	const [nodeFilter, setNodeFilter] = useState<NodeFilter>("all");
	const [search, setSearch] = useState("");
	const [inspecting, setInspecting] = useState<{
		id: string;
		title: string;
	} | null>(null);
	const statsMeta = useStatsMeta(inspecting !== null);

	const data = overview.data;
	const providers = data?.providers ?? [];

	const filteredProviders = useMemo(() => {
		const q = search.trim().toLowerCase();
		return providers.filter((item) => {
			const p = item.provider;
			if (nodeFilter === "online" && (!p.online || p.disabledAt)) return false;
			if (nodeFilter === "offline" && (p.online || p.disabledAt)) return false;
			if (nodeFilter === "disabled" && !p.disabledAt) return false;
			if (!q) return true;
			if (
				p.name.toLowerCase().includes(q) ||
				(p.driver ?? "").toLowerCase().includes(q) ||
				(item.hostMetrics?.hostname ?? "").toLowerCase().includes(q)
			)
				return true;
			return item.orbItems.some(
				(o) =>
					o.id.toLowerCase().includes(q) ||
					o.type.toLowerCase().includes(q) ||
					(o.projectName ?? "").toLowerCase().includes(q) ||
					o.threadTitles.some((tt) => tt.toLowerCase().includes(q)),
			);
		});
	}, [providers, nodeFilter, search]);

	const summary = data?.summary;
	const hasHostMem = Boolean(summary && summary.host.memTotalMB > 0);
	const hasHostDisk = Boolean(summary && summary.host.diskTotalBytes > 0);
	const hasHostCpu = Boolean(summary && summary.host.cpuCores > 0);
	const hasOrbDisk = Boolean(summary && summary.host.orbDiskReportedCount > 0);

	// 全局内存：Orb 实时内存 vs 宿主机其他内存；没有宿主机数据时退回按运行配额算占比，
	// 有不限内存的 orb 在跑时配额不能当分母（它们的用量不在配额里）
	const orbMemPct =
		summary && hasHostMem
			? (summary.live.memUsedMB / summary.host.memTotalMB) * 100
			: summary &&
					summary.allocated.runningMemoryMB > 0 &&
					summary.allocated.runningUnlimitedMemory === 0 &&
					summary.live.sampledOrbs > 0
				? (summary.live.memUsedMB / summary.allocated.runningMemoryMB) * 100
				: undefined;
	const hostMemPct =
		summary && hasHostMem
			? (summary.host.memUsedMB / summary.host.memTotalMB) * 100
			: undefined;
	const otherMemMB =
		summary && hasHostMem
			? Math.max(0, summary.host.memUsedMB - summary.live.memUsedMB)
			: undefined;

	// 全局存储：Orb 可写层/盘（逻辑或含 CoW 块）与快照缓存独立标注，宿主机物理卷进度条仅反映 statfs，不做扣减
	const hostDiskPct =
		summary && hasHostDisk
			? (summary.host.diskUsedBytes / summary.host.diskTotalBytes) * 100
			: undefined;
	// 全局 CPU：Orb 实时 CPU 核数 vs 宿主机其他 CPU 核数（退回配额分母的条件同内存）
	const orbCpuCores = summary ? summary.live.cpuPct / 100 : 0;
	const orbCpuPct =
		summary && hasHostCpu
			? (orbCpuCores / summary.host.cpuCores) * 100
			: summary &&
					summary.allocated.runningCpus > 0 &&
					summary.allocated.runningUnlimitedCpu === 0 &&
					summary.live.sampledOrbs > 0
				? (orbCpuCores / summary.allocated.runningCpus) * 100
				: undefined;
	const hostCpuPct =
		summary && hasHostCpu && summary.host.cpuUsedCores > 0
			? (summary.host.cpuUsedCores / summary.host.cpuCores) * 100
			: undefined;
	const otherCpuCores =
		summary && hasHostCpu && summary.host.cpuUsedCores > 0
			? Math.max(0, summary.host.cpuUsedCores - orbCpuCores)
			: undefined;

	const activeJobs = (summary?.jobs.queued ?? 0) + (summary?.jobs.claimed ?? 0);
	const kpiCols =
		bp === "compact"
			? "grid-cols-2"
			: bp === "medium"
				? "grid-cols-2 lg:grid-cols-3"
				: "grid-cols-3";

	const filterText: Record<NodeFilter, { label: string; count: number }> = {
		all: {
			label: t("providers.overview.filterAll"),
			count: summary?.providersTotal ?? 0,
		},
		online: {
			label: t("providers.overview.filterOnline"),
			count: summary?.providersOnline ?? 0,
		},
		offline: {
			label: t("providers.overview.filterOffline"),
			count: summary?.providersOffline ?? 0,
		},
		disabled: {
			label: t("providers.overview.filterDisabled"),
			count: summary?.providersDisabled ?? 0,
		},
	};

	// 锚定抽屉打开时刻（按分钟取整），避免每次 15s 轮询或搜索按键生成新 queryKey 击穿缓存
	const inspectingId = inspecting?.id;
	const { drawerFrom, drawerTo } = useMemo(() => {
		const to = inspectingId ? Math.ceil(Date.now() / 60_000) * 60_000 : 0;
		return { drawerFrom: to - 24 * 3600_000, drawerTo: to };
	}, [inspectingId]);

	const updatedAt =
		data?.generatedAt &&
		t("providers.overview.updatedAt", {
			time: formatRelative(data.generatedAt),
		});
	const refresh = () => void overview.refetch();
	const manage = () => navigate("/settings/compute");

	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<PageHeader
				icon="gauge"
				title={t("providers.overview.title")}
				actions={
					<>
						{updatedAt && (
							<span className="hidden text-faint text-xs tabular-nums sm:inline">
								{updatedAt}
							</span>
						)}
						<IconButton
							icon="refresh"
							box="sm"
							busy={overview.isFetching}
							label={t("providers.overview.refresh")}
							onClick={refresh}
						/>
						{bp === "compact" ? (
							<IconButton
								icon="settings"
								box="sm"
								label={t("providers.overview.manage")}
								onClick={manage}
							/>
						) : (
							<Button size="sm" icon="settings" onClick={manage}>
								{t("providers.overview.manage")}
							</Button>
						)}
					</>
				}
				nav={{
					id: "page:providers",
					meta: updatedAt ? [{ text: updatedAt }] : [],
					tools: [
						{
							id: "refresh",
							icon: "refresh",
							label: t("providers.overview.refresh"),
							onSelect: refresh,
						},
					],
					menu: [
						[
							{
								key: "manage",
								icon: "settings",
								label: t("providers.overview.manage"),
								onSelect: manage,
							},
						],
					],
				}}
			/>

			<div
				data-testid="providers-scroll"
				className={`min-h-0 flex-1 overflow-y-auto overflow-x-hidden ${PAGE_PAD}`}
			>
				<PageTop />
				<div className={`${PAGE_WIDE} flex flex-col gap-4`}>
					<LoadError query={overview} />
					{!data ? (
						overview.isPending && (
							<>
								<Skeleton
									variant="block"
									height={bp === "expanded" ? 220 : 420}
								/>
								<Skeleton count={3} />
							</>
						)
					) : !summary || providers.length === 0 ? (
						<EmptyState icon="gauge" title={t("providers.overview.emptyTitle")}>
							<p className="max-w-md text-muted text-sm">
								{t("providers.overview.emptyBody")}
							</p>
							<Button
								variant="primary"
								icon="plus"
								className="mt-4"
								onClick={() => navigate("/settings/compute")}
							>
								{t("providers.overview.emptyAction")}
							</Button>
						</EmptyState>
					) : (
						<>
							{/* 全局算力 KPI 面板 */}
							<div className={`grid gap-2 ${kpiCols}`}>
								<KpiCard
									testId="kpi-providers-nodes"
									label={t("providers.overview.kpi.nodes")}
									value={`${summary.providersOnline} / ${summary.providersTotal}`}
									sub={t("providers.overview.kpi.nodesSub", {
										offline: summary.providersOffline,
										disabled: summary.providersDisabled,
									})}
								/>
								<KpiCard
									testId="kpi-providers-orbs"
									label={t("providers.overview.kpi.orbs")}
									value={`${summary.orbs.running} / ${summary.orbs.total}`}
									sub={t("providers.overview.kpi.orbsSub", {
										frozen: summary.orbs.frozen,
										stopped: summary.orbs.stopped,
										failed: summary.orbs.failed,
									})}
								>
									<OrbDistributionBar
										counts={summary.orbs}
										label={t("providers.overview.kpi.orbs")}
									/>
								</KpiCard>
								<KpiCard
									testId="kpi-providers-memory"
									label={t("providers.overview.kpi.memory")}
									value={
										summary.live.sampledOrbs > 0
											? formatMemoryMB(summary.live.memUsedMB)
											: formatMemoryMB(summary.allocated.runningMemoryMB)
									}
									badge={
										orbMemPct !== undefined
											? t("providers.overview.node.orbShare", {
													pct: formatPercent(orbMemPct),
												})
											: undefined
									}
									sub={withUnlimitedCount(
										hasHostMem
											? t("providers.overview.kpi.memoryHostSub", {
													used: formatMemoryMB(summary.host.memUsedMB),
													total: formatMemoryMB(summary.host.memTotalMB),
													alloc: formatMemoryMB(
														summary.allocated.runningMemoryMB,
													),
												})
											: t("providers.overview.kpi.memoryOrbSub", {
													run: formatMemoryMB(
														summary.allocated.runningMemoryMB,
													),
													total: formatMemoryMB(
														summary.allocated.totalMemoryMB,
													),
												}),
										summary.allocated.runningUnlimitedMemory,
									)}
								>
									{orbMemPct !== undefined && (
										<StackedResourceBar
											orbPct={orbMemPct}
											hostTotalPct={hostMemPct}
											orbLegend={t("providers.overview.node.barOrb", {
												value: formatMemoryMB(summary.live.memUsedMB),
											})}
											otherLegend={
												otherMemMB !== undefined
													? t("providers.overview.node.barOther", {
															value: formatMemoryMB(otherMemMB),
														})
													: undefined
											}
											label={t("providers.overview.kpi.memory")}
											testId="kpi-bar-memory"
										/>
									)}
								</KpiCard>
								<KpiCard
									testId="kpi-providers-storage"
									label={t("providers.overview.kpi.storage")}
									value={
										hasOrbDisk ? formatBytes(summary.host.orbDiskBytes) : "—"
									}
									badge={
										hostDiskPct !== undefined
											? t("providers.overview.node.hostVolShare", {
													pct: formatPercent(hostDiskPct),
												})
											: undefined
									}
									sub={
										hasHostDisk
											? hasOrbDisk
												? t("providers.overview.kpi.storageDetailSub", {
														snap: formatBytes(summary.snapshots.totalBytes),
														count: summary.snapshots.readyCount,
														used: formatBytes(summary.host.diskUsedBytes),
														total: formatBytes(summary.host.diskTotalBytes),
													})
												: t("providers.overview.kpi.storageSnapOnlySub", {
														snap: formatBytes(summary.snapshots.totalBytes),
														count: summary.snapshots.readyCount,
														used: formatBytes(summary.host.diskUsedBytes),
														total: formatBytes(summary.host.diskTotalBytes),
													})
											: t("providers.overview.kpi.storageSnapNoHostSub", {
													count: summary.snapshots.readyCount,
												})
									}
								>
									{hostDiskPct !== undefined && (
										<VolumeUsageBar
											percent={hostDiskPct}
											legendLeft={t("providers.overview.node.hostVolLegend", {
												used: formatBytes(summary.host.diskUsedBytes),
												total: formatBytes(summary.host.diskTotalBytes),
											})}
											label={t("providers.overview.kpi.storage")}
											testId="kpi-bar-storage"
										/>
									)}
								</KpiCard>
								<KpiCard
									testId="kpi-providers-cpu"
									label={t("providers.overview.kpi.cpu")}
									value={
										summary.live.sampledOrbs > 0
											? formatPercent(cpuShare(summary.live))
											: t("panel.cores", {
													n: formatCpus(summary.allocated.runningCpus),
												})
									}
									badge={
										orbCpuPct !== undefined
											? t("providers.overview.node.orbShare", {
													pct: formatPercent(orbCpuPct),
												})
											: undefined
									}
									sub={withUnlimitedCount(
										summary.host.cpuCores > 0
											? t("providers.overview.kpi.cpuSub", {
													run: formatCpus(summary.allocated.runningCpus),
													total: formatCpus(summary.allocated.totalCpus),
													host: summary.host.cpuCores,
												})
											: t("providers.overview.kpi.cpuSubNoHost", {
													run: formatCpus(summary.allocated.runningCpus),
													total: formatCpus(summary.allocated.totalCpus),
												}),
										summary.allocated.runningUnlimitedCpu,
									)}
								>
									{orbCpuPct !== undefined && (
										<StackedResourceBar
											orbPct={orbCpuPct}
											hostTotalPct={hostCpuPct}
											orbLegend={t("providers.overview.node.barOrb", {
												value: t("panel.cores", {
													n: formatCpus(orbCpuCores),
												}),
											})}
											otherLegend={
												otherCpuCores !== undefined
													? t("providers.overview.node.barOther", {
															value: t("panel.cores", {
																n: formatCpus(otherCpuCores),
															}),
														})
													: undefined
											}
											label={t("providers.overview.kpi.cpu")}
											testId="kpi-bar-cpu"
										/>
									)}
								</KpiCard>
								<KpiCard
									testId="kpi-providers-jobs"
									label={t("providers.overview.kpi.jobs")}
									value={
										activeJobs > 0
											? t("providers.overview.kpi.jobsActive", {
													count: activeJobs,
												})
											: t("providers.overview.kpi.jobsIdle")
									}
									sub={t("providers.overview.kpi.jobsSub", {
										ok: summary.jobs.succeeded24h,
										fail: summary.jobs.failed24h,
										snaps: summary.snapshots.readyCount,
									})}
								/>
							</div>

							{/* 筛选与搜索条 */}
							<div className="flex flex-wrap items-center justify-between gap-2">
								<Segmented
									label={t("providers.overview.title")}
									attr="data-node-filter"
									options={NODE_FILTERS}
									value={nodeFilter}
									text={(k) => (
										<>
											{filterText[k].label}
											<span className="text-faint tabular-nums">
												{filterText[k].count}
											</span>
										</>
									)}
									onChange={setNodeFilter}
								/>
								<div className="relative w-full sm:w-80">
									<Icon
										name="search"
										size={14}
										className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-faint"
									/>
									<TextInput
										value={search}
										onChange={(e) => setSearch(e.target.value)}
										placeholder={t("providers.overview.searchPlaceholder")}
										className="pl-8"
									/>
								</div>
							</div>

							{/* 节点详情卡片列表 */}
							{filteredProviders.length === 0 ? (
								<EmptyState
									icon="search"
									title={t("providers.overview.noMatch")}
								/>
							) : (
								<div className="flex flex-col gap-3">
									{filteredProviders.map((item, idx) => (
										<ProviderCard
											key={item.provider.id}
											item={item}
											isDefault={
												data?.orbDefaults?.provider === item.provider.name
											}
											defaultExpanded={idx === 0 && item.orbs.total > 0}
											searchQuery={search}
											onInspectOrb={setInspecting}
										/>
									))}
								</div>
							)}
						</>
					)}
				</div>
			</div>

			{inspecting && (
				<OrbDrawer
					orbId={inspecting.id}
					title={inspecting.title}
					from={drawerFrom}
					to={drawerTo}
					samplesRetentionMs={statsMeta.data?.retention.samplesMs ?? 0}
					onClose={() => setInspecting(null)}
				/>
			)}
		</Sheet>
	);
}
