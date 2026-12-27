/** 运行情况：首字延迟、输出速度、请求与工具的失败率；另一面按工具列失败。 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type StatsScope,
	type UsageStat,
	type UsageStats,
	useToolStats,
} from "../../../api/stats-queries";
import { SparkLine } from "../../charts/Spark";
import { EmptyLine, LoadError, Skeleton } from "../../ui/QueryState";
import { Segmented } from "../../ui/Segmented";
import { formatChange, OTHER_KEY, statCost, statCount } from "../format";
import { ShareBar, StatsCard } from "../StatsCard";

type View = "sum" | "tool";
const VIEWS: readonly View[] = ["sum", "tool"];

const ratio = (a: number, b: number) => (b > 0 ? a / b : null);

interface Measure {
	key: "ttft" | "tps" | "requestErrors" | "toolErrors";
	of: (s: UsageStat) => number | null;
	show: (v: number) => string;
	/** 变大是好事 */
	up?: boolean;
}

const pct = (v: number) => `${(v * 100).toFixed(1)}%`;

const MEASURES: readonly Measure[] = [
	{
		key: "ttft",
		of: (s) => s.avgTtftMs ?? null,
		show: (v) => `${(v / 1000).toFixed(1)}s`,
	},
	{
		key: "tps",
		of: (s) => s.tokensPerSecond ?? null,
		show: (v) => v.toFixed(v < 10 ? 1 : 0),
		up: true,
	},
	{
		key: "requestErrors",
		of: (s) => ratio(s.requestErrors, s.requests),
		show: pct,
	},
	{ key: "toolErrors", of: (s) => ratio(s.toolErrors, s.toolCalls), show: pct },
];

/** 小折线最多这么多个点；桶更多时隔几个取一个平均 */
const POINTS = 26;

function trend(
	points: readonly { total: UsageStat }[],
	of: Measure["of"],
): (number | null)[] {
	const k = Math.max(1, Math.ceil(points.length / POINTS));
	const out: (number | null)[] = [];
	for (let i = 0; i < points.length; i += k) {
		const vs = points
			.slice(i, i + k)
			.map((p) => of(p.total))
			.filter((v): v is number => v !== null);
		out.push(vs.length ? vs.reduce((a, b) => a + b, 0) / vs.length : null);
	}
	return out;
}

export function Performance({
	total,
	elapsed,
	scope,
	className = "",
	dimmed,
	wide,
}: {
	total: UsageStats;
	elapsed: number;
	scope: StatsScope;
	className?: string;
	/** 留着的是上一个条件的数 */
	dimmed: boolean;
	/** 独占一整行时四项并排 */
	wide?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const [view, setView] = useState<View>("sum");
	const cur = total.total;
	const prev = total.previous?.total;
	const points = (total.series ?? []).slice(0, elapsed);
	// 按模型或供应商看时，工具与回合归不到它们头上
	const tools = !scope.model && !scope.provider;
	const shown = MEASURES.filter((m) => m.key !== "toolErrors" || tools);
	return (
		<StatsCard
			testId="stats-performance"
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""} ${className}`}
			title={t("stats.ops.title")}
			action={
				tools && (
					<Segmented<View>
						label={t("stats.ops.view")}
						value={view}
						options={VIEWS}
						attr="data-ops"
						text={(k) => t(`stats.ops.${k}`)}
						onChange={setView}
					/>
				)
			}
		>
			{tools && view === "tool" ? (
				<Tools scope={scope} />
			) : (
				<div
					className={`flex-1 ${wide ? "grid gap-x-8 @xl:grid-cols-2 @4xl:grid-cols-4" : "flex flex-col justify-around"}`}
				>
					{shown.map((m) => {
						const v = m.of(cur);
						const was = prev ? m.of(prev) : null;
						const change =
							v !== null && was !== null ? formatChange(v, was) : null;
						const better =
							v === null || was === null || Math.abs(v / was - 1) < 0.02
								? null
								: v > was === Boolean(m.up);
						return (
							<div
								key={m.key}
								data-measure={m.key}
								className={`grid grid-cols-[minmax(0,1fr)_78px_64px] items-center gap-3 py-2 ${wide ? "" : "border-border [&:not(:first-child)]:border-t"}`}
							>
								<div className="min-w-0">
									<p className="truncate text-muted text-xs">
										{t(`stats.ops.${m.key}`)}
									</p>
									<p className="whitespace-nowrap font-semibold text-base">
										{v === null ? "—" : m.show(v)}
										{m.key === "tps" && v !== null && (
											<small className="ml-1 font-normal text-muted text-xs">
												{t("stats.ops.tpsUnit")}
											</small>
										)}
									</p>
								</div>
								<SparkLine values={trend(points, m.of)} />
								<p className="text-right text-[11px] text-faint leading-4">
									{was !== null && (
										<>
											{t("stats.ops.before", { v: m.show(was) })}
											<br />
											<b
												className={`font-medium ${better === null ? "text-muted" : better ? "text-ok" : "text-err"}`}
											>
												{change}
											</b>
										</>
									)}
								</p>
							</div>
						);
					})}
				</div>
			)}
			{tools && (
				<div className="mt-auto flex flex-wrap gap-x-4 pt-2 text-faint text-xs">
					<span>{t("stats.ops.turns", { n: statCount(cur.turns) })}</span>
					<span>{t("stats.ops.tools", { n: statCount(cur.toolCalls) })}</span>
					{cur.turns > 0 && (
						<span>
							{t("stats.ops.perTurn", { v: statCost(cur.costUsd / cur.turns) })}
						</span>
					)}
				</div>
			)}
		</StatsCard>
	);
}

function Tools({ scope }: { scope: StatsScope }): ReactNode {
	const { t } = useTranslation();
	const { model: _m, provider: _p, ...q } = scope;
	const query = useToolStats({ ...q, limit: 8 });
	const rows = (query.data?.tools ?? []).filter((r) => r.calls > 0);
	const max = Math.max(0.01, ...rows.map((r) => r.errors / r.calls));
	const grid =
		"grid grid-cols-[minmax(0,1fr)_64px_44px_48px] items-center gap-2";
	return (
		<div data-testid="table-tool" className="flex flex-1 flex-col text-xs">
			<LoadError query={query} />
			{!query.data && query.isPending && (
				<Skeleton variant="block" height={220} />
			)}
			{query.data && rows.length === 0 && (
				<EmptyLine>{t("stats.noUsage.period")}</EmptyLine>
			)}
			{rows.length > 0 && (
				<div className={`${grid} h-7 text-faint`}>
					<span>{t("stats.ops.toolName")}</span>
					<span />
					<span className="text-right">{t("stats.ops.calls")}</span>
					<span className="text-right">{t("stats.ops.failed")}</span>
				</div>
			)}
			{rows.map((r) => (
				<div
					key={r.tool}
					className={`${grid} min-h-[30px] border-border border-t`}
				>
					<span className="truncate" title={r.tool}>
						{r.tool === OTHER_KEY ? t("stats.other") : r.tool}
					</span>
					<ShareBar share={r.errors / r.calls / max} color="--viz-5" />
					<span className="text-right text-muted">{statCount(r.calls)}</span>
					<span className="text-right font-medium">
						{pct(r.errors / r.calls)}
					</span>
				</div>
			))}
		</div>
	);
}
