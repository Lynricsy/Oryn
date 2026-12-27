/** 线程表：走势、用到的模型、占比、与前一段的差；点一行就只看这条线程。另有只看一条线程时的抬头。 */

import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useProjects } from "../../../api/queries";
import { useSpaces } from "../../../api/space-queries";
import type { UsageStat, UsageStats } from "../../../api/stats-queries";
import { modelBrand } from "../../../lib/model-brand";
import { useIndex } from "../../../state/stores";
import { condense, SparkBars } from "../../charts/Spark";
import { Icon } from "../../ui/icons";
import { ModelLogo } from "../../ui/ModelLogo";
import {
	formatMetric,
	formatShare,
	groupName,
	metricOf,
	OTHER_KEY,
	signedMetric,
	unpricedKey,
} from "../format";
import { MoreButton, ROW_BUTTON, ShareBar, StatsCard } from "../StatsCard";
import { useStatsSize } from "../size";
import type { MetricKey } from "../statsParams";
import { rankGroups } from "./series";

const FOLD = 6;

/** 同一品牌的模型只留一个标志，免得一排都一样；全部型号在悬停提示里。 */
function oneOfEachBrand(models: readonly string[]): string[] {
	const seen = new Set<string | null>();
	return models.filter((m) => {
		const b = modelBrand(m);
		if (b && seen.has(b)) return false;
		seen.add(b);
		return true;
	});
}

/** 「项目 · 空间」；线程已不在索引里（归档、删除）时为空。 */
function useThreadPlace(): (id: string) => string {
	const threads = useIndex((s) => s.threads);
	const projects = useProjects();
	const spaces = useSpaces();
	return (id) => {
		const th = threads[id];
		if (!th) return "";
		return [
			projects.data?.projects.find((p) => p.id === th.projectId)?.name,
			spaces.data?.spaces?.find((s) => s.id === th.spaceId)?.name,
		]
			.filter(Boolean)
			.join(" · ");
	};
}

export function ThreadHead({
	id,
	title,
}: {
	id: string;
	title: string;
}): ReactNode {
	const { t } = useTranslation();
	const place = useThreadPlace()(id);
	return (
		<div className="flex flex-wrap items-center gap-x-4 gap-y-2 px-1">
			<div className="min-w-0 flex-1 basis-60">
				<h2 className="font-semibold text-base [overflow-wrap:anywhere]">
					{title}
				</h2>
				{place && <p className="truncate text-faint text-xs">{place}</p>}
			</div>
			<Link
				to={`/t/${id}`}
				className="inline-flex h-8 shrink-0 items-center gap-1.5 rounded-full border border-border px-3 text-muted text-xs hover:bg-hover hover:text-fg"
			>
				<Icon name="external" size={13} />
				{t("stats.threads.open")}
			</Link>
		</div>
	);
}

export function Threads({
	data,
	metric,
	elapsed,
	vsLabel,
	onOpen,
	dimmed,
}: {
	/** `groupBy=thread`，带逐桶、前一段与所用模型 */
	data: UsageStats;
	metric: MetricKey;
	elapsed: number;
	/** 「比之前 30 天」；没有可比的前一段时为空，那一列不出现 */
	vsLabel?: string;
	onOpen: (key: string) => void;
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const size = useStatsSize();
	const compact = size === "s";
	const roomy = size === "l";
	const place = useThreadPlace();
	const [all, setAll] = useState(false);
	const groups = rankGroups(data, metric);
	const folded = groups.some((g) => g.key === OTHER_KEY);
	const total = metricOf(metric, data.total);
	const before = new Map(data.previous?.groups.map((g) => [g.key, g]));
	const points = (data.series ?? []).slice(0, elapsed).map((p) => ({
		by: new Map(p.groups.map((g) => [g.key, metricOf(metric, g)])),
	}));
	const shown = all ? groups : groups.slice(0, FOLD);
	const diff = (g: UsageStat): string => {
		const was = before.get(g.key);
		const v = was ? metricOf(metric, was) : 0;
		return v === 0
			? t("stats.threads.new")
			: signedMetric(metric, metricOf(metric, g) - v);
	};
	const grid = compact
		? "grid-cols-[minmax(0,1fr)_auto]"
		: roomy
			? "grid-cols-[minmax(0,1fr)_110px_68px_72px_132px_92px]"
			: "grid-cols-[minmax(0,1fr)_68px_72px_52px_84px]";
	return (
		<StatsCard
			testId="table-thread"
			title={t("stats.threads.title")}
			sub={t("stats.threads.n", {
				n: folded ? `${groups.length - 1}+` : groups.length,
			})}
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""}`}
		>
			{!compact && (
				<div
					className={`grid ${grid} h-7 items-center gap-4 text-faint text-xs`}
				>
					<span>{t("stats.filter.thread")}</span>
					{roomy && <span>{t("stats.threads.trend")}</span>}
					<span>{t("stats.threads.models")}</span>
					<span className="text-right">{t(`stats.metric.${metric}`)}</span>
					<span className={roomy ? "" : "text-right"}>
						{t("stats.detail.share")}
					</span>
					<span className="truncate text-right" title={vsLabel}>
						{vsLabel}
					</span>
				</div>
			)}
			{shown.map((g) => {
				const n =
					g.key === OTHER_KEY
						? { name: t("stats.threads.rest"), title: "" }
						: groupName("thread", g, t);
				const v = metricOf(metric, g);
				const none = metric === "cost" && unpricedKey([g]);
				const share = total > 0 ? v / total : 0;
				const part = none ? "–" : formatShare(v, total);
				const clickable = g.key !== "" && g.key !== OTHER_KEY;
				const Row = clickable ? "button" : "div";
				const where = clickable ? place(g.key) : "";
				const d = vsLabel && g.key !== OTHER_KEY ? diff(g) : "";
				return (
					<Row
						key={g.key}
						{...(clickable
							? { type: "button" as const, onClick: () => onOpen(g.key) }
							: {})}
						data-thread={g.key}
						className={`grid min-h-[46px] ${grid} items-center gap-4 border-border border-t py-1.5 text-left text-xs ${clickable ? ROW_BUTTON : ""}`}
					>
						<span className="min-w-0">
							<span
								className={`block text-fg text-sm ${compact ? "line-clamp-2" : "truncate"}`}
								title={n.name}
							>
								{n.name}
							</span>
							{where && (
								<span className="block truncate text-faint text-xs">
									{where}
								</span>
							)}
						</span>
						{roomy && (
							<SparkBars
								values={condense(
									points.map((p) => p.by.get(g.key) ?? 0),
									30,
								)}
								height={24}
							/>
						)}
						{!compact && (
							<span
								className="flex"
								title={g.models?.map((m) => m.split("/").pop()).join("、")}
							>
								{oneOfEachBrand(g.models ?? []).map((m) => (
									<span
										key={m}
										className="-ml-1.5 grid size-5 place-items-center rounded-full bg-[var(--stats-card)] shadow-[inset_0_0_0_1px_var(--line)] first:ml-0"
									>
										<ModelLogo model={m} size={12} />
									</span>
								))}
							</span>
						)}
						<span className="text-right">
							<b
								className={`text-sm ${none ? "font-normal text-muted" : "font-medium text-fg"}`}
							>
								{none ? t(`stats.detail.${none}`) : formatMetric(metric, v)}
							</b>
							{compact && (
								<span className="block text-faint">
									{part}
									{d && ` · ${d}`}
								</span>
							)}
						</span>
						{!compact && (
							<span className="flex items-center gap-2">
								{roomy && <ShareBar share={share} className="flex-1" />}
								<span className="w-9 shrink-0 text-right text-muted @max-4xl:w-full">
									{part}
								</span>
							</span>
						)}
						{!compact && <span className="text-right text-muted">{d}</span>}
					</Row>
				);
			})}
			{groups.length > FOLD && (
				<MoreButton
					open={all}
					label={
						all
							? t("stats.detail.less")
							: folded
								? t("stats.threads.top", { n: groups.length - 1 })
								: t("stats.threads.all", { n: groups.length })
					}
					onClick={() => setAll((x) => !x)}
				/>
			)}
		</StatsCard>
	);
}
