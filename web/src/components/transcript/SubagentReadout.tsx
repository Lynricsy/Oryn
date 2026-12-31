/**
 * 子 agent 行的实时读数（T41）：当前工具与意图、已运行时长、上下文占用条。信息面板的子 agent 分组、子 agent 整页与
 * task 工具卡共用，不读 store；计时走共享时钟（`useSharedClock`），多行只有一个定时器，页面隐藏时停走。
 */

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useSharedClock } from "../../lib/clock";
import { compactionHint } from "../../lib/compaction-boundaries";
import { formatDuration, formatTokens } from "../../lib/format";
import type { CompactionBoundaries } from "../../omp/types";
import type {
	SubagentActivity,
	SubagentTiming,
} from "../../state/subagent-tree";
import { mcpOrigin } from "../../tool-render/tools/xdev";
import { formatElapsed } from "../../tool-render/util";
import { Meter, Ring, thresholdTone } from "../ui/data";

/** 每秒走动的读数。`role="timer"` 不是播报区，读屏不会每秒念一次；不小于 Core 报过的时长，也就不会是负数。 */
function LiveElapsed({
	startedAt,
	durationMs = 0,
}: {
	startedAt: number;
	durationMs?: number;
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(1000);
	return (
		<span
			role="timer"
			aria-live="off"
			data-testid="subagent-elapsed"
			title={t("subagent.elapsed")}
			className="inline-block min-w-[4ch] whitespace-nowrap tabular-nums"
		>
			{formatElapsed(Math.max(durationMs, now - startedAt))}
		</span>
	);
}

/** 一行的时长：运行中每秒走动（起跑时刻未知就不显示），已结束的停在最终用时；没有记录的不显示。 */
export function SubagentTime({
	running,
	timing,
}: {
	running: boolean;
	timing: SubagentTiming | undefined;
}): ReactNode {
	const { t } = useTranslation();
	if (running)
		return timing?.startedAt === undefined ? null : (
			<LiveElapsed
				startedAt={timing.startedAt}
				durationMs={timing.durationMs}
			/>
		);
	if (!timing?.durationMs) return null;
	return (
		<span
			data-testid="subagent-duration"
			title={t("subagent.took")}
			className="whitespace-nowrap tabular-nums"
		>
			{formatDuration(timing.durationMs)}
		</span>
	);
}

/** 上下文占用：当前占用 ÷ 模型的上下文窗口；任一个未知时不画。 */
export function SubagentContext({
	tokens,
	contextWindow,
	compactionBoundaries,
	variant = "meter",
}: {
	tokens?: number | null;
	contextWindow?: number | null;
	compactionBoundaries?: CompactionBoundaries | null;
	variant?: "meter" | "ring";
}): ReactNode {
	const { t } = useTranslation();
	if (!tokens || !contextWindow) return null;
	const percent = Math.min(100, (tokens / contextWindow) * 100);
	const pct = Math.round(percent);
	const usage = t("subagent.context", {
		n: pct,
		used: formatTokens(tokens),
		window: formatTokens(contextWindow),
	});
	const hint = compactionHint(t, compactionBoundaries);
	const label = hint ? `${usage} · ${hint}` : usage;
	if (variant === "ring")
		return (
			<span
				data-testid="subagent-context"
				title={label}
				className="inline-flex h-5 shrink-0 items-center gap-1 tabular-nums"
			>
				<Ring value={pct} size={12} tone={thresholdTone(pct)} label={label} />
				{pct}%
			</span>
		);
	return (
		<span
			data-testid="subagent-context"
			title={label}
			className="inline-block shrink-0 align-middle"
		>
			<Meter
				value={percent}
				tone={thresholdTone(percent)}
				label={label}
				className="w-10"
			/>
		</span>
	);
}

/** 当前工具与意图，单行：意图截断，过长的工具名最多占一半。两者都没有时不渲染。 */
export function SubagentNow({
	activity,
	brief = false,
}: {
	activity: SubagentActivity | undefined;
	/** 窄行：说了在做什么就不再写工具名 */
	brief?: boolean;
}): ReactNode {
	if (!activity) return null;
	const { intent } = activity;
	const tool = brief && intent ? undefined : activity.tool;
	const mcp = tool ? mcpOrigin(tool, undefined) : null;
	return (
		<span
			data-testid="subagent-now"
			className="flex min-w-0 max-w-full items-center gap-1.5"
		>
			{tool && (
				<span
					title={tool}
					className={`truncate rounded-xs bg-inset px-1 font-mono text-[11px] text-muted leading-4 ${intent ? "max-w-1/2 shrink-0" : "min-w-0"}`}
				>
					{mcp ? `${mcp.server} / ${mcp.tool}` : tool}
				</span>
			)}
			{intent && (
				<span title={intent} className="min-w-0 truncate">
					{intent}
				</span>
			)}
		</span>
	);
}
