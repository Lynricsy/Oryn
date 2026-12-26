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
import { useOwnerQuestions } from "../../api/owner-question-queries";
import {
	askFormTitle,
	parseAskHtml,
	resolveAskFormDoc,
} from "../../lib/ask-form";
import { useSharedClock } from "../../lib/clock";
import { deriveDesktopControl } from "../../lib/desktop-ask";
import { elapsedSince } from "../../lib/server-clock";
import type { ExtensionUiRequest } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { useThread } from "../../state/stores";
import { subagentName } from "../../state/subagent-entries";
import { subagentVisualState } from "../../state/subagent-tree";
import { dockPendingUi, type RetryStatus } from "../../state/thread-reducer";
import { uiStore } from "../../state/ui";
import { formatElapsed } from "../../tool-render/util";
import { turnRun } from "../changes/turn-undo";
import { turnsOf } from "../changes/turns";
import { useDockNotes } from "../composer/DockPill";
import { AgentAvatar } from "../transcript/AgentAvatar";
import { SubagentNow, SubagentTime } from "../transcript/SubagentReadout";
import { StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import { Spinner } from "../ui/primitives";
import { openSubagent } from "./Dialogs";
import {
	type AgentRow,
	activeAgents,
	modelWaitSince,
	type RunStatus,
	SILENT_AFTER,
	useRunStatus,
} from "./run-status";
import { useOrbOf } from "./ThreadHeader";
import { titleOf } from "./UiRequestCard";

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

/** 最近一轮从哪一刻算起（服务端时间）、改了几个文件、是不是正常做完的。 */
function useLastTurn(threadId: string) {
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	return useMemo(() => {
		const turn = turnsOf(entries, leaf).findLast((x) => x.current);
		if (!turn) return null;
		const last = turn.messages.findLast((m) => m.role === "assistant");
		return {
			at: turn.at,
			ok: last?.stopReason === "stop",
			files: () => turnRun(turn, undefined).files.length,
		};
	}, [entries, leaf]);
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

/** 刚做完的那一轮用了多久；停够时间、又开始跑了就没有了。 */
function useJustDone(
	status: RunStatus | null,
	since: number | undefined,
	atBottom: boolean,
): { took: number } | null {
	const [done, setDone] = useState<{ took: number } | null>(null);
	const was = useRef<{ status: RunStatus | null; since: number | undefined }>({
		status: null,
		since: undefined,
	});
	useEffect(() => {
		const prev = was.current;
		if (status) setDone(null);
		else if (prev.status === "working" || prev.status === "background")
			setDone(
				prev.since === undefined ? null : { took: Date.now() - prev.since },
			);
		was.current = { status, since: since ?? prev.since };
	}, [status, since]);
	const visible = useVisible();
	useEffect(() => {
		if (!done || !atBottom || !visible) return;
		const id = setTimeout(() => setDone(null), DONE_MS);
		return () => clearTimeout(id);
	}, [done, atBottom, visible]);
	return done;
}

export interface StatusView {
	status: RunStatus | null;
	/** 这一行要不要出现 */
	shown: boolean;
	/** 从什么时候开始的（本机时间） */
	since: number | undefined;
	done: { took: number; files: number } | null;
	agents: readonly AgentRow[];
	desktop: boolean;
	/** 看过的失败不再标红 */
	markSeen: () => void;
}

/** 状态行的内容。放在外面算：常用语要不要让位、输入框要知道。 */
export function useStatusView(
	threadId: string,
	{
		atBottom,
		cardsFolded,
		desktopShown,
	}: {
		atBottom: boolean;
		/** 等着回答的卡片正收着：由这一行写在等什么 */
		cardsFolded: boolean;
		desktopShown: boolean;
	},
): StatusView {
	const status = useRunStatus(threadId);
	const turn = useLastTurn(threadId);
	const workingAt = useThread(threadId, (s) =>
		s.thread?.state === "working" ? s.thread.stateChangedAt : undefined,
	);
	const began = useThread(threadId, (s) => s.turn.since);
	// 看着它开始的，从那一刻算；打开页面时已经在跑的看记录：中途插话会另起一轮、答完提问状态会重记，取早的那个
	const watched = useThread(
		threadId,
		(s) => !!s.turn.current && s.turn.prior !== undefined,
	);
	const starts = [turn?.at || undefined, workingAt]
		.filter((x) => x !== undefined)
		.map((at) => Date.now() - elapsedSince(at, Date.now()));
	const since = watched
		? began
		: starts.length > 0
			? Math.min(...starts)
			: undefined;
	const took = useJustDone(status, since, atBottom);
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
	const orb = useOrbOf(threadId);
	const desktop =
		!desktopShown &&
		orb?.desktop?.displayReady === true &&
		deriveDesktopControl(orb.desktop.control).agentUsing === true;
	const done =
		took && turn?.ok && agents.length === 0
			? { took: took.took, files: turn.files() }
			: null;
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
	return ask || (titleOf(req, t).split("\n")[0] ?? "");
}

function Waiting({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const req = useThread(threadId, (s) => dockPendingUi(s)[0]);
	const asked = useOwnerQuestions().find((q) => q.threadId === threadId);
	const question = useMemo(() => req && questionOf(req, t), [req, t]);
	const plan = useThread(threadId, (s) => s.planProposal !== null);
	const since = useThread(threadId, (s) =>
		s.thread?.state === "awaiting_input" ? s.thread.stateChangedAt : undefined,
	);
	return (
		<>
			{since !== undefined && (
				<Clock since={Date.now() - elapsedSince(since, Date.now())} />
			)}
			<span className="min-w-0 truncate text-fg">
				{plan
					? t("dockPill.plan")
					: req
						? question
						: (asked?.question ?? t("statusLine.waiting"))}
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
	onLatest,
	onUnfold,
}: {
	threadId: string;
	view: StatusView;
	/** 各节所在的容器 */
	bodyRef: RefObject<HTMLElement | null>;
	/** 手机上往上翻：提示与排队收着，这里写有几条 */
	folded: boolean;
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
					{status === "waiting" ? (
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
							{done.files > 0 && t("statusLine.changed", { count: done.files })}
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
						onClick={() =>
							void realtime
								.cmd(threadId, { type: "abort_retry" })
								.catch(() => {})
						}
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
