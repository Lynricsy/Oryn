/**
 * 右栏的一行事项（M49）：两行以内——状态点、编号、标题；第二行是一句最新状态：等待中写在等什么，否则「N 天没动静」，
 * 否则链接摘要（「2 个线程在跑 · PR #41 CI 失败」）。完成标准等字段只在事项对话框里。整行点开事项对话框（`useWorkItemLink`）。
 * 巡视对这件事项的建议（「事项 #N 超过 3 天没动静」）不单独成卡：第二行行尾一个「建议」小钮，点开建议详情（开始 / 不要了）。
 * 派生的「在等你」是行尾一个强调色 chip（叠在整行链接之上，不嵌套）：点了在右栏里找 id 对得上的等你卡（确认卡按
 * `confirmationId`），找到就只滚最近的滚动区把它露出来并聚焦；找不到（派出的线程不成卡、卡在左边输入坞里、卡已答完）就退成深链——
 * 卡片按「等你的」聚合里的同一张卡的「去处理」地址，线程到线程页，都对不上时打开事项。
 */
import { type ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { WorkItem } from "../../api/workitem-queries";
import { type AttentionWaiting, waitingHref } from "../../lib/attention";
import { motionAllowed } from "../../lib/motion";
import { indexStore } from "../../state/stores";
import { StatusDot } from "../ui/data";
import { Icon } from "../ui/icons";
import { useOpenWorkItem, useWorkItemLink } from "./item-link";
import {
	type LinkSummaryPart,
	linkSummary,
	STATUS_TONE,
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
			8;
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

function SummaryText({ part }: { part: LinkSummaryPart }): ReactNode {
	const { t } = useTranslation();
	switch (part.kind) {
		case "threadsRunning":
			return <>{t("workItems.summary.running", { count: part.count })}</>;
		case "threadsFailed":
			return (
				<span className="text-err">
					{t("workItems.summary.failed", { count: part.count })}
				</span>
			);
		case "pr": {
			const name =
				part.number !== null ? `PR #${part.number}` : `PR ${part.ref}`;
			const text = t(`workItems.summary.pr.${part.state}`, { pr: name });
			return part.state === "ciFailed" ? (
				<span className="text-err">{text}</span>
			) : (
				<span title={part.ref}>{text}</span>
			);
		}
		case "morePrs":
			return <>+{part.count}</>;
	}
}

export function WorkItemRow({
	item,
	now,
	waiting,
	onSuggestion,
}: {
	item: WorkItem;
	/** 「没动静」的基准（调用方的分钟钟） */
	now: number;
	/** 这个 Bot 的等你项（「在等你」退成深链时找卡用） */
	waiting: readonly AttentionWaiting[];
	/** 有对这件事项的建议时：点行内「建议」打开它 */
	onSuggestion?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const link = useWorkItemLink(item.number);
	const open = useOpenWorkItem();
	const navigate = useNavigate();
	const rowRef = useRef<HTMLLIElement>(null);
	const parts = linkSummary(item);
	const stale = staleDays(item, now);
	const closed = item.status === "done" || item.status === "canceled";
	const note = item.status === "waiting" ? item.waitNote : "";
	const jump = () => {
		// 右栏范围内找卡：并排与窄屏标签都在 `[data-testid=bot-side]` 里
		const root =
			rowRef.current?.closest<HTMLElement>("[data-testid='bot-side']") ??
			document;
		for (const w of item.waitingOn)
			if (w.kind === "card" && revealCard(root, w.id)) return;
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
				className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-3 py-1.5 text-left transition-colors duration-150 hover:bg-hover"
			>
				<span className="grid h-5 w-5 shrink-0 place-items-center">
					<StatusDot
						tone={STATUS_TONE[item.status]}
						label={t(`workItems.status.${item.status}`)}
					/>
				</span>
				<span className="flex min-w-0 flex-1 flex-col">
					<span className="flex min-w-0 items-baseline gap-1.5">
						<span className="shrink-0 text-2xs text-faint tabular-nums">
							#{item.number}
						</span>
						<span
							className={`min-w-0 flex-1 truncate text-[13px] leading-5 ${closed ? "text-muted" : "text-fg"} ${item.status === "canceled" ? "line-through decoration-faint" : ""}`}
						>
							{item.title}
						</span>
						{item.needsYou && (
							// 给行尾的「在等你」chip 让出位置
							<span aria-hidden className="w-14 shrink-0" />
						)}
					</span>
					{note ? (
						<span
							data-work-item-summary=""
							className="truncate text-muted text-xs leading-4"
						>
							{t("workItems.waitingFor", { note })}
						</span>
					) : stale > 0 ? (
						<span
							data-work-item-summary=""
							className={`truncate text-warn-ink text-xs leading-4 ${onSuggestion ? "pr-14" : ""}`}
						>
							{t("workItems.stale", { count: stale })}
						</span>
					) : parts.length > 0 && !closed ? (
						<span
							data-work-item-summary=""
							className="flex min-w-0 items-center gap-x-1.5 overflow-hidden whitespace-nowrap text-faint text-xs leading-4"
						>
							{parts.map((p, i) => (
								<span
									key={p.kind === "pr" ? p.ref : p.kind}
									className="inline-flex items-center gap-1.5"
								>
									{i > 0 && (
										<span aria-hidden className="text-ghost">
											·
										</span>
									)}
									<SummaryText part={p} />
								</span>
							))}
						</span>
					) : null}
				</span>
			</Link>
			{onSuggestion && (
				<button
					type="button"
					data-work-item-suggestion=""
					title={t("workItems.suggestionHint")}
					className="absolute right-2 bottom-1.5 inline-flex h-5 items-center gap-1 rounded-full bg-warn/15 px-2 font-medium text-2xs text-warn-ink transition-colors duration-150 hover:bg-warn/25"
					onClick={onSuggestion}
				>
					<Icon name="lightbulb" size={11} aria-hidden />
					{t("workItems.suggestion")}
				</button>
			)}
			{item.needsYou && (
				<button
					type="button"
					data-work-item-needs-you=""
					className="absolute top-1.5 right-2 inline-flex h-5 items-center rounded-full bg-accent-soft px-2 font-medium text-2xs text-accent-ink transition-colors duration-150 hover:bg-accent/20"
					onClick={jump}
				>
					{t("workItems.needsYou")}
				</button>
			)}
		</li>
	);
}
