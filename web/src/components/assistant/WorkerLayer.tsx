/**
 * 右侧栏里看和处理一条派出的线程，不离开当前对话：谁在做、做到哪了、等主人时的提问卡（`WorkerAsk`）、最近回复、
 * 改过的文件、最近几步，底部追加指示。
 *
 * - 只订阅、不 focus：在这里看不算已读，左边的对话照旧。
 * - 停止、发消息与线程页是同一套动作：运行中默认插话（steer），没在跑就开始新的一轮；停止或出错后发一条就能继续。
 * - 流式增量不进来：正文与步骤只按已落地的条目和运行中的工具算。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate } from "react-router";
import type { Thread } from "../../api/client";
import { useWorkItems, type WorkItem } from "../../api/workitem-queries";
import { threadBotId, threadPath, useWorkThreadPath } from "../../lib/bots";
import { useSharedClock } from "../../lib/clock";
import { formatRelative, formatUptime } from "../../lib/format";
import { elapsedSince } from "../../lib/server-clock";
import { parseTitleCard } from "../../lib/title";
import { stopRun, useAutoContinuing, useStopping } from "../../state/stop-run";
import {
	useConnection,
	useIndex,
	useThread,
	useThreadGone,
} from "../../state/stores";
import { dockPendingUi } from "../../state/thread-reducer";
import { buildTranscriptHistory } from "../../state/transcript";
import { CardGlyph } from "../layout/pane-parts";
import {
	RAIL_BTN,
	RailEmpty,
	RailRow,
	RailTile,
	railStateOf,
} from "../rail/parts";
import { RailLayer } from "../rail/RailLayer";
import { lastReply } from "../rail/steps";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { usePendingResizeCount } from "../thread/OrbResize";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon, type IconName } from "../ui/icons";
import { Spinner } from "../ui/primitives";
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
import {
	WorkerAppend,
	WorkerFiles,
	WorkerReply,
	WorkerSteps,
} from "./worker-parts";
import "../../tool-render/tool-render.css";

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
				<WorkerAppend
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
					<WorkerReply text={last.text} />
					<WorkerFiles threadId={threadId} title={workerTitle(thread, t)} />
					<WorkerSteps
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

// ---------------------------------------------------------------- 改过的文件
