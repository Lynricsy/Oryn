/**
 * 主线的消息气泡（`bubble-rows.ts` 的行）：Bot 文字气泡与单媒体消息、卡片消息、时间分隔、出错行与「正在输入」。
 * 气泡流里不放头像；悬停一条 Bot 消息显出时刻与「⋯」菜单（触屏长按出同样的菜单）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { createAssistantConversation } from "../../api/space-queries";
import { dayStart } from "../../lib/attention";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import { formatDateTime } from "../../lib/format";
import { normalizeQuote } from "../../lib/quote";
import { patchComposerDraft } from "../../state/composer-drafts";
import { useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { dayLabel, timelineClock } from "../assistant/timeline";
import { Icon } from "../ui/icons";
import { describeError, Menu, type MenuItem } from "../ui/primitives";
import type { BubbleCard, BubbleFailed, BubbleSay } from "./bubble-rows";
import { useTranscriptContext } from "./context";
import { AssistantText, ToolCard, TypingDots } from "./MessageView";
import { MD_SIZE } from "./NoticeLine";
import { revealInProcess } from "./process-view";

/** 「⋯」按钮：悬停 / 聚焦时显现；触屏不画（长按出菜单）。 */
const MENU_TRIGGER =
	"inline-grid h-6 w-6 place-items-center rounded-md text-ghost opacity-0 transition-opacity duration-150 hover:bg-hover hover:text-fg group-focus-within/msg:opacity-100 group-hover/msg:opacity-100 pointer-coarse:hidden";

/** Bot 消息的菜单项（行内「⋯」与右键 / 长按共用）。 */
function useBubbleMenu(row: BubbleSay): MenuItem[] {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const ctx = useTranscriptContext();
	const botId = useIndex((s) => {
		const th = s.threads[ctx.threadId];
		return th ? threadBotId(th) : PRIMARY_BOT_ID;
	});
	const items: MenuItem[] = [
		{
			key: "copy",
			icon: "copy",
			label: t("common.copy"),
			onSelect: () => void copyWithToast(row.text),
		},
	];
	if (!ctx.readOnly)
		items.push(
			{
				key: "quote",
				icon: "quote",
				label: t("contextMenu.quoteMessage"),
				onSelect: () =>
					patchComposerDraft(ctx.threadId, {
						quote: { text: normalizeQuote(row.text) },
					}),
			},
			{
				key: "continue",
				icon: "chats",
				label: t("mainline.continue"),
				// 在主线所属的 Bot 下新建助手对话，把这条消息作为引用带进它的输入区，再跳过去
				onSelect: () =>
					void createAssistantConversation({ botId }).then(
						(th) => {
							patchComposerDraft(th.id, { quote: { text: row.text } });
							navigate(`/assistant/${th.id}`);
						},
						(e: unknown) =>
							showToast({ text: describeError(e, t), tone: "err" }),
					),
			},
			{
				key: "process",
				icon: "list",
				label: t("mainline.process.open"),
				onSelect: () =>
					void revealInProcess(ctx.threadId, {
						entryId: row.entryId ?? "",
						seq: row.seq,
					}),
			},
		);
	if (row.at !== undefined)
		items.push({
			key: "time",
			icon: "clock",
			label: formatDateTime(row.at),
			disabled: true,
		});
	return items;
}

/** Bot 的一条消息：文字气泡，或只有一个媒体 / 文件引用时不套气泡、放大显示。 */
export function BotBubble({ row }: { row: BubbleSay }): ReactNode {
	const { t, i18n } = useTranslation();
	const items = useBubbleMenu(row);
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: () => (row.live ? null : [{ key: "message", items }]),
	});
	// 图片语法没写完之前不露出半截标记
	const pendingMedia =
		row.streaming &&
		row.media === null &&
		row.text.trimStart().startsWith("![");
	return (
		<div className="group/msg relative flex w-full items-center gap-1.5">
			<div
				ref={ctxRef}
				data-testid="bot-bubble"
				data-bubble={row.media ?? "text"}
				data-ctx-touch=""
				data-quote-scope=""
				className={
					row.media
						? "bubble-media"
						: `bubble-bot ${MD_SIZE}${row.streaming ? " stream-caret" : ""}`
				}
			>
				{pendingMedia ? (
					<TypingDots />
				) : (
					<AssistantText
						text={row.text}
						streaming={row.streaming}
						entryId={row.snapshotOnly ? undefined : row.entryId}
						embedEntryId={row.snapshotOnly ? row.entryId : undefined}
						contentIndex={0}
						at={row.at}
					/>
				)}
			</div>
			{row.at !== undefined && (
				<span
					title={formatDateTime(row.at)}
					className="shrink-0 text-2xs text-faint tabular-nums opacity-0 transition-opacity duration-150 group-hover/msg:opacity-100"
				>
					{timelineClock(row.at, i18n.language)}
				</span>
			)}
			{!row.live && (
				<Menu
					align="left"
					side="top"
					items={items}
					trigger={(p) => (
						<button
							type="button"
							className={MENU_TRIGGER}
							aria-label={t("transcript.messageActions")}
							{...p}
						>
							<Icon name="more" size={14} />
						</button>
					)}
				/>
			)}
		</div>
	);
}

/** 卡片消息：视图或每日回顾（渲染器是内联的，自带卡片外观）。 */
export function CardMessage({ row }: { row: BubbleCard }): ReactNode {
	const b = row.block;
	return (
		<div data-testid="card-message" className="w-full min-w-0">
			<ToolCard
				toolCallId={typeof b.id === "string" ? b.id : ""}
				name={typeof b.name === "string" ? b.name : "tool"}
				args={b.arguments}
				streamingArgs={row.streaming}
			/>
		</div>
	);
}

/** 居中的时间分隔：今天只写时刻，其余带上日子。 */
export function TimeRow({ at }: { at: number }): ReactNode {
	const { i18n } = useTranslation();
	const lang = i18n.language;
	const day = dayStart(at);
	const today = dayStart(Date.now());
	return (
		// biome-ignore lint/a11y/useSemanticElements: 分隔线里要显示时间文字，<hr> 不能有内容
		<div
			role="separator"
			data-testid="time-row"
			className="flex justify-center font-medium text-2xs text-faint tracking-wide tabular-nums"
		>
			{day === today
				? timelineClock(at, lang)
				: `${dayLabel(day, today, lang)} ${timelineClock(at, lang)}`}
		</div>
	);
}

/** 回合以出错结束、没能回复。 */
export function FailedRow({ row }: { row: BubbleFailed }): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	return (
		<div className="flex justify-center">
			<span
				data-testid="failed-row"
				title={row.text || undefined}
				className="inline-flex items-center gap-1.5 rounded-full bg-inset px-2.5 py-1 text-err text-xs"
			>
				<Icon name="alert" size={12} aria-hidden />
				{t("mainline.failed")}
				{!ctx.readOnly && (
					<button
						type="button"
						className="ml-1 text-muted underline-offset-2 hover:text-fg hover:underline"
						onClick={() =>
							void revealInProcess(ctx.threadId, {
								entryId: row.entryId ?? "",
								seq: row.seq,
							})
						}
					>
						{t("mainline.process.open")}
					</button>
				)}
			</span>
		</div>
	);
}

/** 工作中、还没有正在长的消息：三点气泡。 */
export function TypingBubble(): ReactNode {
	return (
		<div data-testid="typing-bubble" className="bubble-bot typing-bubble">
			<TypingDots />
		</div>
	);
}
