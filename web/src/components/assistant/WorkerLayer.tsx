/**
 * 右侧栏里看和处理一条派出的线程，不离开当前对话：谁在做、做到哪了、等主人时的提问卡（`WorkerAsk`）、最近回复、
 * 改过的文件、最近几步，底部追加指示。
 *
 * - 只订阅、不 focus：在这里看不算已读，左边的对话照旧。
 * - 停止、发消息与线程页是同一套动作：运行中默认插话（steer），没在跑就开始新的一轮；停止或出错后发一条就能继续。
 * - 流式增量不进来：正文与步骤只按已落地的条目和运行中的工具算。
 */
import {
	type KeyboardEvent,
	lazy,
	type ReactNode,
	Suspense,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate } from "react-router";
import type { Thread } from "../../api/client";
import { useWorkItems, type WorkItem } from "../../api/workitem-queries";
import { turnAnswers } from "../../lib/answers";
import { threadBotId, threadPath, useWorkThreadPath } from "../../lib/bots";
import { useSharedClock } from "../../lib/clock";
import { isSendKey } from "../../lib/composer";
import { formatRelative, formatUptime } from "../../lib/format";
import { useImeComposition } from "../../lib/ime";
import { SWAP_HOLD_TIMEOUT_MS } from "../../lib/orb-swap";
import {
	newFileDiff,
	type RunFile,
	toolPatchModel,
} from "../../lib/run-changes";
import { elapsedSince } from "../../lib/server-clock";
import { parseTitleCard } from "../../lib/title";
import { useBreakpoint } from "../../lib/viewport";
import { OmpCommandError, realtime } from "../../realtime/socket";
import {
	dismissViewAwaits,
	isThreadBusy,
	promptFrame,
} from "../../state/actions";
import { useKeptDraft, useKeptSend } from "../../state/kept-drafts";
import type { JsonRecord } from "../../state/message-builder";
import { stopRun, useAutoContinuing, useStopping } from "../../state/stop-run";
import {
	agentQueryable,
	getThreadStore,
	indexStore,
	useConnection,
	useIndex,
	useThread,
	useThreadGone,
} from "../../state/stores";
import { dockPendingUi, type LiveTool } from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import {
	buildTranscriptHistory,
	type TranscriptHistory,
} from "../../state/transcript";
import type { RunReviewSel } from "../../state/ui";
import { toolCallStatus } from "../../tool-render/facts";
import { Elapsed } from "../../tool-render/parts";
import { baseToolName, resolveToolRenderer } from "../../tool-render/registry";
import { xdevCardOf } from "../../tool-render/tools/xdev";
import { isRecord } from "../../tool-render/util";
import { useRecordedChanges } from "../changes/turn-snapshot";
import { composerInputClass, SendKey } from "../composer/ComposerParts";
import { useGrowingInput } from "../composer/useGrowingInput";
import { CardGlyph } from "../layout/pane-parts";
import { Markdown } from "../markdown/Markdown";
import {
	RAIL_BTN,
	RAIL_LINK,
	RAIL_ROW,
	RailEmpty,
	RailFold,
	RailRow,
	RailSection,
	RailTile,
	railStateOf,
} from "../rail/parts";
import { RailLayer } from "../rail/RailLayer";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { usePendingResizeCount } from "../thread/OrbResize";
import { Foldable } from "../transcript/Foldable";
import { textOfContent, toolResultLike } from "../transcript/MessageView";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { Dialog, describeError, Spinner } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import { useOpenWorkItem } from "../workitems/item-link";
import { useBotName } from "./bot-name";
import {
	isDecision,
	isDesktopRequest,
	useWorkerSubscription,
	WorkerAsk,
} from "./WorkerAsk";
import { workerLive, workerTitle } from "./WorkerRow";
import "../../tool-render/tool-render.css";

const RunReview = lazy(() => import("../changes/RunReview"));

/** 「过程」列最近几步，其余到线程里看。 */
const STEPS = 6;
/** 改过的文件先列几个。 */
const FILES = 6;

export function WorkerLayer(props: {
	threadId: string;
	back: string;
	onBack: () => void;
}): ReactNode {
	// 换一条线程就换一份界面状态（刚发的、错误、展开）
	return <WorkerScreen key={props.threadId} {...props} />;
}

function WorkerScreen({
	threadId,
	back,
	onBack,
}: {
	threadId: string;
	back: string;
	onBack: () => void;
}): ReactNode {
	const { t } = useTranslation();
	useWorkerSubscription(threadId);
	const gone = useThreadGone(threadId);
	const indexed = useIndex((s) => s.threads[threadId]);
	const loaded = useThread(threadId, (s) => s.thread);
	const thread = indexed ?? loaded;
	const [sent, setSent] = useState<readonly string[]>([]);
	if (gone)
		return (
			<RailLayer back={back} onBack={onBack} testId="worker-layer">
				<RailEmpty
					testId="worker-gone"
					action={t("common.back")}
					onAction={onBack}
				>
					{t("notFoundPage.thread")}
				</RailEmpty>
			</RailLayer>
		);
	return (
		<RailLayer
			back={back}
			onBack={onBack}
			testId="worker-layer"
			actions={thread && <StopButton thread={thread} />}
			foot={
				<Append
					threadId={threadId}
					onSent={(text) => setSent((s) => [...s, text])}
				/>
			}
		>
			{thread ? <WorkerBody thread={thread} sent={sent} /> : <Loading />}
		</RailLayer>
	);
}

/** 还没读到；连不上时说明在等什么。 */
function Loading(): ReactNode {
	const { t } = useTranslation();
	const status = useConnection((s) => s.status);
	return (
		<div className="px-4 pt-4">
			{status !== "open" && status !== "idle" && (
				<p role="status" className="m-0 mb-3 text-muted text-sm">
					{t(`connection.${status}`)}
				</p>
			)}
			<Skeleton variant="rows" count={4} />
		</div>
	);
}

function StopButton({ thread }: { thread: Thread }): ReactNode {
	const { t } = useTranslation();
	const continuing = useAutoContinuing(thread.id);
	const stopping = useStopping(thread.id);
	const running = useThread(thread.id, (s) => s.running);
	if (
		thread.state !== "working" &&
		thread.state !== "awaiting_input" &&
		!running &&
		!continuing
	)
		return null;
	return (
		<button
			type="button"
			data-testid="worker-stop"
			className="tap inline-flex h-8 items-center gap-1.5 rounded-sm px-2.5 text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-err disabled:opacity-60"
			disabled={stopping}
			aria-busy={stopping}
			onClick={() => void stopRun(thread.id, { type: "abort" })}
		>
			{stopping ? (
				<Spinner size={11} />
			) : (
				<Icon name="stop" weight="fill" size={11} aria-hidden />
			)}
			{t("rail.thread.stop")}
		</button>
	);
}

function WorkerBody({
	thread,
	sent,
}: {
	thread: Thread;
	sent: readonly string[];
}): ReactNode {
	const { t } = useTranslation();
	const threadId = thread.id;
	const ready = useThread(threadId, (s) => s.snapshotReceived);
	const entries = useThread(threadId, (s) => s.entries);
	const leafEntryId = useThread(threadId, (s) => s.leafEntryId);
	const notices = useThread(threadId, (s) => s.notices);
	const history = useMemo(
		() => buildTranscriptHistory({ entries, leafEntryId, notices }),
		[entries, leafEntryId, notices],
	);
	const last = useMemo(() => lastReply(history), [history]);
	const stopped = thread.state === "idle" && last.aborted;
	return (
		<div className="pt-3 pb-6">
			<WorkerHead thread={thread} stopped={stopped} />
			<Origin thread={thread} />
			{thread.state === "awaiting_input" && (
				<div className="mt-3 px-3">
					<WorkerAsk
						threadId={threadId}
						fallback={<Elsewhere threadId={threadId} />}
					/>
				</div>
			)}
			{sent.length > 0 && (
				<ul className="m-0 mt-3 flex list-none flex-col items-end gap-2 px-4 py-0">
					{sent.map((text, i) => (
						<li
							// biome-ignore lint/suspicious/noArrayIndexKey: 只在末尾追加
							key={i}
							data-worker-sent=""
							className="ml-8 whitespace-pre-wrap rounded-lg bg-accent-soft px-3.5 py-2 text-[13.5px] text-fg leading-[21px] [overflow-wrap:anywhere]"
						>
							{text}
						</li>
					))}
				</ul>
			)}
			{ready || entries.length > 0 ? (
				<div className="mt-4">
					{last.text && (
						<RailSection title={t("rail.thread.reply")} testId="worker-reply">
							<Foldable
								lines={last.text.split("\n").length}
								className="px-2"
								toggleClassName="-ml-1.5 pt-1"
							>
								<div className="text-fg [&_.md]:text-sm! [&_.md]:leading-relaxed!">
									<Markdown text={last.text} />
								</div>
							</Foldable>
						</RailSection>
					)}
					<Files threadId={threadId} title={workerTitle(thread, t)} />
					<Steps
						threadId={threadId}
						history={history}
						failed={thread.state === "error"}
					/>
				</div>
			) : (
				<Loading />
			)}
		</div>
	);
}

/** 头像、标题、「谁在做 · 用时」，以及正在做什么或为什么停下。 */
function WorkerHead({
	thread,
	stopped,
}: {
	thread: Thread;
	stopped: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { name } = useThreadFace(thread);
	const now = useSharedClock(30_000);
	const { state } = thread;
	const span = () =>
		formatUptime(elapsedSince(thread.stateChangedAt, now), i18n.language);
	const when =
		state === "working" || state === "provisioning"
			? t("rail.thread.elapsed", { time: span() })
			: state === "awaiting_input"
				? t("rail.thread.waited", { time: span() })
				: formatRelative(thread.stateChangedAt, now);
	const badge = stopped ? "stopped" : railStateOf(state);
	return (
		<header className="px-4">
			<div className="flex items-center gap-3">
				<ThreadFace thread={thread} size={44} state={badge} />
				<div className="min-w-0 flex-1">
					<h2 className="m-0 font-semibold text-[16px] text-fg leading-[22px] [overflow-wrap:anywhere]">
						{workerTitle(thread, t)}
					</h2>
					<p className="m-0 mt-0.5 truncate text-[12.5px] text-muted">
						{name} · {when}
					</p>
				</div>
			</div>
			{state !== "awaiting_input" && (
				<p
					data-testid="worker-state"
					data-state={badge}
					className={`m-0 mt-3 flex gap-2 text-[13.5px] leading-5 ${state === "error" ? "text-err" : "text-muted"}`}
				>
					<span className="grid h-5 w-4 shrink-0 place-items-center">
						{badge === "run" ? (
							<Spinner size={13} />
						) : (
							<Icon
								name={STATE_ICON[badge]}
								size={14}
								weight="fill"
								aria-hidden
							/>
						)}
					</span>
					<span className="min-w-0 [overflow-wrap:anywhere]">
						{stopped ? t("rail.thread.stopped") : workerLive(thread, t)}
					</span>
				</p>
			)}
		</header>
	);
}

const STATE_ICON: Record<"wait" | "err" | "done" | "stopped", IconName> = {
	wait: "message",
	err: "xCircle",
	done: "checkCircle",
	stopped: "minusCircle",
};

/** 所属事项与派出它的对话；正开着的就是那次对话时不列。 */
function Origin({ thread }: { thread: Thread }): ReactNode {
	const { pathname } = useLocation();
	const botId = thread.originBotId ?? "";
	const items = useWorkItems(botId, "open", botId !== "").data?.items;
	const item = items?.find((x) =>
		x.links.some((l) => l.kind === "thread" && l.ref === thread.id),
	);
	const parent = useIndex((s) =>
		thread.parentThreadId ? s.threads[thread.parentThreadId] : undefined,
	);
	const from =
		parent && threadPath(parent, pathname) !== pathname ? parent : undefined;
	if (!item && !from) return null;
	return (
		<div className="mt-2 px-2">
			{item && <ItemRow item={item} />}
			{from && <FromRow parent={from} />}
		</div>
	);
}

function ItemRow({ item }: { item: WorkItem }): ReactNode {
	const open = useOpenWorkItem();
	return (
		<RailRow
			data-testid="worker-item"
			pic={
				item.icon ? (
					<RailTile>
						<CardGlyph icon={item.icon} bare />
					</RailTile>
				) : (
					<RailTile icon="list" />
				)
			}
			title={
				<>
					<span className="mr-1.5 font-normal text-faint tabular-nums">
						#{item.number}
					</span>
					{item.title}
				</>
			}
			more
			onClick={() => open(item.number)}
		/>
	);
}

function FromRow({ parent }: { parent: Thread }): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const main = parent.main === true;
	const botId = threadBotId(parent);
	const name = useBotName(botId, main);
	return (
		<RailRow
			data-testid="worker-from"
			pic={
				main ? (
					<AssistantAvatar botId={botId} size={32} />
				) : (
					<RailTile icon="message" />
				)
			}
			title={
				main ? name : parseTitleCard(parent.title).text || t("thread.untitled")
			}
			sub={t("rail.thread.from")}
			more
			onClick={() => navigate(threadPath(parent, pathname))}
		/>
	);
}

/** 不能在侧栏里答的等待：写明是什么事，给去线程的入口。 */
function Elsewhere({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const path = useWorkThreadPath(threadId);
	const resize = usePendingResizeCount(threadId) > 0;
	const kind = useThread(threadId, (s) => {
		if (!s.snapshotReceived) return null;
		const docked = dockPendingUi(s);
		if (docked.some((r) => isDecision(r) && !isDesktopRequest(r)))
			return "approve";
		if (docked.some(isDesktopRequest)) return "desktop";
		if (s.planProposal) return "plan";
		if (s.pendingUi.length > 0) return "view";
		return resize ? "resize" : null;
	});
	if (!kind) return null;
	return (
		<div
			data-testid="worker-elsewhere"
			className="flex items-center gap-3 rounded-lg border border-accent/35 px-3.5 py-2.5"
		>
			<span className="min-w-0 flex-1 text-[13.5px] text-fg leading-5">
				{t(`rail.thread.elsewhere.${kind}`)}
			</span>
			<Link to={path} className={RAIL_BTN}>
				{t("rail.thread.handle")}
			</Link>
		</div>
	);
}

// ---------------------------------------------------------------- 最近回复

/** 最后一轮说完的答复；这一轮还没说话时是之前最近的一段。`aborted`：最后一条是主人停下来的。 */
function lastReply(history: TranscriptHistory): {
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

// ---------------------------------------------------------------- 改过的文件

/** 工具记录里这个文件前后加减的行数；没有记录 diff 时为 null。 */
function linesOf(file: RunFile): { add: number; del: number } | null {
	let known = false;
	let add = 0;
	let del = 0;
	for (const c of file.changes) {
		const diff =
			c.diff ?? (c.content !== undefined ? newFileDiff(c.content) : null);
		if (diff === null) continue;
		known = true;
		for (const { kind } of toolPatchModel(diff).lines) {
			if (kind === "add") add++;
			else if (kind === "del") del++;
		}
	}
	return known ? { add, del } : null;
}

function Files({
	threadId,
	title,
}: {
	threadId: string;
	/** 线程标题，作改动弹窗的标题 */
	title: string;
}): ReactNode {
	const { t } = useTranslation();
	const review = useRecordedChanges(threadId);
	const { files } = review.run;
	const lines = useMemo(() => files.map(linesOf), [files]);
	// 只读到最近一段对话时，更早改过的不在里面，不能当成总数
	const partial = useThread(threadId, (s) => s.windowStart > 0);
	const [all, setAll] = useState(false);
	const [picked, setPicked] = useState<{
		file: string;
		review: RunReviewSel;
	} | null>(null);
	if (files.length === 0) return null;
	const shown =
		all || files.length <= FILES + 1 ? files : files.slice(0, FILES);
	return (
		<RailSection
			title={t(partial ? "rail.thread.recentFiles" : "rail.thread.files", {
				count: files.length,
			})}
			testId="worker-files"
		>
			<ul className="m-0 list-none p-0">
				{shown.map((f, i) => {
					const slash = f.path.lastIndexOf("/");
					const n = lines[i];
					return (
						<li key={f.path}>
							<button
								type="button"
								className={`${RAIL_ROW} pointer-coarse:min-h-10 hover:bg-hover`}
								title={f.path}
								onClick={() => setPicked({ file: f.path, review })}
							>
								<FileTypeIcon name={f.path} size={16} />
								<span className="flex min-w-0 flex-1 text-[13px]">
									<span className="min-w-0 truncate text-faint">
										{f.path.slice(0, slash + 1)}
									</span>
									<span className="max-w-full shrink-0 truncate text-fg">
										{f.path.slice(slash + 1)}
									</span>
								</span>
								{n && (
									<span className="shrink-0 text-xs tabular-nums">
										<span className="text-ok">+{n.add}</span>{" "}
										<span className={n.del > 0 ? "text-err" : "text-faint"}>
											−{n.del}
										</span>
									</span>
								)}
							</button>
						</li>
					);
				})}
			</ul>
			{shown.length < files.length && (
				<button
					type="button"
					className={`${RAIL_LINK} mt-1 ml-1`}
					onClick={() => setAll(true)}
				>
					{t("rail.thread.allFiles", { count: files.length })}
				</button>
			)}
			{picked && (
				<Dialog open size="xl" title={title} onClose={() => setPicked(null)}>
					<div className="h-[min(70dvh,40rem)] overflow-hidden rounded-lg border border-border">
						<Suspense
							fallback={
								<div className="p-3">
									<Skeleton variant="rows" count={5} />
								</div>
							}
						>
							<RunReview
								threadId={threadId}
								review={picked.review}
								title={t("runReview.recorded")}
								initialFile={picked.file}
								openFile={null}
							/>
						</Suspense>
					</div>
				</Dialog>
			)}
		</RailSection>
	);
}

// ---------------------------------------------------------------- 过程

interface Step {
	id: string;
	name: string;
	args: unknown;
	result: unknown;
	live: LiveTool | undefined;
	interrupted: boolean;
}

/** 最近几次工具调用，旧的在前：已落地的接上还没并入消息的运行中工具。 */
function recentSteps(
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

function Steps({
	threadId,
	history,
	failed,
}: {
	threadId: string;
	history: TranscriptHistory;
	/** 线程已经出错停下：没有结果的那一步不再算在跑 */
	failed: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const path = useWorkThreadPath(threadId);
	const liveTools = useThread(threadId, (s) => s.liveTools);
	const order = useThread(threadId, (s) => s.liveToolOrder);
	const steps = useMemo(
		() => recentSteps(history, liveTools, order),
		[history, liveTools, order],
	);
	const link = (
		<Link to={path} className={RAIL_LINK} data-testid="worker-open">
			{t("rail.thread.open")}
			<Icon name="chevronRight" size={12} aria-hidden />
		</Link>
	);
	if (steps.length === 0)
		return <div className="mt-4 px-3 first:mt-0">{link}</div>;
	return (
		<RailFold
			title={t("rail.thread.steps")}
			count={undefined}
			initial
			testId="worker-steps"
		>
			<ul className="m-0 list-none px-2 py-0">
				{steps.map((s) => (
					<StepRow key={s.id} step={s} failed={failed} />
				))}
			</ul>
			<div className="mt-1 pl-[30px]">{link}</div>
		</RailFold>
	);
}

/** 一步：为什么调用（意图），没写意图时是工具名加参数摘要，与工具卡头部同一套。 */
function StepRow({ step, failed }: { step: Step; failed: boolean }): ReactNode {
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
				<span className="line-clamp-2 min-w-0 flex-1 text-fg [overflow-wrap:anywhere]">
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

// ---------------------------------------------------------------- 追加指示

/** 一条指示的去向：没有 `error` = 还在等结果。 */
interface Outgoing {
	error?: unknown;
}

/** 正挂着的输入框，按线程。 */
const inputs = new Map<string, HTMLElement>();

/** 主人此刻看得到这条线程的输入框（没返回，侧栏也没收起）。 */
function isInView(threadId: string): boolean {
	const el = inputs.get(threadId);
	return el !== undefined && el.closest("[inert], [hidden]") === null;
}

function Append({
	threadId,
	onSent,
}: {
	threadId: string;
	onSent: (text: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const key = `worker:${threadId}`;
	const [text, setText] = useKeptDraft(key, "");
	// 与草稿放在一起：等结果时返回了，没发出去的原因再进来还看得到；会话结束时一并清掉
	const [outgoing, setOutgoing] = useKeptDraft<Outgoing | null>(
		`worker-send:${threadId}`,
		null,
	);
	const error = outgoing?.error;
	const ref = useRef<HTMLTextAreaElement>(null);
	const ime = useImeComposition();
	const [sending, sendDraft] = useKeptSend(key, ref, ime.isComposing);
	useGrowingInput(ref, text, false);
	useEffect(() => {
		const el = ref.current;
		if (!el) return;
		inputs.set(threadId, el);
		return () => {
			if (inputs.get(threadId) === el) inputs.delete(threadId);
		};
	}, [threadId]);
	// 宽屏的侧栏外层不为软键盘留底，自己让；窄屏外层已经让过
	const ownInset = useBreakpoint() === "expanded";
	// 环境没有了、也没有可恢复的备份：只能看
	const dead = useThread(
		threadId,
		(s) => s.snapshotReceived && !s.thread?.orbId && !s.thread?.workspace,
	);
	const asleep = useThread(threadId, (s) => !agentQueryable(s));
	const message = text.trim();
	const send = () => {
		if (!message || dead) return;
		void sendDraft(async () => {
			const s = getThreadStore(threadId).getState();
			const mine: Outgoing = {};
			setOutgoing(mine);
			/** 记下结果；会话已经结束（记录清掉了）时返回假。 */
			const settle = (next: Outgoing | null) => {
				let kept = false;
				setOutgoing((now) => {
					kept = now === mine;
					return kept ? next : now;
				});
				return kept;
			};
			const tell = (e: unknown) => {
				const thread =
					indexStore.getState().threads[threadId] ??
					getThreadStore(threadId).getState().thread;
				const reason = describeError(e, t);
				showToast({
					text: thread ? `${workerTitle(thread, t)} · ${reason}` : reason,
					tone: "err",
				});
			};
			// 直接打字就是不按卡片回答：挂起的视图调用先结束，消息随后送达（同线程输入框）
			dismissViewAwaits(threadId);
			try {
				await realtime.cmd(
					threadId,
					promptFrame(
						isThreadBusy(s) && !s.thread?.workspace ? "steer" : "prompt",
						message,
						[],
					),
					// 环境还没就绪时服务端先存下、就绪后送出，等多久都不算失败
					agentQueryable(s) ? undefined : SWAP_HOLD_TIMEOUT_MS,
				);
			} catch (e) {
				// 服务端已把它退回线程的输入框：这里不再留一份
				if (e instanceof OmpCommandError && e.code === "send_returned") {
					if (settle(null)) tell(e);
					return true;
				}
				if (settle({ error: e }) && !isInView(threadId)) tell(e);
				return false;
			}
			settle(null);
			onSent(message);
			return true;
		});
	};
	const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
		if (ime.shouldIgnoreKeyDown(e) || !isSendKey(e.nativeEvent)) return;
		e.preventDefault();
		send();
	};
	return (
		<div
			className={`shrink-0 border-border border-t px-3 pt-2.5 ${ownInset ? "pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.625rem))]" : "pb-2.5"}`}
		>
			{error !== undefined && (
				<p
					role="alert"
					className="m-0 px-1 pb-2 text-err text-xs [overflow-wrap:anywhere]"
				>
					{describeError(error, t)}
				</p>
			)}
			{sending && asleep && (
				<p role="status" className="m-0 px-1 pb-2 text-muted text-xs">
					{t("rail.thread.held")}
				</p>
			)}
			<div className="flex items-end rounded-lg border border-border bg-panel p-1.5 transition-colors duration-150 focus-within:border-accent/60">
				<textarea
					ref={ref}
					rows={1}
					data-draft-kept=""
					value={text}
					disabled={dead}
					aria-label={t("rail.thread.append")}
					placeholder={t(dead ? "rail.thread.dead" : "rail.thread.append")}
					className={`${composerInputClass(false, "px-1.5 py-1.5", "min-h-8")} disabled:cursor-not-allowed`}
					onChange={(e) => {
						setText(e.target.value);
						// 改了内容，上次没发出去的原因就过时了；还在等结果的留着
						setOutgoing((now) => (now?.error === undefined ? now : null));
					}}
					onKeyDown={onKeyDown}
					onCompositionStart={ime.onCompositionStart}
					onCompositionEnd={ime.onCompositionEnd}
					onBlur={ime.onBlur}
				/>
				<SendKey
					label={t("common.send")}
					disabled={!message || dead || sending}
					waiting={sending}
					onClick={send}
				/>
			</div>
		</div>
	);
}
