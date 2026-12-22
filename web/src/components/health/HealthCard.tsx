/**
 * 健康卡片（M57，`health_card`）：睡眠、活动、趋势、运动四种。与声明式视图用同一块瓷面，但各自独立：参数固定、没有交互。
 * 每张卡只有一个主数字，其余都是辅助；分类色取 `--viz-*`，图形旁总有文字数值，不只靠颜色区分。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	dayTime,
	HEALTH_METRICS,
	type HealthCardView,
	type HealthMetric,
	type SleepStage,
} from "../../lib/health-card";
import { Icon, type IconName } from "../ui/icons";
import { VIEW_DESC, VIEW_HEAD, VIEW_SURFACE, VIEW_TITLE } from "../view/shell";

type Of<K extends HealthCardView["kind"]> = Extract<
	HealthCardView,
	{ kind: K }
>;

const KIND_ICON: Record<HealthCardView["kind"], IconName> = {
	sleep: "moon",
	activity: "footprints",
	trend: "chart",
	workout: "timer",
};

const STAGE_COLOR: Record<SleepStage, string> = {
	deep: "var(--viz-1)",
	core: "color-mix(in oklab, var(--viz-1) 45%, var(--panel))",
	rem: "var(--viz-3)",
	awake: "var(--line-strong)",
};

function useHealthFormat() {
	const { t, i18n } = useTranslation();
	const number = (v: number, digits = 0) =>
		new Intl.NumberFormat(i18n.language, {
			maximumFractionDigits: digits,
		}).format(v);
	const metric = (m: HealthMetric, v: number) =>
		t(`healthCard.unit.${HEALTH_METRICS[m].unit}`, {
			value: number(v, HEALTH_METRICS[m].digits),
		});
	const duration = (minutes: number) => {
		const total = Math.round(minutes);
		const h = Math.floor(total / 60);
		const m = total % 60;
		if (!h) return t("healthCard.duration.m", { m });
		return m
			? t("healthCard.duration.hm", { h, m })
			: t("healthCard.duration.h", { h });
	};
	const day = (d: string, weekday = false) =>
		new Intl.DateTimeFormat(i18n.language, {
			month: "short",
			day: "numeric",
			...(weekday ? { weekday: "short" } : {}),
		}).format(dayTime(d));
	/** 时长类指标写成几小时几分，其余写数值加单位。 */
	const value = (m: HealthMetric, v: number) =>
		m === "sleep" || m === "workouts" ? duration(v) : metric(m, v);
	return { t, number, duration, day, value };
}

function Hero({
	children,
	aside,
}: {
	children: ReactNode;
	aside?: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
			<span className="font-semibold text-2xl text-fg tabular-nums leading-8 tracking-tight">
				{children}
			</span>
			{aside && (
				<span className="text-muted text-xs tabular-nums">{aside}</span>
			)}
		</div>
	);
}

/** 目标进度条；超过目标时填满，数字照实写。 */
function Progress({ value, goal }: { value: number; goal: number }): ReactNode {
	return (
		<div aria-hidden className="h-1.5 overflow-hidden rounded-full bg-raised">
			<div
				className="h-full rounded-full"
				style={{
					width: `${Math.min(value / goal, 1) * 100}%`,
					background: "var(--viz-1)",
				}}
			/>
		</div>
	);
}

function SleepBody({ card }: { card: Of<"sleep"> }): ReactNode {
	const { t, duration } = useHealthFormat();
	return (
		<>
			<Hero
				aside={
					card.start && card.end
						? t("healthCard.sleep.span", { start: card.start, end: card.end })
						: undefined
				}
			>
				{duration(card.minutes)}
			</Hero>
			{card.goal && (
				<div className="flex flex-col gap-1.5">
					<Progress value={card.minutes} goal={card.goal} />
					<span className="text-muted text-xs">
						{t("healthCard.goal", { goal: duration(card.goal) })}
					</span>
				</div>
			)}
			{card.stages.length > 0 && (
				<>
					<div
						aria-hidden
						className="flex h-3 gap-0.5 overflow-hidden rounded-full"
					>
						{card.stages.map((s) => (
							<span
								key={s.stage}
								className="min-w-0.5"
								style={{
									flex: `${s.minutes} 1 0`,
									background: STAGE_COLOR[s.stage],
								}}
							/>
						))}
					</div>
					<dl className="m-0 grid grid-cols-2 gap-x-4 gap-y-2 @md:grid-cols-4">
						{card.stages.map((s) => (
							<div key={s.stage} className="flex min-w-0 flex-col">
								<dt className="flex items-center gap-1.5 text-muted text-xs">
									<span
										aria-hidden
										className="size-2 shrink-0 rounded-full"
										style={{ background: STAGE_COLOR[s.stage] }}
									/>
									{t(`healthCard.stage.${s.stage}`)}
								</dt>
								<dd className="m-0 text-fg text-sm tabular-nums">
									{duration(s.minutes)}
								</dd>
							</div>
						))}
					</dl>
				</>
			)}
		</>
	);
}

function ActivityBody({ card }: { card: Of<"activity"> }): ReactNode {
	const { t, value } = useHealthFormat();
	return (
		<dl className="m-0 grid grid-cols-1 gap-x-6 gap-y-3.5 @md:grid-cols-2">
			{card.items.map((it) => (
				<div key={it.metric} className="flex min-w-0 flex-col gap-1">
					<dt className="text-muted text-xs">
						{t(`healthCard.metric.${it.metric}`)}
					</dt>
					<dd className="m-0 flex flex-col gap-1.5">
						<span className="flex flex-wrap items-baseline justify-between gap-x-3">
							<span className="font-semibold text-fg text-lg tabular-nums leading-6">
								{value(it.metric, it.value)}
							</span>
							{it.goal && (
								<span className="text-muted text-xs tabular-nums">
									{t("healthCard.goal", { goal: value(it.metric, it.goal) })}
								</span>
							)}
						</span>
						{it.goal && <Progress value={it.value} goal={it.goal} />}
					</dd>
				</div>
			))}
		</dl>
	);
}

const DAY_MS = 86_400_000;
const PLOT_H = 100;

/** 每日一格：缺数据的日子空着，不补零也不连线。累计量画柱（从 0 起），测量值画线（按数据范围留白）。 */
function TrendPlot({ card }: { card: Of<"trend"> }): ReactNode {
	const { total } = HEALTH_METRICS[card.metric];
	const first = dayTime(card.points[0]?.date ?? "");
	// 夏令时那天不是 24 小时，取整到天
	const at = (d: string) => Math.round((dayTime(d) - first) / DAY_MS);
	const slots = at(card.points[card.points.length - 1]?.date ?? "") + 1;
	const values = card.points.map((p) => p.value);
	if (card.baseline !== undefined) values.push(card.baseline);
	const high = Math.max(...values);
	const low = total ? 0 : Math.min(...values);
	const pad = total ? 0 : (high - low || Math.max(high, 1) * 0.1) * 0.15;
	const bottom = low - pad;
	const range = high + pad - bottom || 1;
	const y = (v: number) => PLOT_H - ((v - bottom) / range) * PLOT_H;
	const runs: { x: number; y: number }[][] = [];
	let last = Number.NaN;
	for (const p of card.points) {
		const i = at(p.date);
		const dot = { x: i + 0.5, y: y(p.value) };
		if (i === last + 1) runs[runs.length - 1]?.push(dot);
		else runs.push([dot]);
		last = i;
	}
	return (
		<svg
			aria-hidden="true"
			viewBox={`0 0 ${slots} ${PLOT_H}`}
			preserveAspectRatio="none"
			className="block h-28 w-full overflow-visible"
		>
			{total
				? card.points.map((p) => (
						<rect
							key={p.date}
							x={at(p.date) + 0.15}
							width={0.7}
							y={y(p.value)}
							height={PLOT_H - y(p.value)}
							fill="var(--viz-1)"
						/>
					))
				: runs.map((run) => (
						// 单独一天也画得出来：零长的线段加圆头是一个点
						<path
							key={run[0]?.x}
							d={`M${run.map((d) => `${d.x} ${d.y}`).join("L")}${run.length === 1 ? "h0" : ""}`}
							fill="none"
							stroke="var(--viz-1)"
							strokeWidth={run.length === 1 ? 5 : 2}
							strokeLinecap="round"
							strokeLinejoin="round"
							vectorEffect="non-scaling-stroke"
						/>
					))}
			{card.baseline !== undefined && (
				<line
					x1={0}
					x2={slots}
					y1={y(card.baseline)}
					y2={y(card.baseline)}
					stroke="var(--text-faint)"
					strokeDasharray="4 4"
					vectorEffect="non-scaling-stroke"
				/>
			)}
		</svg>
	);
}

function TrendBody({ card }: { card: Of<"trend"> }): ReactNode {
	const { t, value, day } = useHealthFormat();
	const values = card.points.map((p) => p.value);
	const from = card.points[0]?.date ?? "";
	const to = card.points[card.points.length - 1]?.date ?? "";
	const mean = values.reduce((a, b) => a + b, 0) / values.length;
	const show = (v: number) => value(card.metric, v);
	return (
		<>
			<Hero
				aside={t("healthCard.trend.range", {
					low: show(Math.min(...values)),
					high: show(Math.max(...values)),
				})}
			>
				{show(mean)}
				<span className="ml-2 font-normal text-muted text-xs tracking-normal">
					{t("healthCard.trend.mean", {
						metric: t(`healthCard.metric.${card.metric}`),
						days: values.length,
					})}
				</span>
			</Hero>
			<div className="flex flex-col gap-1.5">
				<TrendPlot card={card} />
				<div className="flex justify-between text-faint text-xs tabular-nums">
					<span>{day(from)}</span>
					<span>{day(to)}</span>
				</div>
			</div>
			{card.baseline !== undefined && (
				<p className="m-0 text-muted text-xs">
					{t("healthCard.trend.baseline", { value: show(card.baseline) })}
				</p>
			)}
		</>
	);
}

function WorkoutBody({ card }: { card: Of<"workout"> }): ReactNode {
	const { t, duration, value } = useHealthFormat();
	const facts = [
		["distance", card.distanceKm, "distance"],
		["energy", card.energyKcal, "activeEnergy"],
		["avgHeartRate", card.avgHeartRate, "heartRate"],
		["maxHeartRate", card.maxHeartRate, "heartRate"],
	] as const;
	const shown = facts.filter((f) => f[1] !== undefined);
	return (
		<>
			<Hero
				aside={
					card.start
						? t("healthCard.workout.start", { start: card.start })
						: undefined
				}
			>
				{duration(card.minutes)}
				<span className="ml-2 font-normal text-muted text-sm tracking-normal">
					{t(`healthCard.workoutType.${card.type}`, {
						defaultValue: t("healthCard.workoutType.other"),
					})}
				</span>
			</Hero>
			{shown.length > 0 && (
				<dl className="m-0 grid grid-cols-2 gap-x-4 gap-y-2.5 @md:grid-cols-4">
					{shown.map(([key, v, metric]) => (
						<div key={key} className="flex min-w-0 flex-col">
							<dt className="text-muted text-xs">
								{t(`healthCard.workout.${key}`)}
							</dt>
							<dd className="m-0 text-fg text-sm tabular-nums">
								{value(metric, v ?? 0)}
							</dd>
						</div>
					))}
				</dl>
			)}
		</>
	);
}

function Body({ card }: { card: HealthCardView }): ReactNode {
	switch (card.kind) {
		case "sleep":
			return <SleepBody card={card} />;
		case "activity":
			return <ActivityBody card={card} />;
		case "trend":
			return <TrendBody card={card} />;
		case "workout":
			return <WorkoutBody card={card} />;
	}
}

export function HealthCard({ card }: { card: HealthCardView }): ReactNode {
	const { day } = useHealthFormat();
	return (
		<section
			aria-label={card.title}
			data-health-card={card.kind}
			className={`${VIEW_SURFACE} max-w-[32rem]`}
		>
			<header className="flex items-center gap-2.5 px-4.5 pt-4">
				<span
					aria-hidden
					className="view-seal grid size-[1.875rem] shrink-0 place-items-center rounded-[9px] text-muted"
				>
					<Icon name={KIND_ICON[card.kind]} size={16} />
				</span>
				<div className={VIEW_HEAD}>
					<h3 className={VIEW_TITLE}>{card.title}</h3>
					{card.date && <p className={VIEW_DESC}>{day(card.date, true)}</p>}
				</div>
			</header>
			<div className="flex min-w-0 flex-col gap-3.5 px-4.5 pt-3 pb-4.5">
				<Body card={card} />
				{card.note && (
					<p className="m-0 text-pretty text-muted text-sm leading-relaxed">
						{card.note}
					</p>
				)}
			</div>
		</section>
	);
}
