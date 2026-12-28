/**
 * 输入框正上方的一行：这条对话现在在做什么、多久了、有几个子 agent。空闲时不出现，由常用语用这个位置。
 *
 * - 往上翻也不变，点文字回到最新；等着回答的卡片被收起时写在等什么，点它放回卡片。
 * - 刚做完留几秒，人不在底部或页面切走时等回来再计时。
 */
import type { TFunction } from "i18next";
import {
	type ReactNode,
	type RefObject,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Entry } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import i18n from "../../i18n";
import { levelOf } from "../../lib/approval-level";
import {
	askFormTitle,
	parseAskHtml,
	resolveAskFormDoc,
} from "../../lib/ask-form";
import { useSharedClock } from "../../lib/clock";
import { isSkillPromptCustomMessage } from "../../lib/custom-messages";
import { elapsedSince } from "../../lib/server-clock";
import { parseToolApproval } from "../../lib/tool-approval";
import type { ExtensionUiRequest } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { useThread } from "../../state/stores";
import { subagentName } from "../../state/subagent-entries";
import { subagentVisualState } from "../../state/subagent-tree";
import { dockPendingUi, type RetryStatus } from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import { activeBranch } from "../../state/transcript";
import { uiStore } from "../../state/ui";
import { formatElapsed, isRecord } from "../../tool-render/util";
import { useDockNotes } from "../composer/DockPill";
import { useAgentDesktop } from "../desktop/DesktopLiveCard";
import { AgentAvatar } from "../transcript/AgentAvatar";
import { SubagentNow, SubagentTime } from "../transcript/SubagentReadout";
import { StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import { describeError, Spinner } from "../ui/primitives";
import { approvalTitle } from "./approval-title";
import { useAsker } from "./asker";
import { openSubagent } from "./Dialogs";
import { usePendingResizeCount } from "./OrbResize";
import {
	type AgentRow,
	activeAgents,
	modelWaitSince,
	type RunStatus,
	SILENT_AFTER,
	useRunStatus,
} from "./run-status";
import { useOrbOf } from "./ThreadHeader";
import { callIdOf, useToolApproval } from "./ToolApprovalCard";
import { requestHeading } from "./UiRequestCard";

/** 一句话至少停这么久，一闪而过的跳过 */
const HOLD_MS = 1500;
/** 做完之后留多久 */
const DONE_MS = 4500;

/** 变得太快时先留着上一句，停够了再换成最新的。 */
function useSteady(text: string): string {
	const [shown, setShown] = useState(() => ({ text, at: Date.now() }));
	useEffect(() => {
		if (text === shown.text) return;
		const wait = shown.at + HOLD_MS - Date.now();
		const put = () => setShown({ text, at: Date.now() });
		if (wait <= 0 || shown.text === "") {
			put();
			return;
		}
		const id = setTimeout(put, wait);
		return () => clearTimeout(id);
	}, [text, shown]);
	return shown.text;
}

/**
 * 正在跑的这一轮从哪一刻开始（服务端时间）；记录里最后一轮已经结束时没有。
 * 跑到一半的插话、提问的回答仍属于同一轮：前一条助手消息停在调用工具上，就还没结束。
 */
export function runStart(
	entries: readonly Entry[],
	leaf: string | undefined,
): number | undefined {
	let start: number | undefined;
	let open = false;
	for (const e of activeBranch(entries, leaf).flat()) {
		const m = isRecord(e.payload) ? e.payload.message : undefined;
		const skill =
			e.type === "custom_message" && isSkillPromptCustomMessage(e.payload);
		const role = isRecord(m) ? m.role : undefined;
		if (!skill && role !== "user" && role !== "assistant") continue;
		if (!open) start = e.ts;
		open =
			role === "assistant" && isRecord(m) ? m.stopReason === "toolUse" : true;
	}
	return open ? start : undefined;
}

/** `since`（本机时间）之后的这一轮是不是正常做完了。 */
function finishedSince(
	entries: readonly Entry[],
	leaf: string | undefined,
	since: number,
): boolean {
	let stop: unknown;
	const now = Date.now();
	for (const e of activeBranch(entries, leaf).flat()) {
		if (e.ts === undefined || now - elapsedSince(e.ts, now) < since) continue;
		const m = isRecord(e.payload) ? e.payload.message : undefined;
		if (isRecord(m) && m.role === "assistant") stop = m.stopReason;
	}
	return stop === "stop";
}

function useVisible(): boolean {
	const [on, setOn] = useState(() => !document.hidden);
	useEffect(() => {
		const sync = () => setOn(!document.hidden);
		document.addEventListener("visibilitychange", sync);
		return () => document.removeEventListener("visibilitychange", sync);
	}, []);
	return on;
}

interface Ended {
	threadId: string;
	since: number;
	took: number;
}

/** 刚做完的那一轮用了多久；停够时间、又开始跑了就没有了。 */
function useJustDone(
	threadId: string,
	status: RunStatus | null,
	since: number | undefined,
	watching: boolean,
): { took: number } | null {
	const [ended, setEnded] = useState<Ended | null>(null);
	const was = useRef<{
		threadId: string;
		status: RunStatus | null;
		since: number | undefined;
	}>(null);
	useEffect(() => {
		// 换了线程：上一条对话的状态与它无关
		const prev = was.current?.threadId === threadId ? was.current : null;
		if (status || !prev) setEnded(null);
		else if (
			(prev.status === "working" || prev.status === "background") &&
			prev.since !== undefined
		)
			setEnded({
				threadId,
				since: prev.since,
				took: Date.now() - prev.since,
			});
		was.current = { threadId, status, since };
	}, [threadId, status, since]);
	// 最后一条消息常比「空闲」晚到一点：每次有新内容都再看一眼
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const ready = useMemo(
		() =>
			ended?.threadId === threadId && finishedSince(entries, leaf, ended.since),
		[ended, threadId, entries, leaf],
	);
	const visible = useVisible();
	useEffect(() => {
		if (!ended || !ready || !watching || !visible) return;
		const id = setTimeout(() => setEnded(null), DONE_MS);
		return () => clearTimeout(id);
	}, [ended, ready, watching, visible]);
	return ended && ready ? { took: ended.took } : null;
}

/** 同一轮里定下的起点不再往后挪：最后一条消息先到、状态重记时，按记录算出来的会变晚。 */
function useSteadyStart(
	threadId: string,
	running: boolean,
	raw: number | undefined,
): number | undefined {
	const turn = useThread(threadId, (s) => s.turn.current?.id);
	const [kept, setKept] = useState<{
		threadId: string;
		turn: string | undefined;
		since: number;
	} | null>(null);
	if (!running) {
		if (kept) setKept(null);
		return raw;
	}
	// 回合已经结束、线程还没静下来时没有回合 id，仍是刚才那一轮
	const same =
		kept?.threadId === threadId &&
		(turn === undefined || kept.turn === undefined || kept.turn === turn);
	const since =
		same && (raw === undefined || raw > kept.since) ? kept.since : raw;
	if (
		since !== undefined &&
		(!same || kept.since !== since || (turn && kept.turn !== turn))
	)
		setKept({ threadId, turn: turn ?? (same ? kept.turn : undefined), since });
	return since;
}

export interface StatusView {
	status: RunStatus | null;
	/** 这一行要不要出现 */
	shown: boolean;
	/** 从什么时候开始的（本机时间） */
	since: number | undefined;
	done: { took: number } | null;
	agents: readonly AgentRow[];
	desktop: boolean;
	/** 看过的失败不再标红 */
	markSeen: () => void;
}

/** 状态行的内容。放在外面算：常用语要不要让位、输入框要知道。 */
export function useStatusView(
	threadId: string,
	{
		watching,
		cardsFolded,
		desktopFolded,
	}: {
		/** 人看着对话的最新处：做完的那句只在这时倒计时 */
		watching: boolean;
		/** 等着回答的卡片正收着：由这一行写在等什么 */
		cardsFolded: boolean;
		/** 桌面的小画面正收着：由这一行写着「正在用电脑」 */
		desktopFolded: boolean;
	},
): StatusView {
	const running = useRunStatus(threadId);
	// 换配置的申请不拦着 agent 干活；只有卡片收起时才由这一行写着
	const resizing = usePendingResizeCount(threadId) > 0;
	const status = resizing && cardsFolded ? "waiting" : running;
	const workingAt = useThread(threadId, (s) =>
		s.thread?.state === "working" ? s.thread.stateChangedAt : undefined,
	);
	const began = useThread(threadId, (s) => s.turn.since);
	// 看着它开始的，从那一刻算；打开页面时已经在跑的看记录。答完提问状态会重记，取早的那个
	const watched = useThread(
		threadId,
		(s) => !!s.turn.current && s.turn.prior !== undefined,
	);
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const recorded = useMemo(
		() => (watched || running === null ? undefined : runStart(entries, leaf)),
		[watched, running, entries, leaf],
	);
	const starts = [recorded, workingAt]
		.filter((x) => x !== undefined)
		.map((at) => Date.now() - elapsedSince(at, Date.now()));
	const raw = watched
		? began
		: starts.length > 0
			? Math.min(...starts)
			: undefined;
	const since = useSteadyStart(threadId, running !== null, raw);
	const finished = useJustDone(threadId, running, since, watching);
	const [seen, setSeen] = useState<ReadonlySet<string>>(new Set());
	const all = useThread(threadId, (s) => activeAgents(s.subagents));
	const agents = useMemo(
		() =>
			all.filter(
				(x) =>
					!x.failed ||
					(x.updatedAt !== undefined &&
						x.updatedAt >= began &&
						!seen.has(`${x.row.key}:${x.updatedAt}`)),
			),
		[all, began, seen],
	);
	const desktop = useAgentDesktop(threadId) !== undefined && desktopFolded;
	const done = agents.length === 0 ? finished : null;
	return {
		status,
		shown:
			status === "waiting"
				? cardsFolded
				: status !== null || done !== null || agents.length > 0 || desktop,
		since,
		done,
		agents,
		desktop,
		markSeen: () =>
			setSeen(
				new Set(
					all.filter((x) => x.failed).map((x) => `${x.row.key}:${x.updatedAt}`),
				),
			),
	};
}

function Clock({ since }: { since: number }): ReactNode {
	const now = useSharedClock(1000);
	return (
		<span role="timer" aria-live="off" className="shrink-0 tabular-nums">
			{formatElapsed(Math.max(0, now - since))}
		</span>
	);
}

/** 只对眼前这次重试有效：没送到就算了，不能等重连后再补发，那时在重试的可能已是下一轮。 */
function giveUpRetry(threadId: string): void {
	realtime
		.cmd(threadId, { type: "abort_retry" }, undefined, true)
		.catch((e: unknown) => showToast({ text: describeError(e, i18n.t) }));
}

function Retrying({ retry }: { retry: RetryStatus }): ReactNode {
	const { t } = useTranslation();
	// 倒计时从收到这一帧算起
	const [start, setStart] = useState({ retry, at: Date.now() });
	if (start.retry !== retry) setStart({ retry, at: Date.now() });
	const now = useSharedClock(1000);
	const left = Math.ceil((start.at + retry.delayMs - now) / 1000);
	return (
		<span className="min-w-0 truncate" title={retry.errorMessage}>
			{left > 0
				? t("statusLine.retryIn", { s: left, n: retry.attempt })
				: t("statusLine.retrying", { n: retry.attempt })}
		</span>
	);
}

/** 等模型的时长和这一轮的用时差这么点就算同一个数 */
const SAME_MS = 5_000;

/** 正在做的事：agent 自己写的那句优先；模型半天没动静时写在等它。 */
function Doing({
	threadId,
	since,
}: {
	threadId: string;
	since: number | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const activity = useThread(threadId, (s) => s.thread?.activity ?? "");
	const waitSince = useThread(threadId, modelWaitSince);
	const now = useSharedClock(1000, waitSince !== null);
	const silent = waitSince === null ? 0 : elapsedSince(waitSince, now);
	const text = useSteady(activity);
	return (
		<span className="min-w-0 truncate" title={text || undefined}>
			{silent >= SILENT_AFTER
				? // 从开始就在等：和前面的用时是同一个数，不写两遍
					since !== undefined && now - since - silent < SAME_MS
					? t("statusLine.silentAll")
					: t("statusLine.silent", { d: formatElapsed(silent) })
				: text || t("dockPill.working")}
		</span>
	);
}

/** 在问什么：能取到题目就写题目，否则写卡片标题。 */
function questionOf(req: ExtensionUiRequest, t: TFunction): string {
	let ask: string | undefined;
	if ("questions" in req) ask = req.questions[0]?.question;
	else if (req.method === "form") {
		const doc =
			"html" in req
				? parseAskHtml(req.html)
				: resolveAskFormDoc(req.sections, {}, [], []);
		ask = doc ? askFormTitle(doc) : undefined;
	}
	return ask || requestHeading(req, t).head;
}

/** 在等的那一件：工具审批写成和卡头一样的话。 */
function Asked({
	threadId,
	req,
}: {
	threadId: string;
	req: ExtensionUiRequest;
}): ReactNode {
	const { t } = useTranslation();
	const approval = useToolApproval(threadId, req);
	const asker = useAsker(threadId, callIdOf(req));
	return useMemo(
		() =>
			approval ? approvalTitle(approval, t, asker?.name) : questionOf(req, t),
		[approval, req, t, asker?.name],
	);
}

function Waiting({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const reqs = useThread(threadId, dockPendingUi);
	const questions = useOwnerQuestions().filter((q) => q.threadId === threadId);
	const plan = useThread(threadId, (s) => s.planProposal !== null);
	const asking = useOrbOf(threadId)?.resize;
	const resize = asking?.state === "pending" ? asking : undefined;
	const high = reqs.find((r) => levelOf(r, parseToolApproval(r)) === "high");
	const req = high ?? reqs[0];
	const count =
		reqs.length + questions.length + (plan ? 1 : 0) + (resize ? 1 : 0);
	const since = useThread(threadId, (s) =>
		s.thread?.state === "awaiting_input" ? s.thread.stateChangedAt : undefined,
	);
	return (
		<>
			{since !== undefined && (
				<Clock since={Date.now() - elapsedSince(since, Date.now())} />
			)}
			{count > 1 && (
				<span className="shrink-0 font-medium text-accent-ink">
					{t("statusLine.waitingCount", { count })}
				</span>
			)}
			{/* 几件一起等时写高风险的那件 */}
			<span className="min-w-0 truncate text-fg">
				{plan && !high ? (
					t("dockPill.plan")
				) : req ? (
					<Asked threadId={threadId} req={req} />
				) : (
					(questions[0]?.question ??
					(resize
						? t("orbResize.title", { type: resize.toType })
						: t("statusLine.waiting")))
				)}
			</span>
		</>
	);
}

const TOOL =
	"inline-flex h-7 shrink-0 items-center gap-1 rounded-md px-2 font-medium transition-colors duration-150 hover:bg-hover hover:text-fg";

export function StatusLine({
	threadId,
	view,
	bodyRef,
	folded,
	lead,
	onLatest,
	onUnfold,
}: {
	threadId: string;
	view: StatusView;
	/** 各节所在的容器 */
	bodyRef: RefObject<HTMLElement | null>;
	/** 手机上往上翻：提示与排队收着，这里写有几条 */
	folded: boolean;
	/** 最前面再写一样东西（手机上换人查的进度）；有它就不画转圈 */
	lead?: ReactNode;
	onLatest: () => void;
	onUnfold: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { status, since, done, agents, desktop } = view;
	const retry = useThread(threadId, (s) => s.retry);
	const kept = useDockNotes(bodyRef);
	const notes = folded ? kept.count : 0;
	const [open, setOpen] = useState(false);
	const failed = agents.filter((x) => x.failed).length;
	const running = agents.length - failed;
	const listed = open && agents.length > 0;
	const toggle = () => {
		if (open) view.markSeen();
		setOpen((v) => !v);
	};
	const label =
		status === "stopping"
			? t("stopRun.stopping")
			: status === "waiting"
				? t("statusLine.waiting")
				: done
					? t("statusLine.done")
					: status === "working" || status === "retrying"
						? t("dockPill.working")
						: "";
	return (
		<div data-status-line="" data-status={status ?? (done ? "done" : "idle")}>
			{listed && (
				<ul className="flex max-h-36 flex-col overflow-y-auto overscroll-contain border-[var(--glass-line)] border-b px-1.5 py-1">
					{agents.map(({ row, failed: bad }) => {
						const state = subagentVisualState(row);
						return (
							<li key={row.key}>
								<button
									type="button"
									className="flex h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover"
									onClick={() => openSubagent(row)}
								>
									<AgentAvatar
										agent={row.agent}
										state={state}
										size={16}
										title={row.agent}
									/>
									<span
										className={`max-w-[40%] shrink-0 truncate font-medium ${bad ? "text-err" : "text-fg"}`}
									>
										{subagentName(row.id)}
									</span>
									<span className="min-w-0 flex-1 truncate">
										{bad ? (
											t("statusLine.agentFailed")
										) : row.progress?.activity ? (
											<SubagentNow activity={row.progress.activity} />
										) : (
											row.description
										)}
									</span>
									<span className="shrink-0 text-faint">
										<SubagentTime running={!bad} timing={row.timing} />
									</span>
								</button>
							</li>
						);
					})}
				</ul>
			)}
			{/* 连同分隔线与常用语那一行同高：开始和结束时输入框不动 */}
			<div className="flex h-[39px] items-center gap-1 pr-2 pl-4 text-muted text-xs">
				<span role="status" className="sr-only">
					{label}
				</span>
				<button
					type="button"
					className="flex h-full min-w-0 flex-1 items-center gap-2 text-left outline-offset-[-2px]"
					onClick={status === "waiting" ? onUnfold : onLatest}
				>
					{status !== null && status !== "waiting" && lead ? (
						lead
					) : status === "waiting" ? (
						<StatusDot tone="accent" />
					) : done ? (
						<Icon name="check" size={13} className="shrink-0 text-ok" />
					) : status === "background" || status === null ? null : (
						<Spinner size={11} />
					)}
					{status === "waiting" ? (
						<Waiting threadId={threadId} />
					) : done ? (
						<span className="min-w-0 truncate">
							{t("statusLine.doneIn", { d: formatElapsed(done.took) })}
						</span>
					) : status === "stopping" ? (
						<span>{t("stopRun.stopping")}</span>
					) : status === "retrying" && retry ? (
						<Retrying retry={retry} />
					) : status === "working" ? (
						<>
							{since !== undefined && <Clock since={since} />}
							<Doing threadId={threadId} since={since} />
						</>
					) : agents.length > 0 ? (
						<span className="min-w-0 truncate">{t("statusLine.answered")}</span>
					) : null}
				</button>
				{status === "waiting" && (
					<button
						type="button"
						className={`${TOOL} text-accent-ink`}
						onClick={onUnfold}
					>
						{t("statusLine.answer")}
					</button>
				)}
				{status === "retrying" && (
					<button
						type="button"
						className={TOOL}
						onClick={() => giveUpRetry(threadId)}
					>
						{t("statusLine.giveUp")}
					</button>
				)}
				{desktop && (
					<button
						type="button"
						data-testid="desktop-live"
						className={TOOL}
						onClick={() => uiStore.getState().openPanel("desktop")}
					>
						<Icon name="monitor" size={13} aria-hidden />
						{t("statusLine.desktop")}
					</button>
				)}
				{notes > 0 && (
					<button
						type="button"
						className={`${TOOL} ${kept.err ? "text-err" : "text-warn-ink"}`}
						onClick={onUnfold}
					>
						{t("dockPill.notes", { count: notes })}
					</button>
				)}
				{agents.length > 0 && (
					<button
						type="button"
						data-testid="status-agents"
						aria-expanded={listed}
						className={`${TOOL} ${failed > 0 ? "text-err hover:text-err" : ""}`}
						onClick={toggle}
					>
						{failed > 0
							? running > 0
								? t("statusLine.someFailed", { failed, running })
								: t("statusLine.failed", { count: failed })
							: t(
									status === "background"
										? "statusLine.background"
										: "statusLine.agents",
									{ count: running },
								)}
						<Icon
							name={listed ? "chevronDown" : "chevronUp"}
							size={12}
							aria-hidden
						/>
					</button>
				)}
			</div>
		</div>
	);
}
