/** 项目主页的「近 7 天」：花了多少、几个回合、每天一根柱子。整张点进按本项目筛好的统计页；没花钱也没跑过时不显示。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useUsageStats } from "../../../api/stats-queries";
import { dayText } from "../../../components/stats/format";
import {
	DEFAULT_PARAMS,
	statsSearch,
	statsWindow,
} from "../../../components/stats/statsParams";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { formatCost } from "../../../lib/format";

const SHELL = "rounded-lg border border-border bg-panel px-4 py-3.5";

export function SpendCard({ project }: { project: Project }): ReactNode {
	const { t, i18n } = useTranslation();
	const w = statsWindow({ range: "7d" }, Date.now());
	const q = useUsageStats({
		from: w.from,
		to: w.to,
		tz: w.tz,
		groupBy: "day",
		project: project.id,
	});
	if (!q.data)
		return (
			<div className={SHELL}>
				{q.isPending ? (
					<div className="h-[7.75rem]">
						<Skeleton variant="text" count={3} />
					</div>
				) : (
					<LoadError query={q} />
				)}
			</div>
		);
	const { total, groups } = q.data;
	if (!(total.costUsd > 0 || total.turns > 0)) return null;
	const days = groups.slice(-7);
	const max = Math.max(...days.map((d) => d.costUsd), Number.MIN_VALUE);
	const weekday = new Intl.DateTimeFormat(i18n.language, { weekday: "narrow" });
	return (
		<Link
			to={`/stats/usage?${statsSearch({ ...DEFAULT_PARAMS, range: "7d", project: project.id })}`}
			data-testid="project-spend"
			className={`${SHELL} ph-spend flex flex-col transition-colors duration-150 hover:border-border-strong active:bg-hover`}
		>
			<span className="flex items-baseline justify-between gap-3 text-xs">
				<span className="font-medium text-muted">{t("projectHome.week")}</span>
				<span className="text-faint tabular-nums">
					{t("projectHome.turns", { count: total.turns })}
				</span>
			</span>
			<span className="font-semibold text-[26px] leading-9 tracking-tight tabular-nums">
				{formatCost(total.costUsd)}
			</span>
			<span aria-hidden className="mt-2 flex h-16 items-end gap-1.5">
				{days.map((d, i) => {
					const today = i === days.length - 1;
					const ts = d.start ?? 0;
					return (
						<span
							key={d.key}
							title={`${dayText(ts, true)}  ${formatCost(d.costUsd)}`}
							className="flex h-full min-w-0 flex-1 flex-col justify-end gap-1"
						>
							<span
								className={`min-h-[3px] w-full rounded-xs ${d.costUsd > 0 ? (today ? "bg-frost" : "bg-frost/40") : "bg-inset"}`}
								style={{ height: `${(d.costUsd / max) * 100}%` }}
							/>
							<span
								className={`text-center text-2xs leading-3 ${today ? "font-medium text-fg" : "text-faint"}`}
							>
								{today ? t("projectHome.today") : weekday.format(ts)}
							</span>
						</span>
					);
				})}
			</span>
		</Link>
	);
}
