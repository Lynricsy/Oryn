/**
 * 手机首页的待处理：输入框下面最多列 {@link MAX} 件，等得最久的在前，出错的线程排在后面；没有就不占地方。
 *
 * - 卡和收件箱、快速作答里的是同一张（`AskCard`）。选一个就答的直接在这里答；要看内容再定的、几题连着问的只写是什么，
 *   点开弹窗从这一件答起。
 * - 全部与筛选在收件箱，「逐个处理」打开快速作答。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Thread } from "../../api/client";
import { useSharedClock } from "../../lib/clock";
import { formatRelative } from "../../lib/format";
import { cardId, inboxStateOf } from "../../lib/inbox";
import { threadFailure } from "../../lib/thread-failure";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { Icon } from "../ui/icons";
import { AskList, useAskItems } from "./AskList";
import { openQuickAnswer } from "./QuickAnswerOverlay";
import { useWaitingQueue } from "./waiting-queue";

const MAX = 3;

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
	const list = useAskItems(queue, MAX);
	const errors = failed.slice(0, Math.max(0, MAX - list.items.length));
	const you = queue.length;
	if (list.items.length === 0 && failed.length === 0) return null;
	return (
		<section
			data-home-waiting=""
			aria-label={t("inbox.sections.you")}
			className="mt-5 flex flex-col pb-6"
		>
			<header className="mb-2.5 flex items-center gap-2 px-1.5 text-sm">
				<h2 className="m-0 min-w-0 flex-1 font-medium text-fg text-sm tabular-nums">
					{list.items.length > 0
						? t("inbox.waiting", { count: you })
						: t("attention.home.failed")}
				</h2>
				{you > 1 && (
					<button
						type="button"
						aria-haspopup="dialog"
						onClick={() => openQuickAnswer()}
						className="tap rounded-sm text-accent-ink"
					>
						{t("attention.home.each")}
					</button>
				)}
			</header>
			<AskList
				list={list}
				now={now}
				where="home"
				onLater={(e) => openQuickAnswer(cardId(e))}
			/>
			{errors.length > 0 && (
				<ul className="m-0 flex list-none flex-col gap-2.5 p-0">
					{errors.map((x) => (
						<Failed key={x.id} thread={x} now={now} />
					))}
				</ul>
			)}
			{you + failed.length > list.items.length + errors.length && (
				<Link
					to="/inbox"
					className="tap mt-2 self-center rounded-sm px-2 py-1 text-accent-ink text-sm"
				>
					{t("attention.home.all")}
				</Link>
			)}
		</section>
	);
}

function Failed({ thread, now }: { thread: Thread; now: number }): ReactNode {
	const { t } = useTranslation();
	return (
		<li className="flex min-w-0 flex-col gap-1.5 rounded-lg border border-border bg-panel px-4 py-3">
			<div className="flex min-w-0 items-baseline gap-2 text-xs">
				<span className="min-w-0 flex-1 truncate text-muted">
					{parseTitleCard(thread.title ?? "").text || t("thread.untitled")}
				</span>
				<span className="shrink-0 text-faint tabular-nums">
					{formatRelative(thread.stateChangedAt, now)}
				</span>
			</div>
			<p className="m-0 line-clamp-2 break-words text-err text-sm leading-snug">
				{threadFailure(t, thread) || t("inbox.sections.stopped")}
			</p>
			<Link
				to={`/t/${thread.id}`}
				className="tap inline-flex h-8 items-center gap-1 self-start rounded-md border border-border bg-panel px-3 text-fg text-sm transition-colors duration-150 hover:bg-hover pointer-coarse:h-9"
			>
				{t("attention.handle")}
				<Icon name="chevronRight" size={12} aria-hidden />
			</Link>
		</li>
	);
}
