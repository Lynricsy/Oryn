/**
 * 右栏的一行事项（M49）：两行以内——状态图标块、编号、标题；第二行是一句最新状态（次要色）：等待中写在等什么，否则
 * 「N 天没动静」，否则链接摘要（「2 个线程在跑 · PR #41 CI 失败」）。状态只靠图标块表达（见 `rowTile`），不用彩色文字。
 * 完成标准等字段只在事项对话框里。整行点开事项对话框（`useWorkItemLink`）。
 * 巡视对这件事项的建议（「事项 #N 超过 3 天没动静」）不单独成卡：行尾一个低调的灯泡图标按钮，点开建议详情（开始 / 不要了）。
 * 派生的「在等你」是图标块上强调色的手，它本身是按钮（叠在整行链接之上，不嵌套）：点了在右栏里找 id 对得上的等你卡（确认卡按
 * `confirmationId`），找到就只滚最近的滚动区把它露出来并聚焦；找不到（派出的线程不成卡、卡在左边输入坞里、卡已答完）就退成深链——
 * 卡片按「等你的」聚合里的同一张卡的「去处理」地址，线程到线程页，都对不上时打开事项。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { WorkItem } from "../../api/workitem-queries";
import { type AttentionWaiting, waitingHref } from "../../lib/attention";
import { motionAllowed } from "../../lib/motion";
import { indexStore } from "../../state/stores";
import {
	IconTile,
	SIDE_ROW,
	SideText,
	type TileTone,
} from "../assistant/side-parts";
import { Icon, type IconName } from "../ui/icons";
import { useOpenWorkItem, useWorkItemLink } from "./item-link";
import { type LinkSummaryPart, linkSummary, staleDays } from "./work-item-view";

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

/** 行首图标块：在等你 → 手（强调色）；出错 → 警示；没动静 → 倒计时钟；在等别的 → 沙漏；在做 → 播放；其余淡色。 */
function rowTile(
	item: WorkItem,
	parts: readonly LinkSummaryPart[],
	stale: number,
): { icon: IconName; tone: TileTone } {
	if (item.needsYou) return { icon: "hand", tone: "accent" };
	switch (item.status) {
		case "done":
			return { icon: "checkCircle", tone: "faint" };
		case "canceled":
			return { icon: "minusCircle", tone: "faint" };
		case "planned":
			return { icon: "circleDashed", tone: "neutral" };
	}
	if (
		parts.some(
			(p) =>
				p.kind === "threadsFailed" ||
				(p.kind === "pr" && p.state === "ciFailed"),
		)
	)
		return { icon: "alert", tone: "err" };
	if (stale > 0) return { icon: "clockCountdown", tone: "warn" };
	return item.status === "waiting"
		? { icon: "hourglass", tone: "neutral" }
		: { icon: "playCircle", tone: "neutral" };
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
	const tile = rowTile(item, parts, stale);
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
			<Link {...link} className={`${SIDE_ROW} ${onSuggestion ? "pr-10" : ""}`}>
				<IconTile icon={tile.icon} tone={tile.tone} />
				<span className="sr-only">{t(`workItems.status.${item.status}`)}</span>
				<SideText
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
					sub={sub ? <span data-work-item-summary="">{sub}</span> : undefined}
				/>
			</Link>
			{item.needsYou && (
				// 叠在图标块上：强调色的手就是「在等你」，点它找到那张卡
				<button
					type="button"
					data-work-item-needs-you=""
					aria-label={t("workItems.needsYou")}
					title={t("workItems.needsYouHint")}
					className="absolute top-1/2 left-2 h-7 w-7 -translate-y-1/2 rounded-xs transition-shadow duration-150 hover:ring-2 hover:ring-accent/40"
					onClick={jump}
				/>
			)}
			{onSuggestion && (
				<button
					type="button"
					data-work-item-suggestion=""
					aria-label={t("workItems.suggestion")}
					title={t("workItems.suggestionHint")}
					className="absolute top-1/2 right-1.5 grid h-7 w-7 -translate-y-1/2 place-items-center rounded-xs text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
					onClick={onSuggestion}
				>
					<Icon name="lightbulb" size={16} aria-hidden />
				</button>
			)}
		</li>
	);
}
