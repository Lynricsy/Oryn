/**
 * 长回合点开后的段落行（分段见 `fold-segments.ts`）：这一段做了什么、动了哪里、加减行、结果、用时，点开是原来的工具卡。
 * 右侧各列定宽，长短内容上下对齐；窄处先让出对象和用时，动作描述最后才截断。
 */
import { memo, type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	summarizeToolFacts,
	type ToolCallInput,
	type ToolFacts,
	toolFacts,
} from "../../tool-render/facts";
import { TOOL_ICON } from "../../tool-render/ToolView";
import { Icon } from "../ui/icons";
import { useTranscriptContext } from "./context";
import type { FoldSegment } from "./fold-segments";
import { CallInputs, leadText, useWorkedLabel } from "./TurnFoldLine";
import type { FoldCall } from "./turn-fold";
import { fileNames, summarizeTurn } from "./turn-summary";

const LINE =
	"group/seg flex h-7 w-full min-w-0 items-center gap-2 rounded-md text-left text-[12.5px] text-muted transition-colors duration-150 hover:text-fg focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2 active:text-fg pointer-coarse:h-9";

interface SegmentProps {
	segment: FoldSegment<FoldCall>;
	live: boolean;
	open: boolean;
	onToggle: (key: string) => void;
	/** 这一段开始的时刻（第一条消息的时间）。 */
	startedAt?: number;
}

export const FoldSegmentLine = memo(function FoldSegmentLine(
	props: SegmentProps,
): ReactNode {
	return (
		<CallInputs calls={props.segment.calls} live={props.live}>
			{(inputs) => <SegmentRow {...props} inputs={inputs} />}
		</CallInputs>
	);
});

/** 动了哪里：改过的文件，其次最后一条命令，再次读过的文件。 */
function targetOf(facts: readonly ToolFacts[], files: readonly string[]) {
	if (files.length > 0) return { names: fileNames(files) };
	const command = facts.findLast((f) => f.command)?.command;
	if (command) return { names: [command.trim().split("\n", 1)[0] as string] };
	const read = facts.flatMap((f) => (f.read ? [f.read] : []));
	return { names: fileNames([...new Set(read)]) };
}

function SegmentRow({
	segment,
	live,
	open,
	onToggle,
	startedAt,
	inputs,
}: SegmentProps & { inputs: readonly ToolCallInput[] }): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const facts = useMemo(() => inputs.map(toolFacts), [inputs]);
	const sum = useMemo(() => summarizeToolFacts(facts), [facts]);
	const said = useMemo(
		() => summarizeTurn(facts, { files: sum.files, filesListed: false }),
		[facts, sum.files],
	);
	const intents = facts.flatMap((f) => (f.intent ? [f.intent] : []));
	const told =
		segment.note ??
		(intents[0] && intents.length > 1
			? t("transcript.turnFold.andSteps", {
					names: intents[0],
					count: intents.length,
				})
			: intents[0]);
	// 没写意图的旧记录退回到「读取 / 修改了哪个文件」，再退到工具名
	const title =
		told ??
		(said.leads.map((l) => leadText(t, l, false, false)).join(" · ") ||
			[...new Set(facts.map((f) => f.tool))].join(
				t("transcript.turnFold.join"),
			));
	const { names } = told ? targetOf(facts, sum.files) : { names: [] };
	const target =
		names.length > 1
			? t("transcript.turnFold.andOthers", {
					names: names[0],
					count: names.length,
				})
			: names[0];
	let end: number | undefined;
	for (const c of segment.calls) {
		const at = ctx.toolResults.get(c.id)?.timestamp;
		if (typeof at === "number" && (end === undefined || at > end)) end = at;
	}
	const took = useWorkedLabel(
		startedAt !== undefined && end !== undefined && end >= startedAt
			? end - startedAt
			: undefined,
	);
	const tool = (facts.find((f) => f.changed.length > 0) ?? facts[0])?.tool;
	return (
		<button
			type="button"
			className={`${LINE}${open ? " text-fg" : ""}`}
			data-fold-segment=""
			aria-expanded={open}
			title={[title, target].filter(Boolean).join("\n")}
			onClick={() => onToggle(segment.key)}
		>
			<Icon
				name={(tool && TOOL_ICON[tool]) || (tool ? "wrench" : "message")}
				size={14}
				className="shrink-0 text-faint"
			/>
			<span className="min-w-0 truncate">{title}</span>
			{target && (
				<span className="hidden min-w-0 shrink-[1000] truncate text-2xs text-faint @md/fold:inline">
					{target}
				</span>
			)}
			<span className="flex-1" />
			<span className="flex shrink-0 items-center gap-1 text-2xs">
				{/* 红色只在折叠行出现一次，这里用图标指出是哪一段 */}
				{[
					sum.failed > 0 &&
						t("transcript.turnFold.failed", { count: sum.failed }),
					sum.agentsFailed > 0 &&
						t("transcript.turnFold.agentsFailed", { count: sum.agentsFailed }),
				].map(
					(text) =>
						text && (
							<span
								key={text}
								className="inline-flex items-center gap-1 text-fg"
								data-segment-failed=""
							>
								<Icon name="xCircle" size={12} aria-hidden />
								{text}
							</span>
						),
				)}
				{sum.interrupted > 0 && (
					<span className="inline-flex items-center gap-1">
						<Icon name="minusCircle" size={12} aria-hidden />
						{t("transcript.turnFold.interrupted", { count: sum.interrupted })}
					</span>
				)}
				{sum.background > 0 && (
					<span className="inline-flex items-center gap-1">
						<Icon name="hourglass" size={12} aria-hidden />
						{t("transcript.turnFold.background", { count: sum.background })}
					</span>
				)}
				{said.check?.passed && sum.failed + sum.agentsFailed === 0 && (
					<Icon
						name="checkCircle"
						size={12}
						className="text-ok"
						aria-label={t("transcript.turnFold.passed")}
					/>
				)}
			</span>
			<span className="hidden shrink-0 text-right text-2xs tabular-nums @md/fold:flex">
				<span className="w-9 text-ok">
					{sum.added > 0 ? `+${sum.added}` : ""}
				</span>
				<span className="w-9 text-err">
					{sum.removed > 0 ? `−${sum.removed}` : ""}
				</span>
				<span className="w-14 truncate text-faint">
					{live && sum.running > 0 ? "" : took}
				</span>
			</span>
			<Icon
				name="chevronRight"
				size={12}
				className={`shrink-0 text-ghost transition-transform duration-150 group-hover/seg:text-faint motion-reduce:transition-none ${open ? "rotate-90" : ""}`}
			/>
		</button>
	);
}

/** 中间收着的段，点一下全部列出。 */
export function FoldGapLine({
	segments,
	steps,
	onOpen,
}: {
	segments: number;
	steps: number;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			className={LINE}
			data-fold-gap=""
			aria-expanded={false}
			onClick={onOpen}
		>
			<Icon name="more" size={14} className="shrink-0 text-faint" />
			<span className="min-w-0 truncate text-faint">
				{t("transcript.turnFold.moreSegments", { count: segments, steps })}
			</span>
			<span className="flex-1" />
			<Icon name="chevronRight" size={12} className="shrink-0 text-ghost" />
		</button>
	);
}

/** 长过程的末尾、答复上面：不用翻回去就能收起。 */
export function FoldShutLine({ onShut }: { onShut: () => void }): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			className={`${LINE} text-faint`}
			data-fold-shut=""
			onClick={onShut}
		>
			<Icon name="chevronUp" size={14} className="shrink-0" />
			{t("transcript.turnFold.shut")}
		</button>
	);
}
