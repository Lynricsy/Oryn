/** 活动（每天一格，近一年）与按小时的分布。读数写在标题行，不弹浮层。 */

import { type ReactNode, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { UsageStats } from "../../../api/stats-queries";
import { type HeatDay, Heatmap } from "../../charts/Heatmap";
import {
	type Selection,
	stepSelection,
	useOutsideDismiss,
} from "../../charts/StackedBars";
import { Button } from "../../ui/primitives";
import { dayText, formatMetric, formatShare, metricOf } from "../format";
import { StatsCard } from "../StatsCard";
import { useStatsSize } from "../size";
import type { MetricKey } from "../statsParams";

/** 连续有用量的天数：到最后一天为止的（最后一天还没用时算到前一天）、最长的。 */
export function streaks(used: readonly boolean[]): {
	current: number;
	longest: number;
} {
	let run = 0;
	let longest = 0;
	// 走到最后一天之前先记下来：今天还没用时，沿用到昨天为止的
	let before = 0;
	for (const on of used) {
		before = run;
		run = on ? run + 1 : 0;
		longest = Math.max(longest, run);
	}
	const current = run > 0 ? run : before;
	return { current, longest };
}

export interface ActivityDay {
	/** 本地零点 */
	start: number;
	value: number;
	/** 这天有没有记录：只用了没有标价的模型时花费是 0，也算有 */
	active: boolean;
}

export function Activity({
	kind = "usage",
	data,
	format,
	firstDay,
	from,
	to,
	onOpen,
	className = "",
	dimmed,
}: {
	/** 说的是用量还是交付 */
	kind?: "usage" | "output";
	/** 从周一起逐日 */
	data: ActivityDay[];
	format: (v: number) => string;
	/** 最早有记录那天的本地零点 */
	firstDay: number;
	/** 所选范围 */
	from: number;
	to: number;
	onOpen: (dayStart: number) => void;
	className?: string;
	/** 留着的是上一个条件的数 */
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const words = kind === "output" ? "shippedDays" : "activity";
	const compact = useStatsSize() === "s";
	const card = useRef<HTMLElement>(null);
	const [sel, setSel] = useState<Selection | null>(null);
	useOutsideDismiss(card, sel, () => setSel(null));
	const days = useMemo<HeatDay[]>(
		() =>
			data.map((d) => ({
				start: d.start,
				value: d.start < firstDay ? null : d.value,
			})),
		[data, firstDay],
	);
	const known = days.flatMap((d) =>
		d.value === null ? [] : [{ ...d, value: d.value }],
	);
	const active = new Set(data.filter((d) => d.active).map((d) => d.start));
	const used = known.filter((d) => active.has(d.start));
	const { current, longest } = streaks(known.map((d) => active.has(d.start)));
	const top = used.reduce<(typeof used)[number] | undefined>(
		(a, d) => (a && a.value >= d.value ? a : d),
		undefined,
	);
	const sum = used.reduce((a, d) => a + d.value, 0);
	const read = (d: HeatDay) =>
		`${dayText(d.start, true)} ${active.has(d.start) ? format(d.value ?? 0) : t(`stats.${words}.none`)}`;
	const cur = sel ? days[sel.i] : undefined;
	const facts: ["days" | "average" | "streak" | "longest" | "top", string][] = [
		[
			"days",
			t("stats.activity.ofDays", { n: used.length, total: known.length }),
		],
		["average", used.length ? format(sum / used.length) : "—"],
		["streak", t("stats.activity.n", { n: current })],
		["longest", t("stats.activity.n", { n: longest })],
		["top", top ? `${dayText(top.start)} ${format(top.value)}` : "—"],
	];
	return (
		<StatsCard
			ref={card}
			testId="stats-activity"
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""} ${className}`}
			title={t(`stats.${words}.title`)}
			action={
				cur &&
				cur.value !== null && (
					<>
						<span className="text-fg text-xs">{read(cur)}</span>
						{sel?.pinned && (
							<Button size="sm" onClick={() => onOpen(cur.start)}>
								{t("stats.main.openDay")}
							</Button>
						)}
					</>
				)
			}
		>
			<Heatmap
				days={days}
				from={from}
				to={to}
				selected={sel}
				onSelect={setSel}
				onOpen={(d) => onOpen(d.start)}
				ariaLabel={`${t(`stats.${words}.title`)}，${t(`stats.${words}.days`)} ${facts[0]?.[1]}，${t("stats.activity.top")} ${facts[4]?.[1]}`}
				describe={read}
			/>
			<dl
				className={`mt-auto grid gap-y-2 pt-3 text-xs ${compact ? "grid-cols-2" : "grid-cols-5"}`}
			>
				{facts.map(([k, v]) => (
					<div
						key={k}
						className={
							compact
								? ""
								: "border-border pl-3 first:pl-0 [&:not(:first-child)]:border-l"
						}
					>
						<dt className="truncate text-faint">
							{k === "days" || k === "average"
								? t(`stats.${words}.${k}`)
								: t(`stats.activity.${k}`)}
						</dt>
						<dd className="m-0 whitespace-nowrap font-medium text-fg">{v}</dd>
					</div>
				))}
			</dl>
		</StatsCard>
	);
}

/** 用量最集中的连续几小时 */
const BAND = 9;

export function busiestBand(values: readonly number[]): {
	from: number;
	sum: number;
} {
	let best = { from: 0, sum: 0 };
	for (let i = 0; i + BAND <= values.length; i++) {
		const sum = values.slice(i, i + BAND).reduce((a, b) => a + b, 0);
		if (sum > best.sum) best = { from: i, sum };
	}
	return best;
}

export function Hours({
	data,
	metric,
	sub,
	className = "",
	dimmed,
}: {
	/** `groupBy=hourOfDay`，24 组 */
	data: UsageStats;
	metric: MetricKey;
	/** 与所选范围不同时写明是哪一段 */
	sub?: string;
	className?: string;
	/** 留着的是上一个条件的数 */
	dimmed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const card = useRef<HTMLElement>(null);
	const [sel, setSel] = useState<Selection | null>(null);
	useOutsideDismiss(card, sel, () => setSel(null));
	const values = data.groups.map((g) => metricOf(metric, g));
	const total = values.reduce((a, b) => a + b, 0);
	const max = Math.max(0, ...values);
	const peak = values.indexOf(max);
	const band = busiestBand(values);
	const read = (i: number) =>
		`${t("stats.hours.slot", { a: i, b: i + 1 })} ${formatMetric(metric, values[i] ?? 0)} · ${formatShare(values[i] ?? 0, total)}`;
	const cur = sel?.i ?? null;
	return (
		<StatsCard
			ref={card}
			testId="stats-hours"
			className={`transition-opacity duration-150 ${dimmed ? "opacity-60" : ""} ${className}`}
			title={t("stats.hours.title")}
			sub={sub}
			action={
				cur !== null && <span className="text-fg text-xs">{read(cur)}</span>
			}
		>
			{/* biome-ignore lint/a11y/useSemanticElements: 不是 fieldset，是可聚焦的图表控件（方向键选小时） */}
			<div
				role="group"
				aria-label={`${t("stats.hours.title")}，${total > 0 ? t("stats.hours.busiest", { h: peak }) : t("stats.noUsage.period")}`}
				// biome-ignore lint/a11y/noNoninteractiveTabindex: 要能聚焦才能用方向键
				tabIndex={0}
				className="flex min-h-28 flex-1 touch-pan-y flex-col rounded-md focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-4"
				onKeyDown={(e) => stepSelection(e, values.length, sel, setSel)}
				onBlur={() => sel?.pinned && setSel(null)}
				onPointerLeave={(e) => e.pointerType !== "touch" && setSel(null)}
			>
				<div className="relative flex flex-1 border-border-strong border-b">
					{band.sum > 0 && (
						<span
							aria-hidden
							className="absolute inset-y-0 rounded-t-md bg-[color-mix(in_oklab,var(--brand)_7%,transparent)]"
							style={{
								left: `${(band.from / 24) * 100}%`,
								width: `${(BAND / 24) * 100}%`,
							}}
						/>
					)}
					{values.map((v, i) => (
						<span
							// biome-ignore lint/suspicious/noArrayIndexKey: 24 个钟点，位置就是身份
							key={i}
							data-hour={i}
							className="relative flex flex-1 items-end px-[0.6%]"
							onPointerEnter={(e) =>
								e.pointerType !== "touch" && setSel({ i, pinned: false })
							}
							onPointerUp={(e) =>
								e.pointerType === "touch" && setSel({ i, pinned: true })
							}
						>
							<i
								className="stats-rise block w-full rounded-t-[2.5px] transition-opacity duration-150"
								style={
									{
										"--i": i,
										height: v > 0 ? `max(2px, ${(v / max) * 94}%)` : 0,
										background:
											i === peak
												? "var(--stats-heat-4)"
												: "var(--stats-heat-2)",
										opacity: cur !== null && cur !== i ? 0.45 : 1,
									} as React.CSSProperties
								}
							/>
						</span>
					))}
				</div>
				<div aria-hidden className="relative mt-1 h-4 text-[11px] text-faint">
					{[0, 6, 12, 18, 23].map((h) => (
						<span
							key={h}
							className="-translate-x-1/2 absolute"
							style={{ left: `${((h + 0.5) / 24) * 100}%` }}
						>
							{h}
						</span>
					))}
				</div>
				<span className="sr-only" aria-live="polite">
					{sel?.pinned ? read(sel.i) : ""}
				</span>
			</div>
			{total > 0 && (
				<div className="flex flex-wrap gap-x-4 pt-2 text-faint text-xs">
					<span>{t("stats.hours.busiest", { h: peak })}</span>
					<span>
						{t("stats.hours.band", {
							a: band.from,
							b: band.from + BAND,
							p: formatShare(band.sum, total),
						})}
					</span>
				</div>
			)}
		</StatsCard>
	);
}
