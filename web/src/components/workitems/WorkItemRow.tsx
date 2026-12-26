/**
 * 右栏的一行事项（M49）：事项的图标（右下角标状态，没设图标时用状态图标）、编号、标题；第二行是一句最新状态（次要色）：等待中写在等什么，否则
 * 「N 天没动静」，否则链接摘要（「2 个线程在跑 · PR #41 CI 失败」）。状态只靠图标块表达（见 `rowTile`），不用彩色文字。
 * 完成标准等字段只在事项对话框里。整行点开事项对话框（`useWorkItemLink`）。
 * 巡视对这件事项的建议（「事项 #N 超过 3 天没动静」）不单独成卡：行尾一个低调的灯泡图标按钮，点开建议详情（开始 / 不要了）。
 * 派生的「在等你」是图标块上强调色的手，它本身是按钮（叠在整行链接之上，不嵌套）：点了在右栏里找 id 对得上的等你卡（确认卡按
 * `confirmationId`），找到就只滚最近的滚动区把它露出来并聚焦；找不到（派出的线程不成卡、卡在左边输入坞里、卡已答完）就退成深链——
 * 卡片按「等你的」聚合里的同一张卡的「去处理」地址，线程到线程页，都对不上时打开事项。
 */
import type { TFunction } from "i18next";
import { type MouseEvent, type ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { Thread } from "../../api/client";
import type { WorkItem } from "../../api/workitem-queries";
import { type AttentionWaiting, waitingHref } from "../../lib/attention";
import { motionAllowed } from "../../lib/motion";
import { indexStore } from "../../state/stores";
import { WorkerLine, workerTone } from "../assistant/WorkerRow";
import { CardGlyph } from "../layout/pane-parts";
import { RAIL_ROW, RailRowText, RailTile, railStateOf } from "../rail/parts";
import { IconButton } from "../ui/primitives";
import { useOpenWorkItem, useWorkItemLink } from "./item-link";
import {
	itemStatusTile,
	type LinkSummaryPart,
	linkSummary,
	staleDays,
} from "./work-item-view";

/** 最近的纵向滚动祖先；没有时为 null。 */
function scrollParent(el: HTMLElement): HTMLElement | null {
	for (let p = el.parentElement; p; p = p.parentElement) {
		const oy = getComputedStyle(p).overflowY;
		if ((oy === "auto" || oy === "scroll") && p.scrollHeight > p.clientHeight)
			return p;
	}
	return null;
}

/**
 * 在 `root` 里找到这张等你卡就滚进视野并聚焦，返回是否找到。只滚最近的滚动区（守则：不用 `scrollIntoView`）。
 */
function revealCard(root: ParentNode, cardId: string): boolean {
	const card = root.querySelector<HTMLElement>(
		`[data-attention-card$=":${CSS.escape(cardId)}"]`,
	);
	if (!card) return false;
	const scroller = scrollParent(card);
	if (scroller) {
		const top =
			scroller.scrollTop +
			card.getBoundingClientRect().top -
			scroller.getBoundingClientRect().top -
			(Number.parseFloat(getComputedStyle(card).scrollMarginTop) || 8);
		scroller.scrollTo({
			top: Math.max(0, top),
			behavior: motionAllowed() ? "smooth" : "instant",
		});
	}
	if (!card.hasAttribute("tabindex")) card.tabIndex = -1;
	card.focus({ preventScroll: true });
	return true;
}

/** 「在等你」的深链：卡片取聚合里同一张卡的去处理地址，线程到线程页；都对不上时为 null。 */
function waitingLink(
	item: WorkItem,
	waiting: readonly AttentionWaiting[],
): string | null {
	for (const w of item.waitingOn) {
		if (w.kind === "thread") return `/t/${w.id}`;
		const card = waiting.find((x) => x.confirmationId === w.id);
		if (card)
			return waitingHref(card, indexStore.getState().threads[card.threadId]);
	}
	return null;
}

/** 链接摘要的一段，写成一句话（颜色只在图标上）。 */
function summaryPart(part: LinkSummaryPart, t: TFunction): string {
	switch (part.kind) {
		case "threadsRunning":
			return t("workItems.summary.running", { count: part.count });
		case "threadsFailed":
			return t("workItems.summary.failed", { count: part.count });
		case "pr":
			return t(`workItems.summary.pr.${part.state}`, {
				pr: part.number !== null ? `PR #${part.number}` : `PR ${part.ref}`,
			});
		case "morePrs":
			return `+${part.count}`;
	}
}

export function WorkItemRow({
	item,
	now,
	waiting,
	onSuggestion,
	onBeforeReveal,
	worker,
	onOpenThread,
}: {
	item: WorkItem;
	/** 「没动静」的基准（调用方的分钟钟） */
	now: number;
	/** 这个 Bot 的等你项（「在等你」退成深链时找卡用） */
	waiting: readonly AttentionWaiting[];
	/** 有对这件事项的建议时：点行内「建议」打开它 */
	onSuggestion?: () => void;
	/** 找卡之前先让收着的卡露出来 */
	onBeforeReveal?: () => void;
	/** 正在为它干活的线程（恰好一条时）：第二行写谁在做什么，点行打开它 */
	worker?: Thread;
	/** 在侧栏里打开一条线程；不给时去线程页 */
	onOpenThread?: (threadId: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const link = useWorkItemLink(item.number);
	const open = useOpenWorkItem();
	const navigate = useNavigate();
	const rowRef = useRef<HTMLLIElement>(null);
	const parts = linkSummary(item);
	const stale = staleDays(item, now);
	const closed = item.status === "done" || item.status === "canceled";
	const tile = itemStatusTile(item, parts, stale);
	const sub =
		item.status === "waiting" && item.waitNote
			? t("workItems.waitingFor", { note: item.waitNote })
			: stale > 0
				? t("workItems.stale", { count: stale })
				: !closed && parts.length > 0
					? parts.map((p) => summaryPart(p, t)).join(" · ")
					: "";
	const jump = () => {
		// 右栏范围内找卡：并排与窄屏标签都在 `[data-testid=bot-side]` 里
		onBeforeReveal?.();
		const root =
			rowRef.current?.closest<HTMLElement>("[data-testid='bot-side']") ??
			document;
		for (const w of item.waitingOn)
			if (w.kind === "card" && revealCard(root, w.id)) return;
		const thread = item.waitingOn.find((w) => w.kind === "thread");
		if (thread && onOpenThread) {
			onOpenThread(thread.id);
			return;
		}
		const href = waitingLink(item, waiting);
		if (href) navigate(href);
		else open(item.number);
	};
	return (
		<li
			ref={rowRef}
			className="relative"
			data-work-item={item.number}
			data-status={item.status}
		>
			<Link
				{...link}
				className={`${RAIL_ROW} hover:bg-hover ${onSuggestion ? "pr-10" : ""}`}
				{...(worker && onOpenThread
					? {
							onClick: (e: MouseEvent) => {
								if (e.metaKey || e.ctrlKey || e.shiftKey) return;
								e.preventDefault();
								onOpenThread(worker.id);
							},
						}
					: {})}
			>
				<RailTile
					{...(item.icon
						? { children: <CardGlyph icon={item.icon} bare /> }
						: { icon: tile.icon })}
					tone={item.icon && !item.needsYou ? "neutral" : tile.tone}
					{...(item.needsYou
						? { state: "wait" as const }
						: worker
							? { state: railStateOf(worker.state) }
							: closed
								? { state: "done" as const }
								: tile.tone === "err"
									? { state: "err" as const }
									: {})}
				/>
				<span className="sr-only">{t(`workItems.status.${item.status}`)}</span>
				<RailRowText
					title={
						<>
							<span className="mr-1.5 font-normal text-faint tabular-nums">
								#{item.number}
							</span>
							<span
								className={
									item.status === "canceled"
										? "text-muted line-through decoration-faint"
										: closed
											? "text-muted"
											: undefined
								}
							>
								{item.title}
							</span>
						</>
					}
					sub={
						worker ? (
							<WorkerLine thread={worker} face />
						) : sub ? (
							<span data-work-item-summary="" className="truncate">
								{sub}
							</span>
						) : undefined
					}
					extra={
						worker && sub ? (
							<span data-work-item-summary="" className="truncate">
								{sub}
							</span>
						) : undefined
					}
					{...(worker ? { tone: workerTone(worker) } : {})}
				/>
			</Link>
			{item.needsYou && (
				// 叠在图标块上：强调色的手就是「在等你」，点它找到那张卡
				<button
					type="button"
					data-work-item-needs-you=""
					aria-label={t("workItems.needsYou")}
					title={t("workItems.needsYouHint")}
					className="absolute top-1/2 left-2 h-8 w-8 -translate-y-1/2 rounded-xs transition-shadow duration-150 hover:ring-2 hover:ring-accent/40"
					onClick={jump}
				/>
			)}
			{onSuggestion && (
				<IconButton
					icon="lightbulb"
					box="sm"
					data-work-item-suggestion=""
					label={t("workItems.suggestion")}
					title={t("workItems.suggestionHint")}
					className="absolute top-1/2 right-1.5 -translate-y-1/2"
					onClick={onSuggestion}
				/>
			)}
		</li>
	);
}
