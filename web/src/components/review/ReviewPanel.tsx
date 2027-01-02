/** 右栏「检查」：第几遍、结论、意见，和检查的 agent 一步步做了什么（它那条隐藏对话的转录）。 */
import { type ReactNode, useEffect, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useReview, useThreadChecks } from "../../api/review-queries";
import { formatCost, formatDuration } from "../../lib/format";
import {
	checkerOf,
	checkLive,
	fateOf,
	type ReviewCheck,
	whyText,
} from "../../lib/review";
import { realtime } from "../../realtime/socket";
import { TAIL_ENTRIES, useThread } from "../../state/stores";
import {
	buildTranscript,
	buildTranscriptHistory,
} from "../../state/transcript";
import { uiStore, useUi } from "../../state/ui";
import {
	TranscriptContext,
	type TranscriptContextValue,
	type TurnIdentities,
} from "../transcript/context";
import { Transcript } from "../transcript/Transcript";
import { Icon } from "../ui/icons";
import { ModelLogo } from "../ui/ModelLogo";
import { Spinner } from "../ui/primitives";
import { useStepsOf } from "./ReviewCheckRow";
import { ReviewItems } from "./ReviewItems";
import { type Face, MoodFace, useFaceOf } from "./who";

const noop = () => {};

export function ReviewPanel({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const { detail } = useReview(threadId);
	const picked = useUi((s) =>
		s.reviewCheck?.threadId === threadId ? s.reviewCheck.checkId : undefined,
	);
	const current = detail.steps.flatMap((s) => s.check ?? []);
	const inCycle = current.some((c) => c.id === picked);
	const all = useThreadChecks(threadId, picked !== undefined && !inCycle);
	const old = inCycle ? undefined : all?.find((c) => c.id === picked);
	const checks = old
		? (all ?? []).filter((c) => c.cycle === old.cycle).reverse()
		: current;
	const shown = checks.find((c) => c.id === picked) ?? checks.at(-1);
	if (!shown)
		return (
			<p className="p-6 text-center text-faint text-sm">
				{t("crosscheck.empty")}
			</p>
		);
	return (
		<div data-testid="review-panel" className="flex h-full min-h-0 flex-col">
			{checks.length > 1 && (
				<div className="mx-4 mt-3 flex shrink-0 rounded-full bg-inset p-0.5">
					{checks.map((c, k) => (
						<button
							key={c.id}
							type="button"
							aria-pressed={c === shown}
							onClick={() => uiStore.getState().setReviewCheck(threadId, c.id)}
							className={`flex h-7 flex-1 items-center justify-center gap-1.5 rounded-full text-xs ${c === shown ? "bg-[var(--segment-on)] font-medium shadow-xs" : "text-muted hover:text-fg"}`}
						>
							{t("crosscheck.nth", { n: k + 1 })}
							<Verdict check={c} />
						</button>
					))}
				</div>
			)}
			<CheckBody key={shown.id} threadId={threadId} check={shown} />
		</div>
	);
}

function Verdict({ check }: { check: ReviewCheck }): ReactNode {
	if (checkLive(check)) return <Spinner size={9} />;
	const [icon, tone] =
		check.state === "passed"
			? (["check", "text-ok"] as const)
			: check.state === "changes"
				? (["undo", "text-warn"] as const)
				: (["minus", "text-faint"] as const);
	return <Icon name={icon} size={11} className={tone} />;
}

function CheckBody({
	threadId,
	check,
}: {
	threadId: string;
	check: ReviewCheck;
}): ReactNode {
	const { t } = useTranslation();
	const faceOf = useFaceOf();
	const { steps, index, review } = useStepsOf(threadId, check.id);
	const face = faceOf(checkerOf(check));
	const live = checkLive(check);
	const items = check.verdict?.items ?? [];
	const stuck = index === steps.length - 1 && review?.state === "asking";
	const head = live
		? t("crosscheck.checking")
		: check.state === "passed"
			? t("crosscheck.noProblem")
			: check.state === "changes"
				? t(stuck ? "crosscheck.left" : "crosscheck.toFix", {
						count: items.length,
					})
				: t(
						check.state === "failed"
							? "crosscheck.failed"
							: "crosscheck.unfinished",
					);
	return (
		<>
			<div className="max-h-[60%] shrink-0 overflow-y-auto overscroll-contain px-4 pt-4 pb-3">
				<div className="flex items-center gap-3">
					<MoodFace
						face={face}
						size={40}
						ring={live ? "running" : undefined}
						mood={
							check.state === "passed"
								? "ok"
								: check.state === "changes"
									? "back"
									: check.state === "failed"
										? "alert"
										: undefined
						}
					/>
					<div className="min-w-0">
						<h2 className="flex gap-2 font-semibold text-lg leading-6 tracking-tight">
							<span className="truncate">{face.name}</span>
							<span className="shrink-0">{head}</span>
						</h2>
						<div className="mt-0.5 flex flex-wrap items-center gap-x-2 text-faint text-xs tabular-nums">
							<CheckModel check={check} />
							{check.finishedAt !== undefined && (
								<>
									<span>
										{formatDuration(check.finishedAt - check.createdAt)}
									</span>
									<span>{formatCost(check.costUsd)}</span>
								</>
							)}
							<span
								title={t("crosscheck.reach")}
								className="inline-flex items-center gap-1"
							>
								<Icon name="lock" size={12} />
								{t("crosscheck.apart")}
							</span>
						</div>
					</div>
				</div>
				{check.state === "failed" && (
					<p
						className="mt-3 text-muted text-sm [overflow-wrap:anywhere]"
						title={check.detail}
					>
						{whyText(t, check.reason)}
					</p>
				)}
				{check.verdict?.summary && (
					<p className="mt-3 text-sm leading-6 [overflow-wrap:anywhere]">
						{check.verdict.summary}
					</p>
				)}
				{items.length > 0 && (
					<div className="mt-3 overflow-hidden rounded-lg border border-border">
						<ReviewItems
							threadId={threadId}
							items={items}
							fates={items.map((_, k) => fateOf(steps, index, k))}
							narrow
						/>
					</div>
				)}
				{check.focus && (
					<p className="mt-3 flex items-start gap-2 text-sm">
						<Icon
							name="target"
							size={14}
							className="mt-[3px] shrink-0 text-faint"
						/>
						<span>
							<span className="mr-2 text-muted">{t("crosscheck.focus")}</span>
							{check.focus}
						</span>
					</p>
				)}
			</div>
			{check.checkThreadId && (
				<>
					<h3 className="shrink-0 border-border border-t px-4 pt-2.5 font-semibold text-muted text-xs">
						{t("crosscheck.processTitle")}
					</h3>
					<CheckProcess
						checkThreadId={check.checkThreadId}
						face={face}
						live={live}
					/>
				</>
			)}
		</>
	);
}

/** 实际用的模型：直接选的就是它；按 role 查的以对话里的为准，没有就不写。 */
function CheckModel({ check }: { check: ReviewCheck }): ReactNode {
	const faceOf = useFaceOf();
	const known = useThread(check.checkThreadId ?? "", (s) => s.state?.model);
	const model =
		check.model ?? (known ? `${known.provider}/${known.id}` : undefined);
	if (!model) return null;
	const face = faceOf({ model });
	return (
		<span title={face.tip} className="inline-flex items-center gap-1">
			<ModelLogo
				model={face.model?.id ?? ""}
				provider={face.model?.provider}
				size={11}
			/>
			{face.name}
		</span>
	);
}

/** 检查的对话：它的第一句是控制面写的任务，不显示。 */
function CheckProcess({
	checkThreadId,
	face,
	live,
}: {
	checkThreadId: string;
	face: Face;
	live: boolean;
}): ReactNode {
	useEffect(
		() => realtime.subscribe(checkThreadId, { tail: TAIL_ENTRIES }),
		[checkThreadId],
	);
	const entries = useThread(checkThreadId, (s) => s.entries);
	const leafEntryId = useThread(checkThreadId, (s) => s.leafEntryId);
	const liveMessage = useThread(checkThreadId, (s) => s.liveMessage);
	const liveTools = useThread(checkThreadId, (s) => s.liveTools);
	const liveToolOrder = useThread(checkThreadId, (s) => s.liveToolOrder);
	const notices = useThread(checkThreadId, (s) => s.notices);
	const model = useMemo(() => {
		const s = {
			entries,
			leafEntryId,
			liveMessage,
			liveTools,
			liveToolOrder,
			notices,
		};
		return buildTranscript(s, buildTranscriptHistory(s));
	}, [entries, leafEntryId, liveMessage, liveTools, liveToolOrder, notices]);
	const items = useMemo(
		() =>
			model.items
				.filter((it) => it.kind !== "message" || it.message.role !== "user")
				.map((it) =>
					"entryId" in it && it.entryId ? { ...it, entryId: undefined } : it,
				),
		[model.items],
	);
	const identities = useMemo(
		(): TurnIdentities => ({
			faces: [],
			fallback: { name: face.name, avatar: face.identity ?? {} },
			fallbackKind: "agent",
		}),
		[face],
	);
	const ctx = useMemo(
		(): TranscriptContextValue => ({
			threadId: checkThreadId,
			subSession: true,
			toolResults: model.toolResults,
			toolEmbeds: model.toolEmbeds,
			interruptedTools: model.interruptedTools,
			sessionFiles: model.sessionFiles,
			openSubagent: noop,
			forkFrom: noop,
			rewindTo: noop,
			labelEntry: noop,
			openArtifact: noop,
			identities,
		}),
		[checkThreadId, model, identities],
	);
	return (
		<div className="relative min-h-0 flex-1">
			<TranscriptContext.Provider value={ctx}>
				<Transcript items={items} startAtTop={!live} insetBottom={16} />
			</TranscriptContext.Provider>
		</div>
	);
}
