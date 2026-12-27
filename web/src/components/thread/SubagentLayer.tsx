/**
 * 信息栏里点开的一个子 agent：谁在做、做到哪了、最后说了什么，能停下、追加一句，不离开当前对话。
 * 数据与控制和子 agent 对话框、整页是同一套（`useSubagentSession`）；要看完整过程再打开那边。
 */
import { type KeyboardEvent, type ReactNode, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { isSendKey } from "../../lib/composer";
import { formatCost } from "../../lib/format";
import { useImeComposition } from "../../lib/ime";
import { steerSubagentFrame } from "../../state/actions";
import { useKeptDraft, useKeptSend } from "../../state/kept-drafts";
import {
	remoteSubagentEntries,
	subagentName,
} from "../../state/subagent-entries";
import type { SubagentNode } from "../../state/subagent-tree";
import {
	buildTranscriptHistory,
	type TranscriptHistory,
} from "../../state/transcript";
import { composerInputClass, SendKey } from "../composer/ComposerParts";
import { useGrowingInput } from "../composer/useGrowingInput";
import { Markdown } from "../markdown/Markdown";
import { RAIL_LINK } from "../rail/parts";
import { BriefStep, lastReply, recentSteps, StepRow } from "../rail/steps";
import { agentStateLabel } from "../transcript/AgentAvatar";
import { SubagentModelContext } from "../transcript/SubagentModelContext";
import { SubagentNow, SubagentTime } from "../transcript/SubagentReadout";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import type { Tone } from "../ui/data";
import { Icon } from "../ui/icons";
import { ErrorText, Spinner } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import {
	openSubagent,
	SubagentLoadFailed,
	useSubagentSession,
} from "./Dialogs";
import { InfoLayer, InfoTag } from "./info-parts";
import { SubagentFace } from "./SubagentFace";
import { SubagentSteers } from "./SubagentSteers";

const NO_NOTICES: Parameters<typeof buildTranscriptHistory>[0]["notices"] = [];

const TONE: Partial<Record<AgentVisualState, Tone>> = {
	running: "accent",
	done: "ok",
	failed: "err",
};

export function SubagentLayer({
	threadId,
	row,
	onBack,
}: {
	threadId: string;
	row: SubagentNode["row"];
	onBack: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const session = useSubagentSession(threadId, row.id, row.file);
	const { state, messages, progress } = session;
	const history = useMemo(
		(): TranscriptHistory =>
			buildTranscriptHistory({
				entries: remoteSubagentEntries(messages),
				leafEntryId: undefined,
				notices: NO_NOTICES,
			}),
		[messages],
	);
	const steps = useMemo(() => recentSteps(history, {}, []), [history]);
	const { text } = useMemo(() => lastReply(history), [history]);
	const agent = session.agent ?? row.agent;
	const running = state === "running" || state === "pending";
	const label = agentStateLabel(t, state, session.archiveReason);
	const now = running ? progress?.activity : undefined;
	const recent = steps.length === 0 ? (progress?.recent ?? []) : [];
	const listed = steps.length + recent.length;
	const empty = listed === 0 && !text;
	return (
		<InfoLayer
			testId="subagent-layer"
			onBack={onBack}
			title={
				<>
					<SubagentFace agent={agent} size={24} />
					<span className="truncate">{agent}</span>
					{label && state !== "archived" && (
						<InfoTag tone={TONE[state] ?? "neutral"}>{label}</InfoTag>
					)}
				</>
			}
			actions={
				running &&
				session.controllable && (
					<button
						type="button"
						className="tap inline-flex h-8 shrink-0 items-center gap-1.5 rounded-sm px-2.5 text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-err"
						onClick={() =>
							void session.act({ type: "cancel_subagent", subagentId: row.id })
						}
					>
						<Icon name="stop" weight="fill" size={11} aria-hidden />
						{t("rail.thread.stop")}
					</button>
				)
			}
			foot={
				running &&
				session.controllable && (
					<Steer
						threadId={threadId}
						id={row.id}
						onSend={(message) =>
							session.act(steerSubagentFrame(row.id, message, [], []))
						}
					/>
				)
			}
		>
			<h2 className="m-0 mt-2 font-semibold text-fg text-lg leading-6 [overflow-wrap:anywhere]">
				{session.description ?? subagentName(row.id)}
			</h2>
			{(session.timing || progress?.toolCount) && (
				<p className="m-0 mt-1 flex items-center gap-2 text-faint text-xs tabular-nums">
					{session.timing && (
						<SubagentTime running={running} timing={session.timing} />
					)}
					{progress?.toolCount !== undefined && (
						<span>{t("panel.stepCount", { count: progress.toolCount })}</span>
					)}
					{progress?.cost !== undefined && (
						<span>{formatCost(progress.cost)}</span>
					)}
					{progress?.contextTokens !== undefined && progress.resolvedModel && (
						<SubagentModelContext
							tokens={progress.contextTokens}
							model={progress.resolvedModel}
						/>
					)}
				</p>
			)}
			{state === "archived" && (
				<p className="m-0 mt-1 text-faint text-xs">{label}</p>
			)}
			<ErrorText error={session.error} />
			{empty && session.msgs.error ? (
				<SubagentLoadFailed msgs={session.msgs} />
			) : empty && session.msgs.isLoading ? (
				<div className="mt-4">
					<Skeleton variant="rows" count={3} />
				</div>
			) : (
				<>
					{(listed > 0 || now) && (
						<ul className="m-0 mt-4 list-none p-0">
							{steps.map((s, i) => (
								<StepRow
									key={s.id}
									step={s}
									failed={!running}
									past={now !== undefined || i < listed - 1}
								/>
							))}
							{recent.map((s, i) => (
								<BriefStep
									// biome-ignore lint/suspicious/noArrayIndexKey: 只有最近几条，没有编号
									key={i}
									{...s}
									past={now !== undefined || i < listed - 1}
								/>
							))}
							{now && (
								<li className="rail-row-in flex items-center gap-2.5 py-1 font-medium text-[0.8125rem] text-fg leading-5">
									<span className="grid h-5 w-5 shrink-0 place-items-center">
										<Spinner size={12} />
									</span>
									<SubagentNow activity={now} brief />
								</li>
							)}
						</ul>
					)}
					{text && (
						<div className="mt-4 text-[0.875rem]" data-testid="subagent-reply">
							<Markdown text={text} />
						</div>
					)}
				</>
			)}
			<div className="mt-3 empty:hidden">
				<SubagentSteers
					threadId={threadId}
					id={row.id}
					steers={session.steers}
				/>
			</div>
			<button
				type="button"
				className={`${RAIL_LINK} mt-3 -ml-1`}
				onClick={() => openSubagent(row)}
			>
				{t("panel.subagentFull")}
				<Icon name="chevronRight" size={12} aria-hidden />
			</button>
		</InfoLayer>
	);
}

/** 追加一句：草稿和子 agent 整页的输入框是同一份。 */
function Steer({
	threadId,
	id,
	onSend,
}: {
	threadId: string;
	id: string;
	onSend: (message: string) => Promise<boolean>;
}): ReactNode {
	const { t } = useTranslation();
	const key = `steer:${threadId}:${id}`;
	const [text, setText] = useKeptDraft(key, "");
	const ref = useRef<HTMLTextAreaElement>(null);
	const ime = useImeComposition();
	const [sending, sendDraft] = useKeptSend(key, ref, ime.isComposing);
	useGrowingInput(ref, text, false);
	const message = text.trim();
	const send = () => {
		if (message) void sendDraft(() => onSend(message));
	};
	return (
		<div className="shrink-0 border-border border-t px-3 pt-2.5 pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.625rem))]">
			<div className="flex items-end rounded-lg border border-border bg-panel p-1.5 transition-colors duration-150 focus-within:border-accent/60">
				<textarea
					ref={ref}
					rows={1}
					data-draft-kept=""
					value={text}
					aria-label={t("rail.thread.append")}
					placeholder={t("rail.thread.append")}
					className={composerInputClass(false, "px-1.5 py-1.5", "min-h-8")}
					onChange={(e) => setText(e.target.value)}
					onKeyDown={(e: KeyboardEvent<HTMLTextAreaElement>) => {
						if (ime.shouldIgnoreKeyDown(e) || !isSendKey(e.nativeEvent)) return;
						e.preventDefault();
						send();
					}}
					onCompositionStart={ime.onCompositionStart}
					onCompositionEnd={ime.onCompositionEnd}
					onBlur={ime.onBlur}
				/>
				<SendKey
					label={t("common.send")}
					disabled={!message || sending}
					waiting={sending}
					onClick={send}
				/>
			</div>
		</div>
	);
}
