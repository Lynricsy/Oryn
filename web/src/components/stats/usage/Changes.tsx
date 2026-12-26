/**
 * 为什么变多 / 变少：从前一段一步步走到这段时间。宽的地方是竖着的瀑布图，名字最多两行，指着或聚焦时浮层写全名与前后两个数；
 * 窄的地方每行一项，名字占一整行。点一项只看它。各项变化量之和等于总变化（`stats/usage/changes` 保证）。
 */
import { type CSSProperties, type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../../api/client";
import { type StatsScope, useUsageChanges } from "../../../api/stats-queries";
import { ChartTooltip } from "../../charts/ChartTooltip";
import { useElementWidth } from "../../files/hooks";
import { LoadError, Skeleton } from "../../ui/QueryState";
import { Segmented } from "../../ui/Segmented";
import { formatMetric, type GroupDim, signedMetric } from "../format";
import { StatsCard } from "../StatsCard";
import { useStatsSize } from "../size";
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
	/** 这一项前一段、这段时间各是多少 */
	was?: number;
	is?: number;
}

const colorOf = (s: Step): string =>
	s.kind === "start"
		? "var(--stats-bar-on)"
		: s.kind === "end"
			? "var(--stats-total)"
			: s.to >= s.from
				? "var(--viz-4)"
				: "var(--viz-3)";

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
				was: c.previous,
				is: c.current,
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
	const size = useStatsSize();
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
	// 换条件时重放一遍入场
	const key = `${dim}:${unit}:${scope.from}`;
	const view: ViewProps = {
		steps,
		max: Math.max(1e-9, ...steps.map((s) => Math.max(s.from, s.to))),
		stale,
		text: (s) =>
			s.kind === "start" || s.kind === "end"
				? formatMetric(unit, s.to)
				: signedMetric(unit, s.to - s.from),
		format: (v) => formatMetric(unit, v),
		onOpen: (group) => onOpen(dim, group),
	};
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
			{size === "s" ? (
				<Rows key={key} {...view} />
			) : (
				<Waterfall key={key} {...view} was={prevLabel} is={currentLabel} />
			)}
		</StatsCard>
	);
}

interface ViewProps {
	steps: Step[];
	/** 最高处的值 */
	max: number;
	/** 留着的是上一个条件的数：先不能点 */
	stale: boolean;
	text: (s: Step) => string;
	format: (v: number) => string;
	onOpen: (group: string) => void;
}

const isEdge = (s: Step): boolean => s.kind === "start" || s.kind === "end";

/** 一项的外壳：能点的是按钮，合计与其余只是一格。 */
function Item({
	step,
	stale,
	onOpen,
	className,
	children,
}: {
	step: Step;
	stale: boolean;
	onOpen: (group: string) => void;
	className: string;
	children: ReactNode;
}): ReactNode {
	const group = step.group;
	return group ? (
		<button
			type="button"
			data-change={group}
			disabled={stale}
			onClick={() => onOpen(group)}
			className={`${className} hover:bg-hover`}
		>
			{children}
		</button>
	) : (
		<div className={className}>{children}</div>
	);
}

/** 柱宽：每格的 62%，最宽 64px */
const BAR = "min(64px, 62%)";
const HALF_BAR = "min(32px, 31%)";

function Waterfall({
	steps,
	max,
	stale,
	text,
	format,
	onOpen,
	was,
	is,
}: ViewProps & { was: string; is: string }): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	const width = useElementWidth(ref, 600);
	const [hot, setHot] = useState<number | null>(null);
	const cur = hot === null ? undefined : steps[hot];
	return (
		<div
			ref={ref}
			className={`relative flex flex-1 flex-col transition-opacity duration-150 ${stale ? "opacity-60" : ""}`}
		>
			<ol
				className="-mx-1 grid flex-1"
				style={{
					gridTemplateColumns: `repeat(${steps.length}, minmax(0, 1fr))`,
				}}
			>
				{steps.map((s, i) => {
					const lo = (Math.min(s.from, s.to) / max) * 100;
					const hi = (Math.max(s.from, s.to) / max) * 100;
					return (
						<li
							key={s.key}
							className="flex"
							onPointerEnter={(e) => e.pointerType === "mouse" && setHot(i)}
							onPointerLeave={() => setHot(null)}
							onFocus={() => setHot(i)}
							onBlur={() => setHot(null)}
						>
							<Item
								step={s}
								stale={stale}
								onOpen={onOpen}
								className="flex w-full min-w-0 flex-col rounded-md text-center text-[11px] leading-snug"
							>
								<span className="relative block min-h-44 w-full flex-1 border-border-strong border-b">
									{/* 上方留一行给最高那根的读数 */}
									<span className="absolute inset-x-0 top-6 bottom-0">
										{i < steps.length - 1 && (
											<i
												aria-hidden
												className="absolute border-border-strong border-t border-dashed"
												style={{
													bottom: `${(s.to / max) * 100}%`,
													left: `calc(50% + ${HALF_BAR})`,
													width: `calc(100% - ${BAR})`,
												}}
											/>
										)}
										<i
											aria-hidden
											className="stats-rise -translate-x-1/2 absolute left-1/2 min-h-0.5 rounded-[4px]"
											style={
												{
													"--i": i * 5,
													bottom: `${lo}%`,
													height: `${hi - lo}%`,
													width: BAR,
													opacity: s.kind === "rest" ? 0.5 : 1,
													background: colorOf(s),
												} as CSSProperties
											}
										/>
										<span
											className="absolute inset-x-0 whitespace-nowrap font-semibold text-fg"
											style={{ bottom: `calc(${hi}% + 4px)` }}
										>
											{text(s)}
										</span>
									</span>
								</span>
								<span
									className={`mx-0.5 mt-1.5 mb-1 line-clamp-2 h-8 text-balance [overflow-wrap:anywhere] ${isEdge(s) ? "font-medium text-fg first-letter:uppercase" : "text-muted"}`}
								>
									{s.name}
									{s.extra && <span className="text-faint"> {s.extra}</span>}
								</span>
							</Item>
						</li>
					);
				})}
			</ol>
			{cur && hot !== null && cur.kind === "item" && (
				<ChartTooltip
					below
					title={[cur.name, cur.extra].filter(Boolean).join(" · ")}
					rows={[
						{ key: "is", label: is, value: format(cur.is ?? 0) },
						{ key: "was", label: was, value: format(cur.was ?? 0) },
					]}
					x={((hot + 0.5) / steps.length) * width}
					width={width}
				/>
			)}
		</div>
	);
}

function Rows({ steps, max, stale, text, onOpen }: ViewProps): ReactNode {
	return (
		<ol
			className={`flex flex-col transition-opacity duration-150 ${stale ? "opacity-60" : ""}`}
		>
			{steps.map((s, i) => (
				<li key={s.key}>
					<Item
						step={s}
						stale={stale}
						onOpen={onOpen}
						className="-mx-2 grid min-h-8 w-[calc(100%+1rem)] grid-cols-[minmax(0,1fr)_72px] items-center gap-x-3 rounded-md px-2 pb-1.5 text-left text-xs"
					>
						<span
							className={`min-w-0 py-1 leading-snug [overflow-wrap:anywhere] ${isEdge(s) ? "font-medium text-fg first-letter:uppercase" : "text-muted"}`}
						>
							{s.name}
							{s.extra && <span className="text-faint"> {s.extra}</span>}
						</span>
						<span
							className={`text-right text-fg ${isEdge(s) ? "font-semibold" : "font-medium"}`}
						>
							{text(s)}
						</span>
						<span aria-hidden className="relative col-span-2 h-2">
							<i
								className="stats-grow absolute inset-y-0 min-w-0.5 rounded-[3px]"
								style={
									{
										"--i": i,
										left: `${(Math.min(s.from, s.to) / max) * 100}%`,
										width: `${(Math.abs(s.to - s.from) / max) * 100}%`,
										opacity: s.kind === "rest" ? 0.5 : 1,
										background: colorOf(s),
									} as CSSProperties
								}
							/>
						</span>
					</Item>
				</li>
			))}
		</ol>
	);
}
