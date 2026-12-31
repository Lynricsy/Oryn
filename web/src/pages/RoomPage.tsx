/**
 * 房间页（M46，`/assistant/rooms/<roomId>`）：主人与几个 Bot 当面讨论的多作者对话。
 * 版式同协调对话页：纸面上的时间线 + 页头渐进模糊纱 + 独立悬浮的输入坞托盘；但时间线与输入框是房间自己的
 * （多作者对话，不是单个 agent 的转录，规范 §4 的例外，见 ui-redesign「功能落位」）。
 * - 打开时发 `room.watch`（该房间的新帖不推通知），离开时 `room.unwatch`，重连后由实时层重发。
 * - 入口处与拉到底时推进已读（`POST rooms/{id}/read`）。
 * - 侧栏（`RoomRail`：成员、白板、动态）：宽屏是右列，双段视口常驻右段，手机与中等宽度是从页头进的一整页（`RoomLayout`）。
 * - 归档的房间禁用输入；活跃成员不足 2 个时托盘里提示「成员不足，消息不会叫醒任何 Bot」。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type CSSProperties,
	type ReactNode,
	type Ref,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useParams } from "react-router";
import {
	markRoomRead,
	ROOM_MIN_MEMBERS,
	type Room,
	type RoomMessage,
	useRoom,
	useRoomMessages,
} from "../api/room-queries";
import { isMissing, NotFoundPage } from "../components/layout/NotFoundPage";
import { useReturnMotion } from "../components/rail/rail-motion";
import { useRailFocus } from "../components/rail/use-rail-focus";
import { useBotNames } from "../components/room/members";
import {
	RoomComposer,
	type RoomComposerHandle,
} from "../components/room/RoomComposer";
import { useRoomActions } from "../components/room/RoomDialogs";
import {
	RoomDockNotice,
	RoomHeader,
	type RoomSide,
} from "../components/room/RoomHeader";
import { RoomRail, type RoomTab } from "../components/room/RoomRail";
import {
	RoomTimeline,
	type RoomTimelineHandle,
} from "../components/room/RoomTimeline";
import { pendingCards } from "../components/room/room-model";
import { CompactHeader } from "../components/thread/CompactHeader";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import {
	COMPACT_HEADER_VEIL,
	HEADER_VEIL,
} from "../components/thread/ThreadHeader";
import { Sheet } from "../components/ui/data";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { useBackGuard } from "../lib/back-guard";
import { useChatKey, useIntentKey } from "../lib/intent";
import { NativeHeaderContext } from "../lib/native-header";
import {
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "../lib/viewport";
import { realtime } from "../realtime/socket";
import { SIDE_MIN_WIDTH, uiStore, useUi } from "../state/ui";
import {
	DC_SHEET_RIGHT,
	PANEL_W,
	PanelResizer,
	type ScreenHeaderLayout,
} from "./ThreadPage";

/** 时间线还没读到时的占位：让出页头，按几条消息的大小铺开。 */
function TimelineSkeleton({ insetTop }: { insetTop: number }): ReactNode {
	return (
		<div
			className="mx-auto w-full max-w-[var(--conv-max-w)] flex-1 px-4"
			style={{ paddingTop: insetTop + 16 }}
		>
			<Skeleton variant="rows" count={5} />
		</div>
	);
}

export function RoomPage(): ReactNode {
	const { roomId = "" } = useParams();
	const bp = useBreakpoint();
	const safeTop = useSafeTop();
	const expanded = bp === "expanded";
	const compact = bp === "compact";
	// 手机与 medium 的内容铺到状态栏下面（同协调对话页）
	const bleedTop = expanded ? 0 : safeTop;
	const rootRef = useRef<HTMLDivElement>(null);
	const room = useRoom(roomId);
	const missing = !room.data && isMissing(room.error);
	// 页头自己让出顶部安全区：外壳的那一份撤掉，免得让两遍（同线程页）
	useLayoutEffect(() => {
		const main = rootRef.current?.closest("main");
		if (!main || expanded || missing) return;
		main.dataset.safeBleed = "";
		return () => {
			delete main.dataset.safeBleed;
		};
	}, [expanded, missing]);
	const layout: ScreenHeaderLayout = {
		sidebarToggle: !expanded,
		veil: compact ? COMPACT_HEADER_VEIL : HEADER_VEIL,
		safeTop: bleedTop,
	};
	// 房间消息与 WS 观看与房间详情并行发起，避免直达房间 URL 时先等 room 返回再拉 messages 的串行瀑布
	const msgs = useRoomMessages(roomId);
	useEffect(() => (roomId ? realtime.watchRoom(roomId) : undefined), [roomId]);
	const data = room.data;
	if (missing) return <NotFoundPage kind="room" />;
	return (
		<div ref={rootRef} className="flex h-full min-w-0 flex-1">
			{data ? (
				<RoomLayout
					// 换房间时整块重挂：贴底、入场记录、回复、侧栏的分页与看到一半的成员都不沿用
					key={data.id}
					room={data}
					msgs={msgs}
					layout={layout}
					compact={compact}
					expanded={expanded}
					bleedTop={bleedTop}
				/>
			) : (
				<Sheet
					inset={expanded}
					className={`relative flex h-full min-w-0 flex-1 flex-col overflow-visible ${expanded ? DC_SHEET_RIGHT : ""}`}
				>
					<div className="absolute inset-x-0 top-0 z-30">
						{compact ? (
							<CompactHeader
								id={roomId}
								testId="room-header"
								titleTestId="room-title"
								veil={layout.veil}
								safeTop={layout.safeTop}
							/>
						) : (
							<CoordinatorHeader layout={layout} title={null} />
						)}
					</div>
					{room.isPending ? (
						<TimelineSkeleton insetTop={HEADER_VEIL + bleedTop} />
					) : (
						<div className="flex flex-1 items-center justify-center p-6">
							<LoadError query={room} />
						</div>
					)}
				</Sheet>
			)}
		</div>
	);
}

/**
 * 对话 + 侧栏。三种布局共用一棵树，旋转屏幕、折叠展开、调整窗口宽度时输入框与侧栏里写到一半的内容不重建：
 * expanded 侧栏是右列（宽度与开合同 Bot 对话那一份），双段视口右段常驻，窄屏侧栏是整屏的一页——对话叠在原处透明且 inert
 * （草稿与阅读位置不动），左上角「对话」与返回手势退回。侧栏第一次露出后保持挂载，收起只用 hidden。
 */
function RoomLayout({
	room,
	msgs,
	layout,
	compact,
	expanded,
	bleedTop,
}: {
	room: Room;
	msgs: ReturnType<typeof useRoomMessages>;
	layout: ScreenHeaderLayout;
	compact: boolean;
	expanded: boolean;
	bleedTop: number;
}): ReactNode {
	const { t } = useTranslation();
	const segments = useViewportSegments();
	const sideOpen = useUi((s) => s.botSideOpen);
	const sideWidth = useUi((s) => s.botSideWidth);
	const nameOf = useBotNames();
	const actions = useRoomActions(room);
	const [replyTo, setReplyTo] = useState<RoomMessage | null>(null);
	const [away, setAway] = useState(false);
	const [tab, setTab] = useState<RoomTab>("now");
	const [member, setMember] = useState<string | null>(null);
	const composer = useRef<RoomComposerHandle>(null);
	const timeline = useRef<RoomTimelineHandle>(null);
	const chatKey = useChatKey();
	useLayoutEffect(() => {
		if (chatKey) setAway(false);
	}, [chatKey]);
	const tabbed = !segments && !expanded;
	// 能拖宽、能收起的右列
	const column = !segments && expanded;
	const covered = tabbed && away;
	const returning = useReturnMotion(covered, tabbed, room.id);
	const shown = segments !== null || (tabbed ? away : sideOpen);
	const [mounted, setMounted] = useState(shown);
	if (shown && !mounted) setMounted(true);
	const toChat = () => setAway(false);
	useBackGuard(covered, () => (member ? setMember(null) : toChat()), room.id);

	const chatRef = useRef<HTMLDivElement>(null);
	const sideRef = useRef<HTMLElement>(null);
	useRailFocus(shown, chatRef, sideRef);

	const setShown = (open: boolean) =>
		tabbed ? setAway(open) : uiStore.getState().setBotSide(open);
	const side: RoomSide | null = segments
		? null
		: {
				open: shown,
				toggle: () => setShown(!shown),
				show: (next) => {
					setMember(null);
					setTab(next);
					setShown(true);
				},
				waiting: pendingCards(msgs.messages).length,
			};
	const rightmost = expanded && !(column && sideOpen) && !segments;
	return (
		<div
			className={`relative flex h-full min-w-0 flex-1 ${column ? "@container" : ""}`}
		>
			<div
				ref={chatRef}
				data-testid="room-chat"
				inert={covered}
				className={`flex h-full min-w-0 ${segments ? "" : "flex-1"} ${covered ? "pointer-events-none absolute inset-0 opacity-0" : `relative ${returning}`}`}
				style={segments ? { width: segments.left, flex: "none" } : undefined}
			>
				<NativeHeaderContext.Provider value={!covered}>
					<Sheet
						inset={expanded}
						className={`@container relative flex h-full min-w-0 flex-1 flex-col overflow-visible ${rightmost ? DC_SHEET_RIGHT : ""}`}
					>
						<RoomBody
							room={room}
							msgs={msgs}
							insetTop={layout.veil + bleedTop}
							expanded={expanded}
							covered={covered}
							nameOf={nameOf}
							replyTo={replyTo}
							onReply={setReplyTo}
							composer={composer}
							timeline={timeline}
							header={
								<RoomHeader
									room={room}
									layout={layout}
									compact={compact}
									nameOf={nameOf}
									actions={actions}
									side={side}
								/>
							}
						/>
					</Sheet>
				</NativeHeaderContext.Provider>
			</div>
			{mounted && (
				<aside
					ref={sideRef}
					data-testid="room-side"
					aria-label={t("rail.room.label")}
					hidden={!shown}
					inert={!shown}
					className={`h-full min-w-0 ${column ? "relative ml-2 w-[var(--pw-eff)] shrink-0" : "flex-1"}`}
					style={
						segments
							? { marginLeft: segments.gap }
							: column
								? ({
										"--pw": `${sideWidth}px`,
										"--pw-eff": PANEL_W,
									} as CSSProperties)
								: undefined
					}
				>
					{column && (
						<PanelResizer
							width={sideWidth}
							min={SIDE_MIN_WIDTH}
							onWidth={uiStore.getState().setBotSideWidth}
						/>
					)}
					<Sheet
						inset={expanded}
						className={`h-full overflow-hidden ${expanded ? DC_SHEET_RIGHT : ""}`}
					>
						<div
							className="h-full"
							// 手机与双段视口：页头自己让出状态栏，底部让出手势条与软键盘
							style={
								expanded
									? undefined
									: {
											paddingTop: bleedTop,
											paddingBottom: "max(var(--safe-bottom), var(--kb-inset))",
										}
							}
						>
							<RoomRail
								room={room}
								msgs={msgs}
								nameOf={nameOf}
								actions={actions}
								tab={tab}
								onTab={setTab}
								member={member}
								onMember={setMember}
								compact={tabbed}
								onChat={toChat}
								{...(column ? { onClose: () => setShown(false) } : {})}
								replyTo={replyTo?.botId}
								onMention={(botId) => {
									toChat();
									composer.current?.mention(nameOf(botId));
								}}
								onCompose={() => {
									toChat();
									requestAnimationFrame(() => composer.current?.focus());
								}}
								onJump={(seq) => {
									toChat();
									timeline.current?.jumpTo(seq);
								}}
							/>
						</div>
					</Sheet>
				</aside>
			)}
			{actions.dialogs}
		</div>
	);
}

function RoomBody({
	room,
	msgs,
	insetTop,
	expanded,
	covered,
	nameOf,
	replyTo,
	onReply,
	composer,
	timeline,
	header,
}: {
	room: Room;
	msgs: ReturnType<typeof useRoomMessages>;
	insetTop: number;
	expanded: boolean;
	/** 被整屏的侧栏盖住 */
	covered: boolean;
	nameOf: (botId: string) => string;
	replyTo: RoomMessage | null;
	onReply: (msg: RoomMessage | null) => void;
	composer: Ref<RoomComposerHandle>;
	timeline: Ref<RoomTimelineHandle>;
	header: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const intentKey = useIntentKey();
	const loadError = (
		<LoadError
			query={{
				// 已经有消息时（取更早的一页或刷新失败）内容照常留着
				data: msgs.messages.length > 0 ? msgs.messages : undefined,
				error: msgs.error,
				isFetching: msgs.isFetching,
				isFetchNextPageError: msgs.olderFailed,
				fetchNextPage: msgs.fetchOlder,
				refetch: msgs.refetch,
			}}
		/>
	);
	const archived = room.archivedAt !== undefined;
	const activeCount = room.members.filter((m) => m.active).length;

	// 已读：回调保持稳定，读最新的房间对象
	const latest = useRef(room);
	latest.current = room;
	const onRead = useCallback(
		(seq: number) => void markRoomRead(qc, latest.current, seq),
		[qc],
	);

	// 输入坞高度 → 时间线底部留白与「回到底部」的位置
	const dockRef = useRef<HTMLDivElement>(null);
	const trayRef = useRef<HTMLDivElement>(null);
	const [dockH, setDockH] = useState(0);
	useLayoutEffect(() => {
		const el = dockRef.current;
		if (!el) return;
		setDockH(el.offsetHeight);
		if (typeof ResizeObserver === "undefined") return;
		const ro = new ResizeObserver(() => setDockH(el.offsetHeight));
		ro.observe(el, { box: "border-box" });
		return () => ro.disconnect();
	}, []);

	const authorOf = (m: RoomMessage) =>
		m.authorKind === "owner"
			? t("rooms.owner")
			: m.authorKind === "system"
				? t("rooms.system")
				: nameOf(m.botId ?? "");

	return (
		<>
			<div
				className={`flex min-h-0 flex-1 flex-col overflow-hidden ${expanded ? "rounded-[calc(var(--sheet-r)-1px)]" : ""}`}
			>
				{msgs.isPending ? (
					<TimelineSkeleton insetTop={insetTop} />
				) : msgs.error && msgs.messages.length === 0 ? (
					<div className="flex flex-1 items-center justify-center p-6">
						{loadError}
					</div>
				) : (
					<RoomTimeline
						handle={timeline}
						intentKey={intentKey}
						room={room}
						messages={msgs.messages}
						hasOlder={msgs.hasOlder}
						loadingOlder={msgs.loadingOlder}
						fetchOlder={msgs.fetchOlder}
						nameOf={nameOf}
						insetTop={insetTop}
						insetBottom={dockH + 16}
						dockH={dockH}
						onReply={archived ? undefined : onReply}
						onRead={onRead}
						covered={covered}
					/>
				)}
			</div>
			<div className="absolute inset-x-0 top-0 z-30">{header}</div>
			<div
				ref={dockRef}
				// 输入坞整体独立悬浮（同协调对话页）：外层透明，只有托盘是玻璃
				className="pointer-events-none absolute inset-x-0 bottom-0 z-20 px-3 pb-[max(var(--safe-bottom),calc(var(--kb-inset)+0.75rem))] sm:px-5"
			>
				<div className="relative mx-auto w-full max-w-[var(--conv-max-w)]">
					{msgs.messages.length > 0 && (
						<div className="pointer-events-auto mb-2 empty:hidden">
							{loadError}
						</div>
					)}
					<div
						ref={trayRef}
						data-testid="room-dock"
						className="glass glass-dock pointer-events-auto mx-auto rounded-xl"
					>
						{archived ? (
							<RoomDockNotice>{t("rooms.archivedNotice")}</RoomDockNotice>
						) : (
							activeCount < ROOM_MIN_MEMBERS && (
								<RoomDockNotice>{t("rooms.fewMembers")}</RoomDockNotice>
							)
						)}
						<RoomComposer
							handle={composer}
							room={room}
							nameOf={nameOf}
							replyTo={archived ? null : replyTo}
							replyAuthor={replyTo ? authorOf(replyTo) : ""}
							onCancelReply={() => onReply(null)}
							disabled={archived}
							anchor={trayRef}
						/>
					</div>
				</div>
			</div>
		</>
	);
}
