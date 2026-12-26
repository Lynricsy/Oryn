/**
 * 为什么变多 / 变少：从前一段一步步走到这段时间，每行一项。名字占一整列、放不下就换行，所以长线程名总能看全；
 * 点一行只看这一项。各行变化量之和等于总变化（`stats/usage/changes` 保证）。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../../api/client";
import { type StatsScope, useUsageChanges } from "../../../api/stats-queries";
import { LoadError, Skeleton } from "../../ui/QueryState";
import { Segmented } from "../../ui/Segmented";
import { formatMetric, type GroupDim, signedMetric } from "../format";
import { StatsCard } from "../StatsCard";
import type { MetricKey } from "../statsParams";
import { nameGroups } from "./series";

type ChangesBy = "thread" | "model" | "project";

interface Step {
	key: string;
	name: string;
	extra?: string;
	/** 起点、终点（累计值） */
	from: number;
	to: number;
	kind: "start" | "end" | "item" | "rest";
	/** 点了只看的那个分组 */
	group?: string;
}

/** 把变化排成一条走得通的路：前一段 → 各项 → 其余 → 这段时间。先列与总方向一致的。 */
export function changeSteps(
	d: Schemas["UsageChanges"],
	text: {
		start: string;
		end: string;
		rest: (dir: "up" | "down", n: number, whole: boolean) => string;
		name: (key: string, label?: string) => { name: string; extra?: string };
	},
): Step[] {
	const up = d.current >= d.previous;
	const lead = up ? d.up : d.down;
	const other = up ? d.otherUp : d.otherDown;
	const back = up ? d.down : d.up;
	const backRest = up ? d.otherDown : d.otherUp;
	const backDelta =
		back.reduce((a, c) => a + c.current - c.previous, 0) + backRest.delta;
	const backCount = back.length + backRest.count;
	const steps: Step[] = [
		{ key: ":start", name: text.start, from: 0, to: d.previous, kind: "start" },
	];
	let at = d.previous;
	const add = (s: Omit<Step, "from" | "to">, delta: number) => {
		steps.push({ ...s, from: at, to: at + delta });
		at += delta;
	};
	for (const c of lead)
		add(
			{
				key: c.key,
				...text.name(c.key, c.label),
				kind: "item",
				group: c.key,
			},
			c.current - c.previous,
		);
	if (other.count > 0)
		add(
			{
				key: ":rest",
				name: text.rest(up ? "up" : "down", other.count, false),
				kind: "rest",
			},
			other.delta,
		);
	if (backCount > 0)
		add(
			{
				key: ":back",
				name: text.rest(up ? "down" : "up", backCount, true),
				kind: "rest",
			},
			backDelta,
		);
	steps.push({
		key: ":end",
		name: text.end,
		from: 0,
		to: d.current,
		kind: "end",
	});
	return steps;
}

export function Changes({
	scope,
	compare,
	metric,
	dims,
	prevLabel,
	currentLabel,
	onOpen,
	ready,
	pollMs,
	className = "",
}: {
	scope: StatsScope;
	compare: { compareFrom: number; compareTo: number };
	metric: MetricKey;
	dims: readonly ChangesBy[];
	prevLabel: string;
	currentLabel: string;
	onOpen: (dim: GroupDim, key: string) => void;
	/** 首屏的数到了才取，免得抢在它前面 */
	ready: boolean;
	pollMs?: number;
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [picked, setPicked] = useState<ChangesBy>("thread");
	const by = dims.includes(picked) ? picked : (dims[0] ?? "model");
	const { tz: _tz, ...range } = scope;
	const query = useUsageChanges(
		{ ...range, ...compare, by, metric },
		ready,
		pollMs,
	);
	const d = query.data;
	const stale = query.isPlaceholderData;
	// 换分组、换指标时先留着上一份：名字与数字按它自己的分组和指标写
	const dim = d?.by ?? by;
	const unit = d?.metric ?? metric;
	const names = nameGroups(dim, d ? [...d.up, ...d.down] : [], t);
	const steps = d
		? changeSteps(d, {
				start: prevLabel,
				end: currentLabel,
				rest: (dir, n, whole) =>
					t(
						`stats.changes.${whole ? "all" : "rest"}${dir === "up" ? "Up" : "Down"}`,
						{ n },
					),
				name: (key) => names.get(key) ?? { name: key },
			})
		: [];
	const max = Math.max(1e-9, ...steps.map((s) => Math.max(s.from, s.to)));
	const delta = d ? d.current - d.previous : 0;
	return (
		<StatsCard
			testId="stats-changes"
			className={className}
			title={t(
				!d
					? "stats.changes.title"
					: delta < 0
						? "stats.changes.down"
						: "stats.changes.up",
			)}
			sub={
				d &&
				t(
					delta === 0
						? "stats.changes.same"
						: delta < 0
							? "stats.changes.less"
							: "stats.changes.more",
					{ name: prevLabel, v: formatMetric(unit, Math.abs(delta)) },
				)
			}
			action={
				dims.length > 1 && (
					<Segmented<ChangesBy>
						label={t("stats.by.label")}
						value={by}
						options={dims}
						attr="data-changes-by"
						text={(k) =>
							t(k === "thread" ? "stats.filter.thread" : `stats.by.${k}`)
						}
						onChange={setPicked}
					/>
				)
			}
		>
			<LoadError query={query} />
			{!d && query.isPending && <Skeleton variant="block" height={280} />}
			<ol
				key={`${dim}:${unit}:${scope.from}`}
				className={`flex flex-1 flex-col justify-between transition-opacity duration-150 ${stale ? "opacity-60" : ""}`}
			>
				{steps.map((s, i) => {
					const lo = Math.min(s.from, s.to) / max;
					const hi = Math.max(s.from, s.to) / max;
					const edge = s.kind === "start" || s.kind === "end";
					const next = steps[i + 1];
					const group = s.group;
					const body = (
						<>
							<span
								className={`min-w-0 py-1 leading-snug [overflow-wrap:anywhere] ${edge ? "font-medium text-fg first-letter:uppercase" : "text-muted"}`}
							>
								{s.name}
								{s.extra && <span className="text-faint"> {s.extra}</span>}
							</span>
							<span
								aria-hidden
								className="relative order-3 col-span-2 h-2.5 self-center @xl:order-none @xl:col-span-1 @xl:h-full @xl:self-stretch"
							>
								{next && (
									<i
										className="absolute top-1/2 h-full w-px border-border-strong border-l border-dashed @max-xl:hidden"
										style={{ left: `${(s.to / max) * 100}%` }}
									/>
								)}
								<i
									className="stats-grow -translate-y-1/2 absolute top-1/2 h-3.5 min-w-0.5 rounded-[3px] @max-xl:h-2"
									style={
										{
											"--i": i,
											left: `${lo * 100}%`,
											width: `${(hi - lo) * 100}%`,
											opacity: s.kind === "rest" ? 0.5 : 1,
											background:
												s.kind === "start"
													? "var(--stats-bar-on)"
													: s.kind === "end"
														? "var(--stats-total)"
														: s.to >= s.from
															? "var(--viz-4)"
															: "var(--viz-3)",
										} as React.CSSProperties
									}
								/>
							</span>
							<span
								className={`text-right ${edge ? "font-semibold text-fg" : "font-medium text-fg"}`}
							>
								{edge
									? formatMetric(unit, s.to)
									: signedMetric(unit, s.to - s.from)}
							</span>
						</>
					);
					const cls =
						"-mx-2 grid min-h-8 grid-cols-[minmax(0,1fr)_72px] items-center gap-x-3 rounded-md px-2 text-left text-xs @max-xl:pb-1.5 @xl:grid-cols-[minmax(0,1.05fr)_minmax(0,1fr)_64px]";
					return (
						<li key={s.key}>
							{group ? (
								<button
									type="button"
									data-change={group}
									disabled={stale}
									onClick={() => onOpen(dim, group)}
									className={`${cls} w-[calc(100%+1rem)] hover:bg-hover`}
								>
									{body}
								</button>
							) : (
								<div className={cls}>{body}</div>
							)}
						</li>
					);
				})}
			</ol>
		</StatsCard>
	);
}
