/**
 * 转录里的压缩分隔线：两侧细线，中间一行「上下文已压缩 142k → 31.5k 省 78%」。
 * 它上面的内容已经收成摘要，模型只看得到摘要和之后的内容，所以和「新会话」一样画成分隔，不画成卡片。
 *
 * - 写了压缩条目的方法：`CompactionCard`，有摘要时点按展开压缩后留下的全文。
 * - 只裁剪工具输出、不写压缩条目的方法（Spotlight、Shake）：由提示行 `compaction_done` 画同一条线，没有可展开的内容。
 */
import { type ReactNode, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatTokens } from "../../lib/format";
import type { JsonRecord } from "../../state/message-builder";
import { isRecord } from "../../tool-render/util";
import { Markdown } from "../markdown/Markdown";
import { Callout } from "../ui/data";
import { Icon } from "../ui/icons";

/** 有名字可显示的压缩方法（文案在 `pendingCompaction.method`）。 */
const METHODS = [
	"remote",
	"snapcompact",
	"handoff",
	"soft",
	"spotlight",
	"shake",
	"smolscan",
] as const;

function tokenCount(v: unknown): number | undefined {
	return typeof v === "number" && Number.isFinite(v) && v > 0 ? v : undefined;
}

function CompactionLine({
	method,
	before,
	after,
	warning,
	summary = "",
}: {
	method?: unknown;
	before?: number;
	after?: number;
	warning?: string;
	summary?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const bodyId = useId();
	const known = METHODS.find((m) => m === method);
	const saved =
		before && after ? Math.round((1 - after / before) * 100) : undefined;
	const content = (
		<>
			<Icon name="minimize" size={13} className="shrink-0 text-faint" />
			<span className="truncate font-medium">{t("transcript.compaction")}</span>
			{before && after && (
				<span className="shrink-0 text-faint tabular-nums">
					{formatTokens(before)} → {formatTokens(after)}
				</span>
			)}
			{saved !== undefined && saved > 0 && (
				<span className="shrink-0 text-faint tabular-nums">
					{t("transcript.compactionSaved", { percent: saved })}
				</span>
			)}
			{known && (
				<span className="shrink-0 text-faint max-sm:hidden">
					{t(`pendingCompaction.method.${known}`)}
				</span>
			)}
			{warning && (
				<>
					<Icon name="alert" size={13} className="shrink-0 text-warn-ink" />
					<span className="sr-only">{t("transcript.compactionWarning")}</span>
				</>
			)}
		</>
	);
	return (
		<section data-compaction className="min-w-0 py-2">
			<div className="flex items-center gap-2">
				<span aria-hidden className="h-px min-w-3 flex-1 bg-border" />
				{summary || warning ? (
					<button
						type="button"
						className="flex min-h-7 min-w-0 items-center gap-2 rounded-md px-2 text-muted text-xs hover:bg-hover hover:text-fg pointer-coarse:min-h-9"
						onClick={() => setOpen((v) => !v)}
						aria-expanded={open}
						aria-controls={open ? bodyId : undefined}
					>
						{content}
						<Icon
							name="chevronRight"
							size={12}
							className={`shrink-0 text-ghost transition-transform duration-150 ${open ? "rotate-90" : ""}`}
						/>
					</button>
				) : (
					<div className="flex min-h-7 min-w-0 items-center gap-2 px-2 text-muted text-xs">
						{content}
					</div>
				)}
				<span aria-hidden className="h-px min-w-3 flex-1 bg-border" />
			</div>
			{open && (
				<div
					id={bodyId}
					className="mt-1.5 flex max-h-[60vh] flex-col gap-2 overflow-y-auto rounded-lg border border-border bg-panel px-3 py-2"
				>
					{warning && (
						<Callout tone="warn" icon="alert">
							{warning}
						</Callout>
					)}
					{summary && <Markdown text={summary} />}
				</div>
			)}
		</section>
	);
}

/** 落盘的压缩条目（或子会话里的 compactionSummary 消息）。 */
export function CompactionCard({ entry }: { entry: JsonRecord }): ReactNode {
	return (
		<CompactionLine
			method={entry.method}
			before={tokenCount(entry.tokensBefore)}
			after={tokenCount(entry.tokensAfter)}
			warning={
				typeof entry.warning === "string"
					? entry.warning.trim() || undefined
					: undefined
			}
			// 展开看压缩后真正留下的全文；短摘要可能只是一句「Imported …」
			summary={String(entry.summary || entry.shortSummary || "")}
		/>
	);
}

/** `compaction_done` 提示：`detail` 是压缩结束帧，自动压缩的方法在 `action`，手动的在 `result.details.method`。 */
export function CompactionNotice({ detail }: { detail: unknown }): ReactNode {
	const frame = isRecord(detail) ? detail : {};
	const result = isRecord(frame.result) ? frame.result : {};
	const details = isRecord(result.details) ? result.details : {};
	return <CompactionLine method={frame.action ?? details.method} />;
}
