/**
 * 上下文分段的彩色堆叠量表、图例与分类表：信息面板的上下文卡与上下文报告对话框共用。
 * 分段数据见 `lib/context-segments.ts`；颜色是 index.css 的 `--ctx-*` 令牌，剩余空间不着色（轨道底色）。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { compactionHint } from "../../lib/compaction-boundaries";
import {
	type ContextBreakdown,
	type ContextPart,
	type ContextPartId,
	contextParts,
	formatShare,
	partTitle,
} from "../../lib/context-segments";
import { formatCount, formatTokens } from "../../lib/format";
import type { CompactionBoundaries } from "../../omp/types";
import { useThread } from "../../state/stores";
import { snapshotBranch } from "../../state/transcript";
import { Badge, type Tone } from "../ui/data";

const PART_COLOR: Record<ContextPartId, string> = {
	systemPrompt: "var(--ctx-system-prompt)",
	systemContext: "var(--ctx-system-context)",
	instructions: "var(--ctx-instructions)",
	skills: "var(--ctx-skills)",
	systemTools: "var(--ctx-system-tools)",
	builtinTools: "var(--ctx-system-tools)",
	customTools: "var(--ctx-system-context)",
	other: "var(--ctx-messages)",
	userMessages: "var(--ctx-user-messages)",
	assistantMessages: "var(--ctx-assistant-messages)",
	thinking: "var(--ctx-thinking)",
	toolCalls: "var(--ctx-tool-calls)",
	toolOutput: "var(--ctx-tool-output)",
	messages: "var(--ctx-messages)",
};

/** 占用偏高时用条外一圈描边表达阈值，分段照常着色。 */
const BAR_RING: Record<Tone, string> = {
	neutral: "inset-ring-1 inset-ring-border/70",
	accent: "inset-ring-1 inset-ring-border/70",
	ok: "inset-ring-1 inset-ring-border/70",
	frost: "inset-ring-1 inset-ring-border/70",
	warn: "ring-1 ring-warn",
	err: "ring-1 ring-err",
};

/** 当前线程的分段：报告还没取到时为 null。消息部分按当前转录估算拆分，拆不出时整段。 */
export function useContextParts(
	threadId: string,
	breakdown: ContextBreakdown | undefined,
): ContextPart[] | null {
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	return useMemo(
		() =>
			breakdown && breakdown.usedTokens > 0
				? contextParts(breakdown, entries, leaf, snapshotBranch)
				: null,
		[breakdown, entries, leaf],
	);
}

function usePartLabel() {
	const { t } = useTranslation();
	return (p: ContextPart, contextWindow: number) => {
		const name = t(`report.ctx.${p.id}`);
		const note = p.estimated ? t("report.ctx.estimated") : undefined;
		return { name, title: partTitle(name, p.tokens, contextWindow, note) };
	};
}

/** 非零项按占比从大到小：量表、图例、分类表都用这个顺序，条上的分段与图例一一对上。 */
function bySize(parts: readonly ContextPart[]): ContextPart[] {
	return parts.filter((p) => p.tokens > 0).sort((a, b) => b.tokens - a.tokens);
}

/** 信息面板图例只列最大的几类，其余并成「其他」，保证图例不超过两行。 */
const LEGEND_TOP = 3;

function Swatch({ id }: { id: ContextPartId }) {
	return (
		<i
			aria-hidden
			className="inline-block h-[7px] w-[7px] shrink-0 rounded-[2px]"
			style={{ background: PART_COLOR[id] }}
		/>
	);
}

/** 以整个窗口为基准，刻线不参与分段宽度计算。 */
export function ContextGauge({
	bounds,
	children,
}: {
	bounds?: CompactionBoundaries | null;
	children: ReactNode;
}) {
	const { t } = useTranslation();
	if (!bounds) return children;
	const { speculationPercent, thresholdPercent } = bounds;
	const hint = compactionHint(t, bounds);
	return (
		<div className="relative" title={hint}>
			{children}
			{speculationPercent !== null && speculationPercent < thresholdPercent && (
				<i
					aria-hidden
					className="pointer-events-none absolute -inset-y-0.5 -translate-x-1/2 border-faint border-l border-dashed"
					style={{ left: `${speculationPercent}%` }}
				/>
			)}
			<i
				aria-hidden
				className="pointer-events-none absolute -inset-y-0.5 w-0.5 -translate-x-1/2 rounded-full bg-fg"
				style={{ left: `${thresholdPercent}%` }}
			/>
		</div>
	);
}

/** 彩色堆叠量表：分段按占比从大到小，每段宽度 = tokens / 上下文窗口，剩余部分露出轨道。`compact`（卡片收起时的迷你条）段间不留缝。 */
export function ContextBar({
	parts,
	contextWindow,
	tone,
	label,
	compact = false,
	className = "",
}: {
	parts: readonly ContextPart[];
	contextWindow: number;
	tone: Tone;
	label: string;
	compact?: boolean;
	className?: string;
}): ReactNode {
	const describe = usePartLabel();
	const win = Math.max(1, contextWindow);
	const used = parts.reduce((a, p) => a + p.tokens, 0);
	return (
		// biome-ignore lint/a11y/useSemanticElements: 原生 <meter> 无法画分段
		<div
			role="meter"
			aria-label={label}
			aria-valuenow={Math.round((used / win) * 100)}
			aria-valuemin={0}
			aria-valuemax={100}
			className={`flex h-1.5 overflow-hidden rounded-full bg-inset ${compact ? "" : "gap-px"} ${BAR_RING[tone]} ${className}`}
		>
			{bySize(parts).map((p) => (
				<span
					key={p.id}
					title={describe(p, win).title}
					className="h-full"
					style={{
						width: `${(p.tokens / win) * 100}%`,
						background: PART_COLOR[p.id],
					}}
				/>
			))}
		</div>
	);
}

// 单个约等号不必下载一整片 CJK 字体并触发全页换字重排。保留全角宽度与数字行高。
const APPROX = (
	<span className="inline-block w-[1em] text-center leading-none [font-family:system-ui]">
		≈
	</span>
);

/**
 * 图例（信息面板）：最大的 3 类（色点 + 名称 + 数值）加「其他」合计，排成两列网格（最多 2 行，列对齐，
 * 不会出现第二行只剩一项、右边空一截）；估算值带「≈」，「估算」写在各项 title 里。
 * 「其他」的色点是被合并各类的颜色条纹，title 列出它们的名字。
 */
export function ContextLegend({
	parts,
	contextWindow,
}: {
	parts: readonly ContextPart[];
	contextWindow: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const describe = usePartLabel();
	const sorted = bySize(parts);
	const top = sorted.slice(0, LEGEND_TOP);
	const rest = sorted.slice(LEGEND_TOP);
	// 只剩一类时不必合并
	const shown = rest.length === 1 ? sorted : top;
	const merged = rest.length > 1 ? rest : [];
	const restTokens = merged.reduce((a, p) => a + p.tokens, 0);
	const restNames = new Intl.ListFormat(i18n.language, {
		type: "unit",
	}).format(merged.map((p) => t(`report.ctx.${p.id}`)));
	const stripes = merged
		.slice(0, 4)
		.map((p, i, all) => {
			const from = (i / all.length) * 100;
			const to = ((i + 1) / all.length) * 100;
			return `${PART_COLOR[p.id]} ${from}% ${to}%`;
		})
		.join(", ");
	return (
		<ul className="mt-[9px] grid grid-cols-2 gap-x-3 gap-y-1 text-2xs text-faint">
			{shown.map((p) => {
				const { name, title } = describe(p, contextWindow);
				return (
					<li
						key={p.id}
						title={title}
						// 名称可截断（完整文案在 title），数值不压缩：窄栏英文长标签不跨列、不被块裁掉
						className="flex min-w-0 items-center gap-1.5 whitespace-nowrap"
					>
						<Swatch id={p.id} />
						<span className="min-w-0 truncate">{name}</span>
						<b className="shrink-0 font-medium text-muted tabular-nums">
							{p.estimated && APPROX}
							{formatTokens(p.tokens)}
						</b>
					</li>
				);
			})}
			{merged.length > 0 && (
				<li
					title={partTitle(
						t("report.ctx.other"),
						restTokens,
						contextWindow,
						restNames,
					)}
					className="flex min-w-0 items-center gap-1.5 whitespace-nowrap"
				>
					<i
						aria-hidden
						className="inline-block h-[7px] w-[7px] shrink-0 rounded-[2px]"
						style={{ background: `linear-gradient(90deg, ${stripes})` }}
					/>
					<span className="min-w-0 truncate">{t("report.ctx.other")}</span>
					<b className="shrink-0 font-medium text-muted tabular-nums">
						{merged.some((p) => p.estimated) && APPROX}
						{formatTokens(restTokens)}
					</b>
				</li>
			)}
		</ul>
	);
}

/** 分类表（上下文报告对话框）：色点、名称（估算项带徽标）、tokens、占窗口百分比；末行为剩余空间。 */
export function ContextTable({
	parts,
	contextWindow,
	reserve = 0,
	free = Math.max(
		0,
		contextWindow - parts.reduce((a, p) => a + p.tokens, 0) - reserve,
	),
}: {
	parts: readonly ContextPart[];
	contextWindow: number;
	reserve?: number;
	free?: number;
}): ReactNode {
	const { t } = useTranslation();
	const describe = usePartLabel();
	const row = (
		key: string,
		swatch: ReactNode,
		name: ReactNode,
		tokens: number,
		title?: string,
	) => (
		<tr
			key={key}
			title={title}
			className="border-border border-t first:border-t-0"
		>
			<td className="py-1.5 pr-2 align-middle">{swatch}</td>
			<td className="w-full py-1.5 pr-3 text-muted">{name}</td>
			<td className="whitespace-nowrap py-1.5 pr-3 text-right tabular-nums">
				{formatCount(tokens)}
			</td>
			<td className="whitespace-nowrap py-1.5 text-right text-faint tabular-nums">
				{formatShare(tokens, contextWindow)}
			</td>
		</tr>
	);
	return (
		<table className="w-full text-xs">
			<tbody>
				{bySize(parts).map((p) => {
					const { name, title } = describe(p, contextWindow);
					return row(
						p.id,
						<Swatch id={p.id} />,
						<span className="inline-flex items-center gap-1.5">
							{name}
							{p.estimated && <Badge>{t("report.ctx.estimated")}</Badge>}
						</span>,
						p.tokens,
						title,
					);
				})}
				{reserve > 0 &&
					row(
						"reserve",
						<i
							aria-hidden
							className="block h-[7px] w-[7px] rounded-[2px] border border-faint border-dashed"
						/>,
						t("report.ctx.reserve"),
						reserve,
					)}
				{free > 0 &&
					row(
						"free",
						<i
							aria-hidden
							className="block h-[7px] w-[7px] rounded-[2px] bg-inset inset-ring-1 inset-ring-border-strong"
						/>,
						t("report.ctx.free"),
						free,
					)}
			</tbody>
		</table>
	);
}
