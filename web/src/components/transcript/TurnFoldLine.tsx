/**
 * 整轮折叠行（T01）：回合头下一行，先写做了什么（`turn-summary.ts`：改了哪些文件、最后的检查过没过），
 * 时长与步数退到右边；写不出来时退回「已工作 6 分钟 · 18 步」。点按展开 / 收起整轮过程。
 * 放不下时先让位的是时长、检查的命令名与说明文字，摘要留到最后。
 * 失败、中断、待确认、后台任务在跑、顾问阻断的标记总在行上（收起时也看得到）；失败之后检查又通过了的，
 * 写成淡色的「中途 N 步失败」。进行中只写已经做了的，正在做什么由输入框上方的状态行写。
 *
 * 插槽（U4 本轮改动回看等）：在 `TurnFoldSlotContext` 里给一个渲染函数，折叠行在读数之后、展开按钮之外调用它，
 * 传入这一轮的折叠方案、逐次调用的事实与汇总。插槽内容不在按钮里，可以放可交互的芯片。
 * 渲染函数带 `ownsFileCount: true` 时文件数由插槽给出（U4 的改动芯片），折叠行只写名字；带 `listsFiles: true` 时
 * 文件由回答末尾的改动卡列出，折叠行改写每处改动的意图。
 */
import type { TFunction } from "i18next";
import {
	createContext,
	memo,
	type ReactNode,
	useContext,
	useMemo,
} from "react";
import { useTranslation } from "react-i18next";
import { asyncFrameOf } from "../../lib/async-jobs";
import { displayPath } from "../../lib/run-changes";
import { elapsedSince } from "../../lib/server-clock";
import { callJobs } from "../../state/jobs";
import { useThread } from "../../state/stores";
import type { LiveTool } from "../../state/thread-reducer";
import {
	summarizeToolFacts,
	type ToolCallInput,
	type ToolFacts,
	type ToolFactsSummary,
	toolFacts,
} from "../../tool-render/facts";
import { PictureStrip, useLiveNow } from "../../tool-render/parts";
import { resultImagesOf } from "../../tool-render/util";
import { sessionCwdBefore } from "../embeds/atoms";
import { useThreadJobs } from "../thread/jobs-hooks";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { useTranscriptContext } from "./context";
import { toolResultLike } from "./MessageView";
import { mediaWorkOf } from "./media-work";
import type { FoldCall, TurnFold } from "./turn-fold";
import { summarizeTurn, type TurnLead } from "./turn-summary";

/** 插槽拿到的这一轮数据。 */
export interface TurnFoldSlotProps {
	fold: TurnFold;
	/** 与 `fold.calls` 一一对应的调用事实。 */
	facts: readonly ToolFacts[];
	summary: ToolFactsSummary;
}

/** 折叠行插槽：返回要挂在读数后面的内容（没有时返回 null）。 */
export type TurnFoldSlot = ((props: TurnFoldSlotProps) => ReactNode) & {
	/** 为真时文件数读数交给插槽显示，折叠行自己不写。 */
	ownsFileCount?: boolean;
	/** 为真时回答末尾有改动卡列出文件（已结束、或已有一段说完的答复的回合）：折叠行只讲做了什么，不写文件名。 */
	listsFiles?: boolean;
};

/** 不提供插槽时折叠行只有自己的读数。 */
export const TurnFoldSlotContext = createContext<TurnFoldSlot | null>(null);

const NO_LIVE_TOOLS: Record<string, LiveTool> = {};

/** 「6 分钟」「45 秒」「1 小时 5 分」：只取到分钟，折叠行不需要秒级精度（一分钟内例外）。 */
export function useWorkedLabel(ms: number | undefined): string | null {
	const { t } = useTranslation();
	if (ms === undefined || !Number.isFinite(ms) || ms < 0) return null;
	const s = Math.max(1, Math.round(ms / 1000));
	if (s < 60) return t("transcript.turnFold.seconds", { count: s });
	const m = Math.floor(s / 60);
	if (m < 60) return t("transcript.turnFold.minutes", { count: m });
	return t("transcript.turnFold.hours", {
		hours: Math.floor(m / 60),
		minutes: m % 60,
	});
}

/** 摘要里的一项写成文字。 */
export function leadText(
	t: TFunction,
	lead: TurnLead,
	live: boolean,
	/** 文件数由插槽显示：这里只写名字加「等」。 */
	countShown: boolean,
): string {
	const files = (key: "edited" | "editing" | "read") => {
		if (lead.kind !== "edited" && lead.kind !== "read") return "";
		const names = lead.files.join(t("transcript.turnFold.join"));
		if (lead.total === lead.files.length)
			return t(`transcript.turnFold.${key}`, { names });
		return countShown && lead.kind === "edited"
			? t(`transcript.turnFold.${key}`, {
					names: t("transcript.turnFold.andMore", { names }),
				})
			: t(`transcript.turnFold.${key}`, {
					names: t("transcript.turnFold.andOthers", {
						names,
						count: lead.total,
					}),
				});
	};
	switch (lead.kind) {
		case "stopped":
			return t("transcript.turnFold.stoppedAt", { step: lead.at });
		case "agents":
			return t("transcript.turnFold.agents", { count: lead.count });
		case "deeds": {
			const names = lead.texts.join(t("transcript.turnFold.join"));
			return lead.more > 0
				? t("transcript.turnFold.deeds", { names, count: lead.total })
				: names;
		}
		case "edited":
			return files(live ? "editing" : "edited");
		case "read":
			return files("read");
		case "searched":
			return t("transcript.turnFold.searched", { count: lead.count });
		case "ran":
			return t("transcript.turnFold.ran", { count: lead.count });
		case "only":
			return lead.text;
	}
}

/** 一组调用的结果与状态；进行中的回合连同在途工具，转入后台的连同任务此刻的状态。 */
export function CallInputs({
	calls,
	live,
	children,
}: {
	calls: readonly FoldCall[];
	live: boolean;
	children: (inputs: readonly ToolCallInput[]) => ReactNode;
}): ReactNode {
	const ctx = useTranscriptContext();
	// 结束的回合结果都已入库；进行中的回合才订阅在途工具（结果还没入库、运行状态）
	const storeLive = useThread(ctx.threadId, (s) =>
		live && !ctx.readOnly && !ctx.subSession ? s.liveTools : NO_LIVE_TOOLS,
	);
	const inputs = useMemo<ToolCallInput[]>(
		() =>
			calls.map((c) => {
				const live = storeLive[c.id] ?? ctx.liveTools?.[c.id];
				const result = toolResultLike(
					ctx.toolResults.get(c.id) ?? (live?.ended ? live.result : undefined),
				);
				const running = !result && Boolean(live && !live.ended);
				return {
					name: live?.toolName ?? c.name,
					args: c.args ?? live?.args,
					result,
					partialResult: running
						? toolResultLike(live?.partialResult)
						: undefined,
					running,
					interrupted:
						!result && !running && ctx.interruptedTools?.has(c.id) === true,
				};
			}),
		[calls, storeLive, ctx.liveTools, ctx.toolResults, ctx.interruptedTools],
	);
	const background = useMemo(
		() =>
			ctx.readOnly || ctx.subSession
				? []
				: calls.flatMap((c, i) =>
						asyncFrameOf(inputs[i]?.result?.details) ? [c.id] : [],
					),
		[ctx.readOnly, ctx.subSession, calls, inputs],
	);
	// 转入后台的调用要看任务此刻的状态：只有出现这种调用时才订阅任务列表
	return background.length > 0 ? (
		<InputsWithJobs calls={calls} inputs={inputs} background={background}>
			{children}
		</InputsWithJobs>
	) : (
		children(inputs)
	);
}

function InputsWithJobs({
	calls,
	inputs,
	background,
	children,
}: {
	calls: readonly FoldCall[];
	inputs: readonly ToolCallInput[];
	background: readonly string[];
	children: (inputs: readonly ToolCallInput[]) => ReactNode;
}): ReactNode {
	const { threadId } = useTranscriptContext();
	const jobs = useThreadJobs(threadId);
	const settled = useMemo(() => {
		const ids = new Set(background);
		return inputs.map((input, i) => {
			const id = calls[i]?.id;
			if (!id || !ids.has(id)) return input;
			const { status, running, failed } = callJobs(
				jobs,
				id,
				input.result?.details,
			);
			return status
				? {
						...input,
						jobStatus: status,
						jobsRunning: running,
						jobsFailed: failed,
					}
				: input;
		});
	}, [background, inputs, calls, jobs]);
	return children(settled);
}

interface FoldLineProps {
	fold: TurnFold;
	/** 整轮过程已展开（行仍在，可再收起）。 */
	open: boolean;
	onToggle: (key: string) => void;
	/** 长回合点开后：正在按段看，还是铺开了全部卡片；短回合没有。 */
	view?: "segments" | "all";
	onView?: (key: string) => void;
}

/** 折叠行。 */
export const TurnFoldLine = memo(function TurnFoldLine(
	props: FoldLineProps,
): ReactNode {
	return (
		<CallInputs calls={props.fold.calls} live={props.fold.live}>
			{(inputs) => <FoldRow {...props} inputs={inputs} />}
		</CallInputs>
	);
});

function FoldRow({
	fold,
	open,
	onToggle,
	view,
	onView,
	inputs,
}: FoldLineProps & { inputs: readonly ToolCallInput[] }): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const slot = useContext(TurnFoldSlotContext);
	const awaiting = useThread(
		ctx.threadId,
		(s) =>
			fold.live && !ctx.readOnly && !ctx.subSession && s.pendingUi.length > 0,
	);
	const facts = useMemo(() => inputs.map(toolFacts), [inputs]);
	const summary = useMemo(() => summarizeToolFacts(facts), [facts]);
	// 同一文件可能一次写相对、一次写绝对路径：与改动芯片同一口径归并，不把它数成两个
	const cwd = useThread(ctx.threadId, (s) =>
		summary.files.length > 1
			? (sessionCwdBefore(s.entries, undefined) ?? s.thread?.cwd)
			: undefined,
	);
	const now = useLiveNow(fold.live);
	// 已结束：到最后一条助手消息流式结束为止；没有这个时间时退回最晚的工具结果
	let end = fold.live ? undefined : fold.endedAt;
	if (!fold.live)
		for (const c of fold.calls) {
			const at = ctx.toolResults.get(c.id)?.timestamp;
			if (typeof at === "number" && (end === undefined || at > end)) end = at;
		}
	const worked = useWorkedLabel(
		fold.startedAt === undefined
			? undefined
			: fold.live
				? elapsedSince(fold.startedAt, now)
				: end !== undefined
					? end - fold.startedAt
					: undefined,
	);
	const time = [
		...(worked ? [worked] : []),
		t("transcript.turnFold.steps", { count: summary.steps }),
	].join(" · ");
	const said = useMemo(
		() =>
			summarizeTurn(facts, {
				files: [...new Set(summary.files.map((f) => displayPath(f, cwd)))],
				filesListed: (!fold.live || fold.settled) && slot?.listsFiles === true,
			}),
		[facts, summary.files, cwd, fold.live, fold.settled, slot],
	);
	const lead = said.leads
		.map((l) => leadText(t, l, fold.live, slot?.ownsFileCount === true))
		.join(" · ");
	// 写不出做了什么时退回时长与步数，不再在右边重复一遍
	const text =
		lead ||
		(worked
			? `${t(fold.live ? "transcript.turnFold.working" : "transcript.turnFold.worked", { duration: worked })} · ${t("transcript.turnFold.steps", { count: summary.steps })}`
			: time);
	const check = said.check;
	const checkText =
		check &&
		t(
			check.passed
				? "transcript.turnFold.checkPassed"
				: "transcript.turnFold.checkFailed",
			{ name: check.name },
		);
	// 回合结束后，收进过程的截图、读到的图在折叠行下排一行小图；成果卡片自己留在对话里，不重复
	const images = useMemo(
		() =>
			fold.live
				? []
				: inputs.flatMap((c) =>
						mediaWorkOf(c.name, c.args, c.result)?.kind === "inline"
							? []
							: resultImagesOf(c.result),
					),
		[fold.live, inputs],
	);
	const extra = slot?.({ fold, facts, summary });
	const line = (
		<div
			className="@container/fold flex min-w-0 items-center gap-1.5"
			data-turn-fold={fold.live ? "live" : "done"}
		>
			<button
				type="button"
				className="group/fold flex h-7 min-w-0 flex-1 items-center gap-2 rounded-md text-left text-[12.5px] text-muted transition-colors duration-150 hover:text-fg focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2 active:text-fg"
				aria-expanded={open}
				onClick={() => onToggle(fold.key)}
				title={[
					[text, checkText, ...(lead ? [time] : [])]
						.filter(Boolean)
						.join(" · "),
					t(
						open
							? "transcript.turnFold.collapse"
							: "transcript.turnFold.expand",
					),
				].join("\n")}
			>
				<Icon
					name={fold.live ? "hourglass" : "list"}
					size={14}
					className="shrink-0 text-faint"
				/>
				<span
					className={`min-w-0 truncate ${lead ? "text-fg" : ""}`}
					data-fold-lead=""
				>
					{text}
				</span>
				{check && (
					<span
						// 窄处没通过的只留后面的失败标记，不并排放两个叉
						className={`shrink-0 items-center gap-1 ${check.passed ? "inline-flex" : "hidden @md/fold:inline-flex"}`}
						data-fold-check={check.passed ? "passed" : "failed"}
					>
						{/* 没通过的红色由后面的失败标记给，这里不再红一次 */}
						<Icon
							name={check.passed ? "checkCircle" : "xCircle"}
							size={13}
							className={check.passed ? "text-ok" : "text-faint"}
						/>
						<span className="hidden @xl/fold:inline">{checkText}</span>
						<span className="@md/fold:not-sr-only @xl/fold:hidden sr-only">
							{t(
								check.passed
									? "transcript.turnFold.passed"
									: "transcript.turnFold.notPassed",
							)}
						</span>
					</span>
				)}
				<span className="flex shrink-0 items-center gap-1">
					{summary.failed > 0 &&
						(said.recovered ? (
							<span className="inline-flex items-center gap-1 text-2xs text-faint">
								<Icon name="xCircle" size={11} aria-hidden />
								<span className="@md/fold:not-sr-only sr-only">
									{t("transcript.turnFold.failedEarlier", {
										count: summary.failed,
									})}
								</span>
								<span className="@md/fold:hidden tabular-nums" aria-hidden>
									{summary.failed}
								</span>
							</span>
						) : (
							<Badge tone="err" icon="xCircle">
								{t("transcript.turnFold.failed", { count: summary.failed })}
							</Badge>
						))}
					{summary.agentsFailed > 0 && (
						<Badge tone="err" icon="xCircle">
							{t("transcript.turnFold.agentsFailed", {
								count: summary.agentsFailed,
							})}
						</Badge>
					)}
					{summary.interrupted > 0 && (
						<Badge tone="warn" icon="minusCircle">
							{t("transcript.turnFold.interrupted", {
								count: summary.interrupted,
							})}
						</Badge>
					)}
					{fold.blockers > 0 && (
						<Badge tone="err" icon="octagonAlert">
							{t("transcript.turnFold.blockers", { count: fold.blockers })}
						</Badge>
					)}
					{awaiting && (
						<Badge tone="accent" icon="bell">
							{t("transcript.turnFold.awaiting")}
						</Badge>
					)}
					{summary.background > 0 && (
						<Badge tone="accent" icon="hourglass">
							{t("transcript.turnFold.background", {
								count: summary.background,
							})}
						</Badge>
					)}
				</span>
				<span className="flex-1" />
				{lead && (
					<span
						className="hidden shrink-0 text-2xs text-faint tabular-nums @md/fold:inline"
						data-fold-time=""
					>
						{time}
					</span>
				)}
				<Icon
					name="chevronRight"
					size={12}
					className={`shrink-0 text-ghost transition-transform duration-150 motion-reduce:transition-none group-hover/fold:text-faint ${open ? "rotate-90" : ""}`}
				/>
			</button>
			{view && (
				<button
					type="button"
					data-fold-view={view}
					className="inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-1.5 text-2xs text-faint transition-colors duration-150 hover:bg-hover hover:text-fg focus-visible:outline-2 focus-visible:outline-ring focus-visible:outline-offset-2"
					aria-label={t(
						view === "all"
							? "transcript.turnFold.bySegment"
							: "transcript.turnFold.showAll",
					)}
					onClick={() => onView?.(fold.key)}
				>
					<Icon name={view === "all" ? "list" : "stack"} size={13} />
					<span className="hidden @md/fold:inline">
						{t(
							view === "all"
								? "transcript.turnFold.bySegment"
								: "transcript.turnFold.showAll",
						)}
					</span>
				</button>
			)}
			{extra}
		</div>
	);
	if (images.length === 0) return line;
	return (
		<>
			{line}
			<div className="mt-1 mb-1.5" data-testid="fold-images">
				<PictureStrip images={images} thumbs />
			</div>
		</>
	);
}
