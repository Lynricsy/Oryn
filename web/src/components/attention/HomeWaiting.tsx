/**
 * 手机首页的待处理：输入框下面最多列 {@link MAX} 件，等得最久的在前，出错的线程排在后面；没有就不占地方。
 *
 * - 只有 agent 的普通提问（`quickAnswer.ask`）能就地点选项回答，而且问题要能在这里看全。工具审批、确认、守门人与桌面请求
 *   只给「查看并决定」：点进去看清内容再批准。
 * - 列表一变（答完一件、别处答了、来了新的），按钮就可能换到手指下面：刚变过的 {@link SETTLE_MS} 内不接点击。
 * - 全部与筛选在收件箱，「逐个处理」打开快速作答。
 */
import {
	type MouseEvent,
	type ReactNode,
	useLayoutEffect,
	useMemo,
	useRef,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Thread } from "../../api/client";
import {
	type AttentionQuickAnswer,
	waitingAnswerOf,
} from "../../lib/attention";
import { useSharedClock } from "../../lib/clock";
import { isDesktopAsk } from "../../lib/desktop-ask";
import { formatRelative } from "../../lib/format";
import { gateTitleLine } from "../../lib/gate-card";
import {
	inboxStateOf,
	type WaitingEntry,
	waitingEntryHref,
} from "../../lib/inbox";
import { plainSnippet } from "../../lib/plain-snippet";
import { threadFailure } from "../../lib/thread-failure";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { useAskerName } from "../space/question-asker";
import { approvalLine } from "../thread/approval-title";
import { Icon } from "../ui/icons";
import { ErrorText } from "../ui/primitives";
import { QuickOptions, useQuickAnswer } from "./QuickAnswer";
import {
	cardId,
	openQuickAnswer,
	questionText,
	quickOf,
	titleOf,
} from "./QuickAnswerOverlay";
import { Waited } from "./Waited";
import { waitingActionKey, waitingObject } from "./WaitingCard";
import { useWaitingQueue } from "./waiting-queue";

const MAX = 3;
const SETTLE_MS = 450;
/** 就地回答时问题全文照显；再长就点进去看 */
const INLINE_CHARS = 120;
const INLINE_LINES = 3;

/** 能就地回答的提问；其余为 null。 */
export function homeAnswerOf(
	e: WaitingEntry,
): { id: string; quick: AttentionQuickAnswer } | null {
	if (isDesktopAsk(e.card ?? e.input)) return null;
	const q = quickOf(e);
	if (!q?.quick.ask || q.quick.markdown || q.quick.options.some((o) => o.role))
		return null;
	const { question } = q.quick;
	return question.length <= INLINE_CHARS &&
		question.split("\n").length <= INLINE_LINES
		? q
		: null;
}

const GO =
	"tap inline-flex h-8 items-center gap-1 self-start rounded-md border border-border bg-panel px-3 text-fg text-sm transition-colors duration-150 hover:bg-hover pointer-coarse:h-9";

export function HomeWaiting(): ReactNode {
	const { t } = useTranslation();
	const queue = useWaitingQueue();
	const threads = useIndex((s) => s.threads);
	const now = useSharedClock(60_000);
	// 看过的旧错误不再占首页，收件箱里仍在
	const failed = useMemo(
		() =>
			Object.values(threads)
				.filter((x) => x.unread && inboxStateOf(x, now) === "stopped")
				.sort((a, b) => b.stateChangedAt - a.stateChangedAt),
		[threads, now],
	);
	const waiting = queue.slice(0, MAX);
	const errors = failed.slice(0, MAX - waiting.length);
	const shown = [...waiting.map(cardId), ...errors.map((x) => x.id)].join("|");
	const changedAt = useRef(Number.NEGATIVE_INFINITY);
	const last = useRef(shown);
	useLayoutEffect(() => {
		if (last.current === shown) return;
		last.current = shown;
		changedAt.current = performance.now();
	}, [shown]);
	const you = queue.length;
	const total = you + failed.length;
	if (total === 0) return null;
	const settle = (e: MouseEvent) => {
		if (performance.now() - changedAt.current >= SETTLE_MS) return;
		e.preventDefault();
		e.stopPropagation();
	};
	return (
		<section
			data-home-waiting=""
			aria-label={t("inbox.sections.you")}
			onClickCapture={settle}
			className="mt-5 flex flex-col gap-2 pb-6"
		>
			<header className="flex items-center gap-2 px-1.5 text-sm">
				<h2 className="m-0 font-medium text-fg text-sm">
					{t(you > 0 ? "inbox.sections.you" : "attention.home.failed")}
				</h2>
				<span className="text-muted tabular-nums">
					{t("attention.home.count", { count: you > 0 ? you : failed.length })}
				</span>
				<span className="flex-1" />
				{queue.length > 0 && (
					<button
						type="button"
						aria-haspopup="dialog"
						onClick={openQuickAnswer}
						className="tap rounded-sm text-accent-ink"
					>
						{t("attention.home.each")}
					</button>
				)}
			</header>
			<ul className="m-0 flex list-none flex-col gap-2 p-0">
				{waiting.map((e) => (
					<Entry key={cardId(e)} entry={e} now={now} threads={threads} />
				))}
				{errors.map((x) => (
					<Failed key={x.id} thread={x} now={now} />
				))}
			</ul>
			{total > waiting.length + errors.length && (
				<Link
					to="/inbox"
					className="tap self-center rounded-sm px-2 py-1 text-accent-ink text-sm"
				>
					{t("attention.home.all")}
				</Link>
			)}
		</section>
	);
}

function Row({
	title,
	when,
	children,
}: {
	title: string;
	when: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<li className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-border bg-panel/70 px-3.5 py-3">
			<div className="flex min-w-0 items-baseline gap-2 text-xs">
				<span className="min-w-0 flex-1 truncate text-muted">{title}</span>
				<span className="shrink-0">{when}</span>
			</div>
			{children}
		</li>
	);
}

function Entry({
	entry,
	now,
	threads,
}: {
	entry: WaitingEntry;
	now: number;
	threads: Readonly<Record<string, Thread>>;
}): ReactNode {
	const { t } = useTranslation();
	const answer = homeAnswerOf(entry);
	const quick = quickOf(entry)?.quick;
	const { card } = entry;
	const botName = useBotName(card?.botId ?? "", card !== undefined);
	const asker = useAskerName(entry.question);
	const mode = card && waitingAnswerOf(card);
	const raw =
		// 确认卡按卡面写，和右侧栏同一句，不用帧里的英文标题与说明
		(card && mode?.kind === "confirm" && waitingObject(card, mode, t)) ||
		approvalLine(quick?.question, entry.input?.body, t) ||
		quick?.question ||
		entry.input?.body ||
		questionText(entry) ||
		entry.resize?.reason ||
		(card
			? [gateTitleLine(card.title, t) ?? card.title, card.summary]
					.filter(Boolean)
					.join("\n")
			: "");
	// 审批的命令逐字显示；提问去掉排版符号
	const text = quick?.markdown ? plainSnippet(raw).text : raw;
	return (
		<Row
			title={
				card
					? `${botName} · ${t(waitingActionKey(card))}`
					: entry.question
						? asker
						: titleOf(entry, t)
			}
			when={<Waited since={entry.since} now={now} />}
		>
			<p
				className={`m-0 whitespace-pre-wrap break-words text-fg text-sm leading-snug ${answer ? "" : "line-clamp-3"}`}
			>
				{text || t("attention.action.ask")}
			</p>
			{answer ? (
				<Options id={answer.id} quick={answer.quick} />
			) : (
				<Link to={waitingEntryHref(entry, threads)} className={GO}>
					{t("attention.home.review")}
					<Icon name="chevronRight" size={12} aria-hidden />
				</Link>
			)}
		</Row>
	);
}

function Options({
	id,
	quick,
}: {
	id: string;
	quick: AttentionQuickAnswer;
}): ReactNode {
	const { busy, error, pick } = useQuickAnswer(id);
	return (
		<>
			<QuickOptions quick={quick} busy={busy} pick={pick} />
			<ErrorText error={error} />
		</>
	);
}

function Failed({ thread, now }: { thread: Thread; now: number }): ReactNode {
	const { t } = useTranslation();
	return (
		<Row
			title={parseTitleCard(thread.title ?? "").text || t("thread.untitled")}
			when={
				<span className="text-faint tabular-nums">
					{formatRelative(thread.stateChangedAt, now)}
				</span>
			}
		>
			<p className="m-0 line-clamp-2 break-words text-err text-sm leading-snug">
				{threadFailure(t, thread) || t("inbox.sections.stopped")}
			</p>
			<Link to={`/t/${thread.id}`} className={GO}>
				{t("attention.handle")}
				<Icon name="chevronRight" size={12} aria-hidden />
			</Link>
		</Row>
	);
}
