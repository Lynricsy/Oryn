/** 「顺不顺」这一组：一个 PR 从第一个提交到合入要多久、时间花在哪，以及哪些检查常失败、最慢。数据从 GitHub 取，打开这一组时才取。 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../../../api/client";
import {
	useRepoDelivery,
	useRetryRepoDelivery,
} from "../../../../api/repo-queries";
import { Card } from "../../../../components/ui/data";
import { EmptyState } from "../../../../components/ui/primitives";
import { LoadError, Skeleton } from "../../../../components/ui/QueryState";
import { Segmented } from "../../../../components/ui/Segmented";
import { dayKey, formatCount } from "../../../../lib/format";
import { useDayTitle } from "../day-title";
import { IssueAction } from "../IssueAction";
import { useAnalysis } from "./context";
import { inside, type Merge } from "./model";
import { Block, MORE, useStops, useWidth } from "./parts";
import { Tip, TipRow, tipProps } from "./tip";

type Pull = Schemas["ProjectRepoDeliveryPull"];
type Check = Schemas["ProjectRepoCheckStat"];

/** 少于这么多就看不出规律 */
export const PULLS_MIN = 8;
const CHECKS_MIN = 3;

const PHASES = ["write", "check", "wait"] as const;
const PHASE_COLOR = [
	"oklch(0.65 0.11 205)",
	"oklch(0.74 0.13 76)",
	"oklch(0.65 0.12 295)",
] as const;

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

function useSpan(): (ms: number) => string {
	const { t } = useTranslation();
	const one = (v: number) => String(Number(v.toFixed(v < 10 ? 1 : 0)));
	return (ms) =>
		ms < 1.5 * MIN
			? t("projectRepo.analysis.took.seconds", { n: Math.round(ms / 1000) })
			: ms < HOUR
				? t("projectRepo.analysis.took.minutes", { n: Math.round(ms / MIN) })
				: ms < DAY
					? t("projectRepo.analysis.took.hours", { n: one(ms / HOUR) })
					: t("projectRepo.analysis.took.days", { n: one(ms / DAY) });
}

const median = (xs: readonly number[]): number => {
	const v = [...xs].sort((a, b) => a - b);
	return ((v[(v.length - 1) >> 1] ?? 0) + (v[v.length >> 1] ?? 0)) / 2;
};

export function FlowGroup({
	pullOf,
}: {
	/** PR 编号 → 主线上的那次合入 */
	pullOf: ReadonlyMap<number, Merge>;
}): ReactNode {
	const { t } = useTranslation();
	const { project, model, at, since } = useAnalysis();
	const q = useRepoDelivery(project.id);
	const retry = useRetryRepoDelivery(project.id);
	const data = q.data;
	const pulls = useMemo(
		() =>
			(data?.pulls ?? []).flatMap((p) => {
				const merge = pullOf.get(p.number);
				return merge &&
					p.mergedAt >= since &&
					(!at ||
						merge.hits.some((h) => inside(model.files[h.file]?.path ?? "", at)))
					? [{ ...p, merge }]
					: [];
			}),
		[data, pullOf, since, at, model],
	);
	if (!data)
		return (
			<>
				<LoadError query={q} />
				{q.isPending && <Skeleton variant="block" height={320} />}
			</>
		);
	const checks = at ? [] : data.checks;
	const showPulls = pulls.length >= PULLS_MIN;
	const showChecks = checks.length >= CHECKS_MIN;
	// 检查比 PR 晚到，先占着位置
	const twoUp = showChecks || (data.pending && !at);
	const why = data.issue && t(`projectRepo.pull.issue.${data.issue.reason}`);
	const pending = data.pending && (
		<p
			role="status"
			data-testid="analysis-flow-pending"
			className="text-muted text-xs"
		>
			{t("projectRepo.analysis.flow.pending")}
		</p>
	);
	if (!showPulls && !showChecks)
		return pending ? (
			<>
				{pending}
				<Skeleton variant="block" height={320} />
			</>
		) : (
			<Card>
				{why ? (
					<EmptyState
						icon="alert"
						title={t("projectRepo.analysis.flow.failed")}
					>
						<div className="flex flex-col items-center gap-3">
							<p>{why}</p>
							<IssueAction issue={data.issue} retry={retry} />
						</div>
					</EmptyState>
				) : (
					<EmptyState
						icon="chart"
						title={t("projectRepo.analysis.flow.none")}
					/>
				)}
			</Card>
		);
	return (
		<>
			{why && (
				<div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-md bg-raised px-3 py-2 text-muted text-xs">
					<span className="min-w-0 flex-1">
						{t("projectRepo.analysis.flow.stale", { why })}
					</span>
					<IssueAction issue={data.issue} retry={retry} />
				</div>
			)}
			{pending}
			<div className="grid grid-cols-1 gap-3 min-[1100px]:grid-cols-12">
				{showPulls && (
					<div
						className={`flex min-w-0 ${twoUp ? "min-[1100px]:col-span-7" : "min-[1100px]:col-span-12"}`}
					>
						<LeadTimes pulls={pulls} />
					</div>
				)}
				{!showChecks && twoUp && (
					<div className="min-w-0 min-[1100px]:col-span-5">
						<Skeleton variant="block" height={320} />
					</div>
				)}
				{showChecks && (
					<div
						className={`flex min-w-0 ${showPulls ? "min-[1100px]:col-span-5" : "min-[1100px]:col-span-12"}`}
					>
						<Checks checks={checks} runs={data.runs} pullOf={pullOf} />
					</div>
				)}
			</div>
		</>
	);
}

const phasesOf = (p: Pull): [number, number, number] => [
	p.lastCommitAt - p.firstCommitAt,
	p.checkedAt - p.lastCommitAt,
	p.mergedAt - p.checkedAt,
];

function LeadTimes({
	pulls,
}: {
	pulls: (Pull & { merge: Merge })[];
}): ReactNode {
	const { t } = useTranslation();
	const day = useDayTitle();
	const { model, since, phone, open } = useAnalysis();
	const span = useSpan();
	const [ref, width] = useWidth<HTMLDivElement>();
	const height = phone ? 190 : 210;
	// 从早到晚，方向键沿时间走
	const rows = pulls.toReversed().map((p) => ({
		p,
		all: p.mergedAt - p.firstCommitAt,
		parts: phasesOf(p),
	}));
	const sums = PHASES.map((_, i) =>
		rows.reduce((s, r) => s + (r.parts[i] ?? 0), 0),
	);
	const total = sums.reduce((a, b) => a + b, 0) || 1;
	const { stop, setStop, onKeyDown } = useStops(rows.length);
	const typical = median(rows.map((r) => r.all));

	// 几分钟到几天差得远，纵轴取对数
	const lo = Math.log(3 * MIN);
	const hi = Math.log(Math.max(DAY, ...rows.map((r) => r.all)));
	const y = (ms: number) =>
		height -
		24 -
		((Math.log(Math.max(3 * MIN, ms)) - lo) / (hi - lo)) * (height - 36);
	const left = 48;
	const x = (ts: number) =>
		left +
		((ts - since) / Math.max(1, model.now - since)) * (width - left - 12);
	const share = (i: number) => Math.round(((sums[i] ?? 0) / total) * 100);
	const names = PHASES.map((id) => t(`projectRepo.analysis.lead.${id}`));
	return (
		<Block
			testId="analysis-lead"
			title={t("projectRepo.analysis.lead.title")}
			how={t("projectRepo.analysis.lead.how")}
			note={t("projectRepo.analysis.lead.count", {
				count: pulls.length,
				n: formatCount(pulls.length),
			})}
		>
			<p className="flex items-baseline gap-2">
				<b className="font-semibold text-2xl leading-none tracking-tight">
					{span(typical)}
				</b>
				<span className="text-faint text-xs">
					{t("projectRepo.analysis.lead.half")}
				</span>
			</p>
			<div aria-hidden className="mt-2.5 flex h-3 gap-[3px]">
				{PHASES.map((id, i) =>
					sums[i] ? (
						<span
							key={id}
							className="min-w-0.5 basis-0 rounded-xs"
							style={{ flexGrow: sums[i], background: PHASE_COLOR[i] }}
						/>
					) : null,
				)}
			</div>
			<div className="mt-1.5 mb-3 flex flex-wrap gap-x-4 gap-y-1">
				{PHASES.map((id, i) => (
					<button
						key={id}
						type="button"
						className="flex cursor-default items-center gap-1.5 whitespace-nowrap rounded-md text-xs"
						aria-description={t(`projectRepo.analysis.lead.${id}How`)}
						{...tipProps(() => (
							<Tip title={names[i]}>
								<p>{t(`projectRepo.analysis.lead.${id}How`)}</p>
								<p>
									{t("projectRepo.analysis.lead.share", {
										percent: share(i),
										typical: span(median(rows.map((r) => r.parts[i] ?? 0))),
									})}
								</p>
							</Tip>
						))}
					>
						<span
							aria-hidden
							className="size-2 rounded-[2.5px]"
							style={{ background: PHASE_COLOR[i] }}
						/>
						{names[i]}
						<span className="text-faint tabular-nums">{share(i)}%</span>
					</button>
				))}
			</div>
			{/* biome-ignore lint/a11y/noStaticElementInteractions: 方向键在点之间移动，焦点在里面的按钮上 */}
			<div
				ref={ref}
				className="relative"
				style={{ height }}
				onKeyDown={onKeyDown}
			>
				{width > 0 && (
					<>
						<svg width={width} height={height} aria-hidden className="block">
							{[10 * MIN, HOUR, 6 * HOUR, DAY, 3 * DAY, 10 * DAY]
								.filter((v) => Math.log(v) < hi)
								.map((v) => (
									<g key={v}>
										<path
											d={`M${left} ${y(v)}H${width}`}
											className="fill-none stroke-[color-mix(in_oklab,var(--text)_14%,transparent)] [stroke-dasharray:2_4]"
										/>
										<text x={0} y={y(v) + 4} className="fill-faint text-2xs">
											{span(v)}
										</text>
									</g>
								))}
							<path
								d={`M${left} ${y(typical)}H${width}`}
								className="fill-none stroke-fg [stroke-opacity:.55] [stroke-width:1.5]"
							/>
							<text x={left} y={height - 4} className="fill-faint text-2xs">
								{day(dayKey(since)).date}
							</text>
							<text
								x={width}
								y={height - 4}
								textAnchor="end"
								className="fill-faint text-2xs"
							>
								{day(dayKey(model.now)).date}
							</text>
						</svg>
						{rows.map(({ p, all, parts }, i) => (
							<button
								key={p.number}
								type="button"
								data-stop={i}
								tabIndex={stop === i ? 0 : -1}
								aria-label={`#${p.number}，${span(all)}`}
								onClick={() => {
									setStop(i);
									open({
										title: p.merge.title.title,
										facts: [
											`#${p.number}`,
											t("projectRepo.analysis.lead.total", { span: span(all) }),
											...parts.map((v, k) => `${names[k]} ${span(v)}`),
										],
										merges: [p.merge],
									});
								}}
								className="absolute size-2 rounded-full opacity-75 [corner-shape:round] after:absolute after:-inset-1 hover:z-10 hover:opacity-100 focus-visible:z-10"
								style={{
									left: x(p.mergedAt) - 4,
									top: y(all) - 4,
									background:
										PHASE_COLOR[parts.indexOf(Math.max(...parts)) as 0 | 1 | 2],
								}}
								{...tipProps(() => (
									<Tip title={`#${p.number}`} note={span(all)}>
										<p>{p.merge.title.title}</p>
										{parts.map((v, k) => (
											<TipRow
												key={PHASES[k]}
												color={PHASE_COLOR[k]}
												label={names[k]}
												value={span(v)}
											/>
										))}
									</Tip>
								))}
							/>
						))}
					</>
				)}
			</div>
		</Block>
	);
}

const CHECK_ROWS = 8;

function Checks({
	checks,
	runs,
	pullOf,
}: {
	checks: readonly Check[];
	runs: number;
	pullOf: ReadonlyMap<number, Merge>;
}): ReactNode {
	const { t } = useTranslation();
	const { open } = useAnalysis();
	const span = useSpan();
	const secs = (s: number) => span(s * 1000);
	const [by, setBy] = useState<"failed" | "slow">(
		checks.some((c) => c.failed) ? "failed" : "slow",
	);
	const [shown, setShown] = useState(CHECK_ROWS);
	const items =
		by === "failed"
			? checks.filter((c) => c.failed > 0)
			: [...checks].sort((a, b) => b.typicalSeconds - a.typicalSeconds);
	const longest = Math.max(1, ...checks.map((c) => c.slowSeconds));
	const pct = (s: number) => `${(s / longest) * 100}%`;
	const facts = (c: Check) => [
		t("projectRepo.analysis.checks.failed", { n: c.runs, failed: c.failed }),
		...(c.flaky
			? [t("projectRepo.analysis.checks.flaky", { count: c.flaky })]
			: []),
	];
	return (
		<Block
			testId="analysis-checks"
			title={t("projectRepo.analysis.checks.title")}
			how={t("projectRepo.analysis.checks.how")}
			note={t("projectRepo.analysis.checks.runs", {
				count: runs,
				n: formatCount(runs),
			})}
			actions={
				<Segmented
					label={t("projectRepo.analysis.checks.by")}
					value={by}
					options={["failed", "slow"] as const}
					attr="data-by"
					text={(v) => t(`projectRepo.analysis.checks.${v}Tab`)}
					onChange={(v) => {
						setBy(v);
						setShown(CHECK_ROWS);
					}}
				/>
			}
		>
			{items.length === 0 && (
				<p className="py-4 text-faint text-sm">
					{t("projectRepo.analysis.checks.allGood")}
				</p>
			)}
			<ul>
				{items.slice(0, shown).map((c) => (
					<li key={c.name}>
						<button
							type="button"
							className="-mx-2 grid min-h-9 w-[calc(100%+1rem)] grid-cols-[minmax(0,10.5rem)_minmax(0,1fr)_3.75rem_3.25rem] items-center gap-2.5 rounded-md px-2 text-left hover:bg-hover pointer-coarse:min-h-11 max-sm:grid-cols-[minmax(0,6rem)_minmax(0,1fr)_3.5rem_3rem] max-sm:gap-2"
							onClick={() =>
								open({
									title: c.name,
									facts: [
										...facts(c),
										t("projectRepo.analysis.checks.typical", {
											span: secs(c.typicalSeconds),
										}),
									],
									merges: c.failedPulls.flatMap((n) => pullOf.get(n) ?? []),
									ask: t("projectRepo.analysis.ask.check", {
										name: c.name,
										n: c.runs,
										failed: c.failed,
										flaky: c.flaky,
										span: secs(c.typicalSeconds),
									}),
								})
							}
							{...tipProps(() => (
								<Tip title={c.name}>
									{facts(c).map((f) => (
										<p key={f}>{f}</p>
									))}
									<p>
										{t("projectRepo.analysis.checks.usual", {
											typical: secs(c.typicalSeconds),
											slow: secs(c.slowSeconds),
										})}
									</p>
								</Tip>
							))}
						>
							<span className="truncate text-xs">
								{c.name}
								{c.flaky > 0 && (
									<span className="ml-1.5 text-2xs text-faint max-sm:hidden">
										{t("projectRepo.analysis.checks.flakyShort", {
											count: c.flaky,
										})}
									</span>
								)}
							</span>
							<span aria-hidden className="relative h-4">
								<span
									className="absolute top-1 h-2 rounded-xs"
									style={{
										left: pct(c.fastSeconds),
										right: `${100 - (c.slowSeconds / longest) * 100}%`,
										background: `color-mix(in oklab, ${PHASE_COLOR[1]} 55%, var(--panel))`,
									}}
								/>
								<span
									className="absolute top-px -ml-px h-3.5 w-[2.5px] rounded-full bg-fg"
									style={{ left: pct(c.typicalSeconds) }}
								/>
							</span>
							<span className="whitespace-nowrap text-right text-muted text-xs">
								{secs(c.typicalSeconds)}
							</span>
							<span className="whitespace-nowrap text-right tabular-nums">
								<b
									className={`font-semibold text-sm ${c.failed ? "text-err" : "text-faint"}`}
								>
									{c.failed}
								</b>
								<span className="text-2xs text-faint">/{c.runs}</span>
							</span>
						</button>
					</li>
				))}
			</ul>
			{items.length > shown && (
				<button
					type="button"
					className={MORE}
					onClick={() => setShown(items.length)}
				>
					{t("projectRepo.analysis.moreItems", { count: items.length - shown })}
				</button>
			)}
		</Block>
	);
}
