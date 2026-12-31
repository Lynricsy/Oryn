/**
 * 「Bot 等你的」紧凑卡（M48）：收件箱的「Bot 等你的」节与 Bot 主线右栏共用，只靠 props 工作（不读收件箱页状态）。
 * 宽度从右栏的 288px 到收件箱 `max-w-3xl` 的一列都能放下。
 * - 卡面：Bot 头像 + 名字（`showBot`）+ 卡的动作、已等多久（`Waited`：越久越接近 warn 色）；标题与摘要。
 * - 作答区（`lib/attention.ts` 的 `waitingAnswerOf`）：帧原文是 confirm / select / 守门人卡时复用输入坞卡片的 body，
 *   作答走 `answerUi(threadId, response)`（WS `ui.response`，不要求已订阅该线程），送达之前卡留着、不能再点；
 *   只有一触作答时复用收件箱的一触作答；
 *   其余给「去处理」深链（对话 / 它的电脑 / 线程页）。
 * - 作答送达后卡先行离场（`WaitingList` 记在本地），不等 `attention.changed` 回来；服务端过一会儿仍列着（作答没生效）就重新显示。
 * - `WaitingList` 的进出沿用收件箱的写法（`useListPresence`：新到淡入、离开收起）。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import i18n from "../../i18n";
import { levelOf } from "../../lib/approval-level";
import {
	type AttentionWaiting,
	type WaitingAnswer,
	waitingAnswerOf,
	waitingHref,
	waitingKey,
} from "../../lib/attention";
import { parseConfirmCard } from "../../lib/confirm-card";
import { gateHeading, gateTitleLine } from "../../lib/gate-card";
import { useListPresence } from "../../lib/list-presence";
import { parseTitleCard } from "../../lib/title";
import { parseToolApproval } from "../../lib/tool-approval";
import type { ExtensionUiResponse } from "../../omp/types";
import { answerUi } from "../../state/actions";
import { useIndex } from "../../state/stores";
import { useBotName } from "../assistant/bot-name";
import { LevelBadge, OutsideContext } from "../thread/ApprovalFooter";
import { approvalTitle } from "../thread/approval-title";
import { useAsker } from "../thread/asker";
import { GateReviewBody } from "../thread/GateReviewCard";
import { ToolApprovalBody } from "../thread/ToolApprovalCard";
import {
	ConfirmBody,
	McpAuthorizationBody,
	mcpAuthorizationOf,
	requestHeading,
	SelectBody,
	TitleDetail,
} from "../thread/UiRequestCard";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { QuickAnswer } from "./QuickAnswer";
import { Waited } from "./Waited";

export interface WaitingCardProps {
	item: AttentionWaiting;
	/** 等待时长的基准（调用方的分钟钟，见 `pane-parts` 的 `useNow`） */
	now: number;
	/** 卡头显示 Bot 头像与名字（跨 Bot 列表要；单个 Bot 的右栏可关），默认显示 */
	showBot?: boolean;
	/** 作答已送达（或已在别处作答） */
	onAnswered?: () => void;
}

/** 卡头的动作文案键（右栏的一行里同样用作说明行）。 */
export function waitingActionKey(w: AttentionWaiting) {
	if (w.kind === "worker")
		return w.state === "error"
			? ("attention.action.worker_error" as const)
			: ("attention.action.worker" as const);
	return `attention.action.${w.kind}` as const;
}

/** 卡的标题：帧原文按输入坞同一套取首行（其余作正文）；worker 取线程标题的文字部分。 */
export function waitingHeading(
	item: AttentionWaiting,
	mode: WaitingAnswer,
	t: TFunction,
): { head: string; detail: string } {
	if (mode.kind === "confirm" || mode.kind === "select")
		return requestHeading(mode.req, t);
	if (mode.kind === "gate")
		return { head: gateHeading(mode.card, t), detail: "" };
	return {
		head:
			item.kind === "worker"
				? parseTitleCard(item.title).text || t("thread.untitled")
				: (gateTitleLine(item.title, t) ?? item.title),
		detail: "",
	};
}

/**
 * 一行里的对象标题（右栏「需要你」）：确认卡写要动的对象，不写「允许 Bot……？」；带卡面的按种类写（「新建定时「检查12-07」」），
 * 执行接口的直接写对象（「删除线程 · 旧的发布检查清单」）；其余同卡的标题。
 */
export function waitingObject(
	item: AttentionWaiting,
	mode: WaitingAnswer,
	t: TFunction,
): string {
	const card = mode.kind === "confirm" ? parseConfirmCard(mode.req) : null;
	// 执行接口的对象末尾常带目标 id（「…清单 (T-0193…)」）：一行里只留名字，id 在展开的卡里
	if (card?.kind === "api_call" && card.object)
		return card.object.replace(/\s*\([A-Za-z]{1,4}[-_][\w-]{6,}\)$/, "");
	const key = card && `assistant.card.kind.${card.kind}`;
	if (key && i18n.exists(key))
		return t(key as "assistant.card.kind.api_call", {
			object: card?.object ?? "",
		});
	return waitingHeading(item, mode, t).head;
}

export function WaitingCard({
	item,
	now,
	showBot = true,
	onAnswered,
}: WaitingCardProps): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[item.threadId]);
	const botName = useBotName(item.botId, showBot);
	const mode = useMemo(() => waitingAnswerOf(item), [item]);
	const href = waitingHref(item, thread);
	const [sending, setSending] = useState(false);
	const answer = async (response: ExtensionUiResponse) => {
		setSending(true);
		if (await answerUi(item.threadId, response)) onAnswered?.();
		setSending(false);
	};
	const approval = useMemo(
		() => (mode.kind === "select" ? parseToolApproval(mode.req) : null),
		[mode],
	);
	const asker = useAsker(item.threadId);
	const heading = approval
		? { head: approvalTitle(approval, t, asker?.name), detail: "" }
		: waitingHeading(item, mode, t);
	const level =
		"req" in mode
			? levelOf(mode.req, approval)
			: item.unclear && item.quickAnswer?.high
				? "high"
				: null;
	const mcp = mode.kind === "confirm" ? mcpAuthorizationOf(mode.req) : null;
	// confirm 的说明由 ConfirmBody 显示、守门人卡的动作与理由由 GateReviewBody 显示、一触作答带完整问题：不再重复摘要
	const summary =
		!approval && (mode.kind === "link" || mode.kind === "select")
			? item.summary
			: "";
	return (
		<OutsideContext value={href}>
			<article
				data-attention-card={waitingKey(item)}
				data-attention-kind={item.kind}
				aria-label={heading.head || t(waitingActionKey(item))}
				className="flex min-w-0 flex-col overflow-hidden rounded-lg border border-accent/35 bg-accent-soft/55 shadow-xs"
			>
				<header className="flex min-w-0 items-center gap-1.5 px-3.5 pt-3 text-xs">
					{showBot && (
						<>
							<AssistantAvatar botId={item.botId} size={18} shape="circle" />
							<span className="min-w-0 max-w-[45%] shrink-0 truncate font-medium text-fg">
								{botName}
							</span>
							<span aria-hidden className="text-faint">
								·
							</span>
						</>
					)}
					<span className="min-w-0 flex-1 truncate text-muted">
						{t(waitingActionKey(item))}
					</span>
					{level && (
						<LevelBadge level={level} command={approval?.kind === "command"} />
					)}
					<Waited
						since={item.createdAt}
						now={now}
						className="shrink-0 text-2xs"
					/>
				</header>
				{mode.kind !== "gate" && (
					<div className="flex min-w-0 flex-col gap-1 px-3.5 pt-1.5">
						<h3
							className={`m-0 break-words font-medium text-fg text-sm leading-snug ${mode.kind === "link" ? "line-clamp-2" : ""}`}
						>
							{heading.head}
						</h3>
						{summary && (
							<p className="m-0 line-clamp-3 whitespace-pre-wrap break-words text-muted text-xs leading-relaxed">
								{summary}
							</p>
						)}
					</div>
				)}
				{mode.kind === "gate" ? (
					// 守门人卡自己排正文（可滚）与选项（固定在底）：限高，长参数不把卡撑满一屏
					<div
						inert={sending}
						className={`mt-1.5 flex max-h-[28rem] min-h-0 flex-col ${sending ? "opacity-60" : ""}`}
					>
						<GateReviewBody
							req={mode.req}
							card={mode.card}
							answer={(value) =>
								answer({
									type: "extension_ui_response",
									id: mode.req.id,
									value,
								})
							}
						/>
					</div>
				) : mode.kind === "confirm" || mode.kind === "select" ? (
					<div
						inert={sending}
						// 确认卡给全文，可能很长：限高，正文自己滚，按钮留在底部
						className={`flex min-w-0 flex-col px-3.5 pt-2 pb-3 ${mode.kind === "confirm" ? "max-h-[28rem] min-h-0" : ""} ${sending ? "opacity-60" : ""}`}
					>
						{heading.detail && <TitleDetail text={heading.detail} />}
						{mode.kind === "select" && approval ? (
							<ToolApprovalBody
								id={mode.req.id}
								approval={approval}
								note={false}
								answer={(value) =>
									answer({
										type: "extension_ui_response",
										id: mode.req.id,
										value,
									})
								}
							/>
						) : mode.kind === "select" ? (
							<SelectBody req={mode.req} answer={answer} />
						) : mcp ? (
							<McpAuthorizationBody
								req={mode.req}
								mcpKey={mcp.mcpKey}
								serverUrl={mcp.serverUrl}
								answer={answer}
							/>
						) : (
							<ConfirmBody req={mode.req} answer={answer} />
						)}
					</div>
				) : mode.kind === "quick" ? (
					<QuickAnswer
						id={mode.notificationId}
						threadId={item.threadId}
						quick={mode.quick}
						href={href}
						className="px-3.5 pt-2 pb-3"
						onDone={onAnswered}
					/>
				) : (
					<div className="flex justify-end px-3.5 pt-1.5 pb-2.5">
						<Link
							to={href}
							data-attention-link=""
							className="group/go inline-flex items-center gap-0.5 rounded-md px-2 py-1 font-medium text-accent-ink text-xs transition-colors duration-150 hover:bg-accent-soft"
						>
							{t(
								item.kind === "desktop_ask"
									? "attention.openComputer"
									: "attention.handle",
							)}
							<Icon
								name="chevronRight"
								size={12}
								aria-hidden
								className="transition-transform duration-150 group-hover/go:translate-x-0.5"
							/>
						</Link>
					</div>
				)}
			</article>
		</OutsideContext>
	);
}

/** 本地「已作答」记录的有效期：服务端过了这么久仍列着这张卡（作答没生效）就重新显示。 */
const ANSWERED_HIDE_MS = 10_000;

/** 与服务端同序（挂出早的在前），离开的卡插回原位用。 */
function byCreated(a: AttentionWaiting, b: AttentionWaiting): number {
	return (
		a.createdAt - b.createdAt || waitingKey(a).localeCompare(waitingKey(b))
	);
}

export interface WaitingListProps {
	/** 要列的卡（调用方自己筛：收件箱与右栏都不列 worker，见 `botCards`） */
	items: readonly AttentionWaiting[];
	now: number;
	showBot?: boolean;
	className?: string;
}

/** 紧凑卡列表：作答后先行离场；进出动画同收件箱。 */
export function WaitingList({
	items,
	now,
	showBot = true,
	className = "",
}: WaitingListProps): ReactNode {
	const [answered, setAnswered] = useState<ReadonlyMap<string, number>>(
		() => new Map(),
	);
	// 服务端不再列出的卡清掉本地记录；过了有效期仍列着的重新显示
	useEffect(() => {
		setAnswered((m) => {
			if (m.size === 0) return m;
			const listed = new Set(items.map(waitingKey));
			const at = Date.now();
			const next = new Map(
				[...m].filter(([k, t]) => listed.has(k) && at - t < ANSWERED_HIDE_MS),
			);
			return next.size === m.size ? m : next;
		});
	}, [items]);
	const shown = useMemo(
		() => items.filter((w) => !answered.has(waitingKey(w))),
		[items, answered],
	);
	const { live, arrived } = useListPresence(shown, waitingKey, byCreated);
	return (
		<ul data-attention-list="" className={`flex flex-col gap-2.5 ${className}`}>
			{live.map((w) => {
				const k = waitingKey(w);
				return (
					<li
						key={k}
						className={
							w.leaving ? "inbox-leave" : arrived.has(k) ? "inbox-arrive" : ""
						}
						inert={w.leaving}
						aria-hidden={w.leaving}
					>
						<WaitingCard
							item={w}
							now={now}
							showBot={showBot}
							onAnswered={() =>
								setAnswered((m) => new Map(m).set(k, Date.now()))
							}
						/>
					</li>
				);
			})}
		</ul>
	);
}
