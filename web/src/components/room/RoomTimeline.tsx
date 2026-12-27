/**
 * 房间时间线（M46）：多作者的轻量列表，不复用单线程的 `Transcript`（那是一个 agent 的转录，见 ui-redesign「功能落位」）。
 * - 气泡用 Bot 主线那一套（`.bubble-bot` / `.bubble-owner`，index.css）：Bot 在左，换作者时画头像与名字；主人在右。
 *   同一个人连着说的归成一串，头像只画一次。Bot 的正文走 Markdown，`@名字` 渲染成芯片；系统行居中弱化。
 * - 不套气泡的：卡片帖（只读摘要 `RoomCard`）与只有一个媒体或文件的帖。
 * - 回复某帖的，引文写在气泡里最上面，点它滚到被回复的那一行（只滚本滚动区）。
 * - 末尾给每个在忙的成员画头像、名字与三点气泡；它刚说过话就接在那一串后面。
 * - 贴底跟随：在底部时新内容到达就跟上（逐帧指数逼近，减少动效时直接到位）；用户滚轮 / 触摸 / 键盘往上翻才退出跟随，
 *   离底时出现「回到底部」小圆钮（输入坞上方 8px）。拉到顶附近取更早一页，并保持阅读位置。
 * - 新到达的行（挂载之后才出现的）播放入场动效，历史与加载更早的不播。
 * - 悬停 / 聚焦行时出现「回复」钮；触屏点一下行即可露出（行可聚焦，`group-focus-within`）。
 */
import {
	type ReactNode,
	type Ref,
	useCallback,
	useEffect,
	useImperativeHandle,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Room, RoomMessage } from "../../api/room-queries";
import { formatShortDateTime } from "../../lib/format";
import { motionAllowed } from "../../lib/motion";
import type { MarkdownMentions } from "../markdown/Markdown";
import { Markdown } from "../markdown/Markdown";
import { TypingBubble } from "../transcript/BubbleMessage";
import { BubbleModeContext } from "../transcript/context";
import { UserBubble } from "../transcript/MessageView";
import { MD_SIZE } from "../transcript/NoticeLine";
import { UserText } from "../transcript/UserText";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { IconButton, Spinner } from "../ui/primitives";
import { RoomCard } from "./RoomCard";
import { useRoomEmbeds } from "./room-embeds";
import { mentionName, snippet, timelineRows } from "./room-model";

/** 离底多少像素以内算「在底部」。 */
const AT_BOTTOM_PX = 24;
/** 离顶多少像素以内自动取更早一页。 */
const LOAD_OLDER_PX = 240;
/** 用户滚动意图的有效期（毫秒）：期间离开底部才退出跟随。 */
const INTENT_MS = 600;
/** 跟随的时间常数（同转录）。 */
const FOLLOW_TAU = 90;

/** Bot 的一行：左边一列放头像（同一串里只画一次），右边是名字与正文。 */
function BotRow({
	botId,
	name,
	at,
	head,
	className,
	children,
}: {
	botId: string;
	name: string;
	at?: number;
	head: boolean;
	className?: string | undefined;
	children: ReactNode;
}): ReactNode {
	return (
		<div className={`flex w-full gap-2 ${className ?? ""}`}>
			<span className="w-7 shrink-0">
				{head && <AssistantAvatar botId={botId} size={28} />}
			</span>
			<div className="flex min-w-0 flex-1 flex-col items-start gap-1">
				{head && (
					<div className="flex h-5 min-w-0 max-w-full items-center gap-2 pl-1">
						<span
							data-testid="room-author"
							className="min-w-0 truncate font-medium text-muted text-xs"
						>
							{name}
						</span>
						{at !== undefined && (
							<span className="shrink-0 text-2xs text-faint tabular-nums">
								{formatShortDateTime(at)}
							</span>
						)}
					</div>
				)}
				{children}
			</div>
		</div>
	);
}

/** 回复引文：被回复的那一行的作者与摘要；点它滚到那一行。 */
function ReplyQuote({
	author,
	text,
	onJump,
}: {
	author: string;
	text: string;
	onJump?: () => void;
}): ReactNode {
	const body = (
		<>
			<Icon name="reply" size={12} aria-hidden className="shrink-0" />
			<span className="shrink-0 font-medium">{author}</span>
			<span className="min-w-0 truncate">{text}</span>
		</>
	);
	const cls =
		"mb-1 flex max-w-full items-center gap-1.5 border-border-strong border-l-2 pl-2 text-muted text-xs leading-5";
	return onJump ? (
		<button
			type="button"
			data-testid="room-reply-quote"
			className={`${cls} text-left hover:text-fg`}
			onClick={onJump}
		>
			{body}
		</button>
	) : (
		<div data-testid="room-reply-quote" className={cls}>
			{body}
		</div>
	);
}

export interface RoomTimelineHandle {
	/** 滚到已加载的某一行 */
	jumpTo(seq: number): void;
}

export function RoomTimeline({
	handle,
	intentKey,
	room,
	messages,
	hasOlder,
	loadingOlder,
	fetchOlder,
	nameOf,
	insetTop,
	insetBottom,
	dockH,
	onReply,
	onRead,
	covered = false,
}: {
	handle?: Ref<RoomTimelineHandle>;
	intentKey?: string;
	room: Room;
	messages: readonly RoomMessage[];
	hasOlder: boolean;
	loadingOlder: boolean;
	fetchOlder: () => unknown;
	nameOf: (botId: string) => string;
	/** 顶部留白（页头纱的高度） */
	insetTop: number;
	/** 底部留白（输入坞高度 + 16px） */
	insetBottom: number;
	/** 输入坞高度：「回到底部」悬在它上方 8px */
	dockH: number;
	/** 点了某一行的「回复」；归档的房间不给 */
	onReply?: (msg: RoomMessage) => void;
	/** 停在底部时读到的最新一行 */
	onRead: (seq: number) => void;
	/** 被整屏的侧栏盖住：没看到的不算读过 */
	covered?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const scrollRef = useRef<HTMLDivElement>(null);
	const contentRef = useRef<HTMLDivElement>(null);
	const stick = useRef(true);
	const intentUntil = useRef(0);
	const glide = useRef(0);
	const [atBottom, setAtBottom] = useState(true);
	const rows = useMemo(() => timelineRows(messages), [messages]);
	const bySeq = useMemo(
		() => new Map(messages.map((m) => [m.seq, m])),
		[messages],
	);
	const newest = messages[messages.length - 1]?.seq ?? 0;
	const oldest = messages[0]?.seq;
	// 挂载时已有的最新行：之后到达的才播放入场动效
	const enterAfter = useRef<number | null>(null);
	if (enterAfter.current === null && messages.length > 0)
		enterAfter.current = newest;
	// 刚说过话又在想的排最前：接在它自己那一串后面
	const last = messages.at(-1);
	const speaking = last?.authorKind === "bot" ? last.botId : undefined;
	const working = room.members
		.filter((m) => m.working && m.active)
		.sort(
			(a, b) => Number(b.botId === speaking) - Number(a.botId === speaking),
		);

	const authorName = useCallback(
		(m: RoomMessage) =>
			m.authorKind === "owner"
				? t("rooms.owner")
				: m.authorKind === "system"
					? t("rooms.system")
					: nameOf(m.botId ?? ""),
		[nameOf, t],
	);
	// 按稳定名字签名缓存 mentions：成员 working 状态变化不再新建 mentions 对象，避免击穿整条房间历史所有 <Markdown> 的 memo
	const mentionNamesKey = room.members
		.map((m) => `@${mentionName(nameOf(m.botId))}`)
		.join("\0");
	const mentions = useMemo<MarkdownMentions>(() => {
		const names = [
			...(mentionNamesKey ? mentionNamesKey.split("\0") : []),
			"@所有人",
			"@everyone",
			"@all",
		];
		return {
			names,
			render: (name) => (
				<span
					data-testid="room-mention"
					// 芯片整体不折行：窄屏下不在名字中间断开
					className="whitespace-nowrap rounded-sm bg-hover px-1 font-medium text-fg"
				>
					{name}
				</span>
			),
		};
	}, [mentionNamesKey]);

	const embedsOf = useRoomEmbeds();

	const scrollToEnd = useCallback((smooth: boolean) => {
		const el = scrollRef.current;
		if (!el) return;
		cancelAnimationFrame(glide.current);
		glide.current = 0;
		const rest = el.scrollHeight - el.clientHeight - el.scrollTop;
		if (!smooth || !motionAllowed() || rest > el.clientHeight) {
			el.scrollTop = el.scrollHeight;
			return;
		}
		let last = performance.now();
		const tick = (now: number) => {
			glide.current = 0;
			const box = scrollRef.current;
			if (!box || !stick.current || now < intentUntil.current) return;
			const elapsed = now - last;
			if (elapsed < 14) {
				glide.current = requestAnimationFrame(tick);
				return;
			}
			const left = box.scrollHeight - box.clientHeight - box.scrollTop;
			if (left <= 0.5) return;
			const dt = Math.min(48, Math.max(0, elapsed));
			last = now;
			const step = left * (1 - Math.exp(-dt / FOLLOW_TAU));
			box.scrollTop =
				left - step < 1 ? box.scrollHeight : box.scrollTop + Math.max(1, step);
			glide.current = requestAnimationFrame(tick);
		};
		glide.current = requestAnimationFrame(tick);
	}, []);
	useEffect(() => () => cancelAnimationFrame(glide.current), []);

	// 内容变高（新行、思考行、图片与代码高亮排版完成）时，贴底就跟上。
	useEffect(() => {
		const content = contentRef.current;
		if (!content || typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => {
			if (stick.current) scrollToEnd(true);
		});
		ro.observe(content);
		return () => ro.disconnect();
	}, [scrollToEnd]);

	// 加载更早的一页之后保持阅读位置：记下离底的距离，并入后还原
	const fromBottom = useRef<number | null>(null);
	const jumpToEnd = useCallback(
		(smooth: boolean) => {
			// 旧分页若还在路上，不能再用翻页前的阅读位置覆盖新的贴底意图。
			fromBottom.current = null;
			stick.current = true;
			intentUntil.current = 0;
			setAtBottom(true);
			scrollToEnd(smooth);
		},
		[scrollToEnd],
	);
	// 首屏和每次新意图直接到底；后续消息由上面的 ResizeObserver 跟随。
	const placed = useRef<string | null>(null);
	useLayoutEffect(() => {
		if (placed.current !== null && (!intentKey || placed.current === intentKey))
			return;
		if (!messages.length) return;
		placed.current = intentKey ?? "";
		jumpToEnd(false);
	}, [intentKey, jumpToEnd, messages.length]);
	useLayoutEffect(() => {
		const el = scrollRef.current;
		const keep = fromBottom.current;
		if (!el || keep === null || oldest === undefined) return;
		fromBottom.current = null;
		el.scrollTop = el.scrollHeight - keep;
	}, [oldest]);
	const loadOlder = useCallback(() => {
		const el = scrollRef.current;
		if (!el || !hasOlder || loadingOlder) return;
		fromBottom.current = el.scrollHeight - el.scrollTop;
		void fetchOlder();
	}, [hasOlder, loadingOlder, fetchOlder]);

	const onScroll = () => {
		const el = scrollRef.current;
		if (!el) return;
		const rest = el.scrollHeight - el.clientHeight - el.scrollTop;
		const bottom = rest <= AT_BOTTOM_PX;
		if (bottom) stick.current = true;
		else if (performance.now() < intentUntil.current) stick.current = false;
		setAtBottom(bottom || stick.current);
		if (el.scrollTop < LOAD_OLDER_PX) loadOlder();
	};
	const markIntent = () => {
		intentUntil.current = performance.now() + INTENT_MS;
	};

	// 停在底部时推进已读（入口处首屏到底同样算）
	useEffect(() => {
		if (!covered && atBottom && newest > 0) onRead(newest);
	}, [covered, atBottom, newest, onRead]);

	const jumpTo = (seq: number) => {
		const el = scrollRef.current;
		const row = el?.querySelector<HTMLElement>(`[data-seq="${seq}"]`);
		if (!el || !row) return;
		stick.current = false;
		el.scrollTo({
			top: row.offsetTop - insetTop - 8,
			behavior: motionAllowed() ? "smooth" : "auto",
		});
	};
	useImperativeHandle(handle, () => ({ jumpTo }));

	return (
		<div className="relative flex min-h-0 flex-1 flex-col">
			<div
				ref={scrollRef}
				data-testid="room-timeline"
				role="log"
				aria-label={t("rooms.timeline")}
				className="relative min-h-0 flex-1 overflow-y-auto overscroll-y-none [overflow-anchor:none]"
				onScroll={onScroll}
				onWheel={markIntent}
				onTouchMove={markIntent}
				onKeyDown={markIntent}
				onPointerDown={markIntent}
			>
				<BubbleModeContext.Provider value>
					<div
						ref={contentRef}
						className="mx-auto w-full max-w-[var(--conv-max-w)] px-4 sm:px-6"
						style={{ paddingTop: insetTop + 12, paddingBottom: insetBottom }}
					>
						{hasOlder && (
							<div className="flex justify-center pb-3">
								<button
									type="button"
									disabled={loadingOlder}
									className="inline-flex h-7 items-center gap-1.5 rounded-full border border-border px-3 text-muted text-xs hover:bg-hover disabled:opacity-60"
									onClick={loadOlder}
								>
									{loadingOlder && <Spinner size={11} />}
									{loadingOlder
										? t("rooms.loadingOlder")
										: t("rooms.loadOlder")}
								</button>
							</div>
						)}
						{rows.map(({ msg, head, gap, run, media }) => {
							const fresh =
								enterAfter.current !== null && msg.seq > enterAfter.current;
							const quoted =
								msg.replyToSeq !== undefined
									? bySeq.get(msg.replyToSeq)
									: undefined;
							const quote =
								msg.replyToSeq !== undefined ? (
									<ReplyQuote
										author={
											quoted ? authorName(quoted) : t("rooms.quotedMissing")
										}
										text={quoted ? snippet(quoted.text, 60) : ""}
										onJump={quoted ? () => jumpTo(quoted.seq) : undefined}
									/>
								) : null;
							const reply =
								onReply && msg.authorKind !== "system" ? (
									<IconButton
										icon="reply"
										box="xs"
										label={t("rooms.replyTo", { name: authorName(msg) })}
										className="shrink-0 opacity-0 focus-visible:opacity-100 group-focus-within/row:opacity-100 group-hover/row:opacity-100"
										onClick={() => onReply(msg)}
									/>
								) : null;
							if (msg.authorKind === "system")
								return (
									<div
										key={msg.seq}
										data-seq={msg.seq}
										data-kind="system"
										style={{ paddingTop: gap }}
										className={fresh ? "tx-enter" : undefined}
									>
										<p className="mx-auto max-w-[85%] text-center text-faint text-xs leading-5">
											{msg.text}
										</p>
									</div>
								);
							if (msg.authorKind === "owner")
								return (
									<div
										key={msg.seq}
										data-seq={msg.seq}
										data-kind="owner"
										data-run={run}
										title={formatShortDateTime(msg.createdAt)}
										tabIndex={-1}
										style={{ paddingTop: gap }}
										className="tx-row group/row outline-none"
									>
										<div className={fresh ? "tx-enter-user" : undefined}>
											<span className="sr-only">{t("rooms.owner")}</span>
											<UserBubble avatar={false} dim={false} aside={reply}>
												{quote}
												<UserText text={msg.text} />
											</UserBubble>
										</div>
									</div>
								);
							const botId = msg.botId ?? "";
							return (
								<div
									key={msg.seq}
									data-seq={msg.seq}
									data-kind={msg.kind}
									data-run={run}
									tabIndex={-1}
									style={{ paddingTop: gap }}
									className="tx-row group/row outline-none"
								>
									<BotRow
										botId={botId}
										name={nameOf(botId)}
										at={msg.createdAt}
										head={head}
										className={fresh ? "tx-enter-bot" : undefined}
									>
										{(msg.kind === "card" || media) && quote}
										<div className="flex w-full items-center gap-1.5">
											{msg.kind === "card" ? (
												<RoomCard msg={msg} botName={nameOf(botId)} />
											) : (
												<div
													data-testid="room-bubble"
													className={
														media ? "bubble-media" : `bubble-bot ${MD_SIZE}`
													}
												>
													{!media && quote}
													<Markdown
														text={msg.text}
														mentions={mentions}
														embeds={embedsOf(botId)}
													/>
												</div>
											)}
											{reply}
										</div>
									</BotRow>
								</div>
							);
						})}
						{working.map((m, i) => {
							const joins = m.botId === speaking;
							return (
								<div
									key={`working:${m.botId}`}
									data-testid="room-working"
									data-bot={m.botId}
									className="tx-row"
									style={{
										paddingTop: !last && i === 0 ? 0 : joins ? 10 : 18,
									}}
								>
									<BotRow botId={m.botId} name={nameOf(m.botId)} head={!joins}>
										<span className="sr-only">
											{t("rooms.thinking", { name: nameOf(m.botId) })}
										</span>
										<TypingBubble />
									</BotRow>
								</div>
							);
						})}
					</div>
				</BubbleModeContext.Provider>
			</div>
			{!atBottom && (
				<button
					type="button"
					aria-label={t("transcript.jumpToEnd")}
					title={t("transcript.jumpToEnd")}
					className="glass pop-in absolute left-1/2 z-20 inline-grid h-7 w-7 -translate-x-1/2 place-items-center rounded-full text-muted hover:text-fg"
					style={{ bottom: dockH + 8 }}
					onClick={() => jumpToEnd(true)}
				>
					<Icon name="arrowDown" size={14} />
				</button>
			)}
		</div>
	);
}
