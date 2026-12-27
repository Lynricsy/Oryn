/** 一段对话最近做了什么：最后说完的答复，和最近几次工具调用。派出的线程、子 agent 的详情共用。 */

import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { turnAnswers } from "../../lib/answers";
import type { JsonRecord } from "../../state/message-builder";
import type { SubagentRecentStep } from "../../state/subagent-tree";
import type { LiveTool } from "../../state/thread-reducer";
import type { TranscriptHistory } from "../../state/transcript";
import { toolCallStatus } from "../../tool-render/facts";
import { Elapsed } from "../../tool-render/parts";
import { baseToolName, resolveToolRenderer } from "../../tool-render/registry";
import { mcpOrigin, xdevCardOf } from "../../tool-render/tools/xdev";
import { isRecord } from "../../tool-render/util";
import { textOfContent, toolResultLike } from "../transcript/MessageView";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";
import "../../tool-render/tool-render.css";

/** 最后一轮说完的答复；这一轮还没说话时是之前最近的一段。`aborted`：最后一条是主人停下来的。 */
export function lastReply(history: TranscriptHistory): {
	text: string;
	aborted: boolean;
} {
	const messages: JsonRecord[] = [];
	for (const it of history.items) {
		if (it.kind === "message") messages.push(it.message);
		else if (it.kind === "custom_message")
			messages.push({ ...it.entry, role: "custom" });
	}
	const textAt = (i: number) => textOfContent(messages[i]?.content).trim();
	const spoke = (m: JsonRecord) =>
		m.role === "assistant" && textOfContent(m.content).trim() !== "";
	const answers = turnAnswers(messages);
	return {
		text:
			answers.length > 0
				? answers.map((a) => textAt(a.index)).join("\n\n")
				: textAt(messages.findLastIndex(spoke)),
		aborted:
			messages.findLast((m) => m.role === "assistant" || m.role === "user")
				?.stopReason === "aborted",
	};
}

/** 只列最近几步，其余到完整过程里看。 */
const STEPS = 6;

export interface Step {
	id: string;
	name: string;
	args: unknown;
	result: unknown;
	live: LiveTool | undefined;
	interrupted: boolean;
}

/** 最近几次工具调用，旧的在前：已落地的接上还没并入消息的运行中工具。 */
export function recentSteps(
	history: TranscriptHistory,
	liveTools: Readonly<Record<string, LiveTool>>,
	order: readonly string[],
): Step[] {
	const step = (id: string, name: string, args: unknown): Step => {
		const live = liveTools[id];
		return {
			id,
			name: live?.toolName ?? name,
			args: args ?? live?.args,
			result:
				history.toolResults.get(id) ?? (live?.ended ? live.result : undefined),
			live,
			interrupted: history.interruptedTools.has(id),
		};
	};
	const steps = order
		.filter((id) => liveTools[id] && !history.calledIds.has(id))
		.slice(-STEPS)
		.map((id) => step(id, "tool", undefined));
	for (let i = history.items.length - 1; i >= 0 && steps.length < STEPS; i--) {
		const it = history.items[i];
		if (it?.kind !== "message" || it.message.role !== "assistant") continue;
		const { content } = it.message;
		if (!Array.isArray(content)) continue;
		for (const b of content.toReversed()) {
			if (steps.length >= STEPS) break;
			if (isRecord(b) && b.type === "toolCall" && typeof b.id === "string")
				steps.unshift(
					step(b.id, typeof b.name === "string" ? b.name : "tool", b.arguments),
				);
		}
	}
	return steps;
}

/** 一步：为什么调用（意图），没写意图时是工具名加参数摘要，与工具卡头部同一套。 */
export function StepRow({
	step,
	failed,
	past = false,
}: {
	step: Step;
	failed: boolean;
	/** 后面还有更新的一步：淡一档 */
	past?: boolean;
}): ReactNode {
	const result = toolResultLike(step.result);
	const partialResult = result
		? undefined
		: toolResultLike(step.live?.partialResult);
	const { i, ...args } = isRecord(step.args) ? step.args : {};
	const xdev = xdevCardOf({ name: step.name, args, result, partialResult });
	const intent =
		(typeof i === "string" ? i.trim() : "") || xdev?.intent?.trim();
	const name = baseToolName(xdev?.tool ?? step.name);
	const running = !result && !failed && step.live?.ended === false;
	const status = toolCallStatus({
		name: step.name,
		args: step.args,
		result,
		running,
		interrupted: step.interrupted,
	});
	const { Summary } = resolveToolRenderer(name);
	return (
		<li
			data-worker-step={status}
			className="flex gap-2.5 py-1 text-[13px] leading-5"
		>
			<span className="grid h-5 w-5 shrink-0 place-items-center">
				<StepMark status={status} />
			</span>
			{intent ? (
				<span
					className={`line-clamp-2 min-w-0 flex-1 [overflow-wrap:anywhere] ${past ? "text-muted" : "text-fg"}`}
				>
					{intent}
				</span>
			) : (
				<span className="tv-sum text-muted">
					<span className="shrink-0 font-medium">{xdev?.label ?? name}</span>
					<Summary
						name={name}
						args={xdev?.args ?? args}
						result={result}
						running={running}
					/>
				</span>
			)}
			{running && step.live?.startedAt !== undefined && (
				<Elapsed
					since={step.live.startedAt}
					className="shrink-0 text-2xs text-faint tabular-nums"
				/>
			)}
		</li>
	);
}

/** 只有名字和摘要的一步：对话还没拿到时，按进度里报的最近几次工具调用列。 */
export function BriefStep({
	tool,
	args,
	intent,
	failed,
	past,
}: SubagentRecentStep & { past: boolean }): ReactNode {
	const mcp = mcpOrigin(tool, undefined);
	return (
		<li
			data-worker-step={failed ? "error" : "ok"}
			className="flex gap-2.5 py-1 text-[13px] leading-5"
		>
			<span className="grid h-5 w-5 shrink-0 place-items-center">
				<StepMark status={failed ? "error" : "ok"} />
			</span>
			<span
				className={`line-clamp-2 min-w-0 flex-1 [overflow-wrap:anywhere] ${past ? "text-muted" : "text-fg"}`}
			>
				{intent ?? (
					<>
						<span className="font-medium">
							{mcp ? `${mcp.server} / ${mcp.tool}` : baseToolName(tool)}
						</span>{" "}
						{args}
					</>
				)}
			</span>
		</li>
	);
}

function StepMark({
	status,
}: {
	status: ReturnType<typeof toolCallStatus>;
}): ReactNode {
	const { t } = useTranslation();
	switch (status) {
		case "running":
		case "background":
			return <Spinner size={12} />;
		case "error":
			return (
				<Icon
					name="xCircle"
					size={15}
					className="text-err"
					aria-label={t("rail.thread.stepFailed")}
				/>
			);
		case "interrupted":
			return (
				<Icon
					name="minusCircle"
					size={15}
					className="text-faint"
					aria-label={t("rail.thread.stopped")}
				/>
			);
		case "ok":
			return (
				<Icon name="checkCircle" size={15} className="text-faint" aria-hidden />
			);
		default:
			return (
				<Icon name="circle" size={15} className="text-faint" aria-hidden />
			);
	}
}
