/**
 * 房间页（M46，`/assistant/rooms/<roomId>`）：主人与几个 Bot 当面讨论的多作者对话。
 * 版式同协调对话页：纸面上的时间线 + 页头渐进模糊纱 + 独立悬浮的输入坞托盘；但时间线与输入框是房间自己的
 * （多作者对话，不是单个 agent 的转录，规范 §4 的例外，见 ui-redesign「功能落位」）。
 * - 打开时发 `room.watch`（该房间的新帖不推通知），离开时 `room.unwatch`，重连后由实时层重发。
 * - 入口处与拉到底时推进已读（`POST rooms/{id}/read`）。
 * - 归档的房间禁用输入；活跃成员不足 2 个时托盘里提示「成员不足，消息不会叫醒任何 Bot」。
 */
import { useIsFetching, useQueryClient } from "@tanstack/react-query";
import {
	type ReactNode,
	useCallback,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useParams } from "react-router";
import { ApiError } from "../api/client";
import {
	markRoomRead,
	ROOM_MIN_MEMBERS,
	type Room,
	type RoomMessage,
	roomKeys,
	useRoom,
	useRoomMessages,
} from "../api/room-queries";
import { useBotNames } from "../components/room/members";
import { RoomComposer } from "../components/room/RoomComposer";
import { RoomDockNotice, RoomHeader } from "../components/room/RoomHeader";
import { RoomTimeline } from "../components/room/RoomTimeline";
import { CompactHeader } from "../components/thread/CompactHeader";
import { CoordinatorHeader } from "../components/thread/CoordinatorHeader";
import {
	COMPACT_HEADER_VEIL,
	HEADER_VEIL,
} from "../components/thread/ThreadHeader";
import { Sheet } from "../components/ui/data";
import { EmptyState } from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { useIntentKey } from "../lib/intent";
import { useBreakpoint, useSafeTop } from "../lib/viewport";
import { realtime } from "../realtime/socket";
import { usePageChromeLeft } from "../state/ui";
import { DC_SHEET_RIGHT, type ScreenHeaderLayout } from "./ThreadPage";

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
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const safeTop = useSafeTop();
	const chromeLeft = usePageChromeLeft();
	const expanded = bp === "expanded";
	const compact = bp === "compact";
	// 手机与 medium 的内容铺到状态栏下面（同协调对话页）
	const bleedTop = expanded ? 0 : safeTop;
	const rootRef = useRef<HTMLDivElement>(null);
	// 页头自己让出顶部安全区：外壳的那一份撤掉，免得让两遍（同线程页）
	useLayoutEffect(() => {
		const main = rootRef.current?.closest("main");
		if (!main || expanded) return;
		main.dataset.safeBleed = "";
		return () => {
			delete main.dataset.safeBleed;
		};
	}, [expanded]);
	const layout: ScreenHeaderLayout = {
		sidebarToggle: !expanded,
		veil: compact ? COMPACT_HEADER_VEIL : HEADER_VEIL,
		safeTop: bleedTop,
		chromeLeft,
		chromeRight: true,
	};
	const room = useRoom(roomId);
	// 房间消息与 WS 观看与房间详情并行发起，避免直达房间 URL 时先等 room 返回再拉 messages 的串行瀑布
	const msgs = useRoomMessages(roomId);
	useEffect(() => (roomId ? realtime.watchRoom(roomId) : undefined), [roomId]);
	const data = room.data;
	const missing = room.error instanceof ApiError && room.error.status === 404;
	return (
		<div
			ref={rootRef}
			className="@container relative flex h-full min-w-0 flex-1"
		>
			<Sheet
				inset={expanded}
				className={`relative flex h-full min-w-0 flex-1 flex-col overflow-visible ${expanded ? DC_SHEET_RIGHT : ""}`}
			>
				{data ? (
					<RoomBody
						// 换房间时整块重挂：贴底、入场记录、回复与草稿都不沿用
						key={data.id}
						room={data}
						msgs={msgs}
						layout={layout}
						compact={compact}
						insetTop={layout.veil + bleedTop}
						expanded={expanded}
					/>
				) : (
					<>
						<div className="absolute inset-x-0 top-0 z-30">
							{compact ? (
								<CompactHeader
									id={roomId}
									testId="room-header"
									titleTestId="room-title"
									veil={layout.veil}
									safeTop={layout.safeTop}
									chromeLeft={layout.chromeLeft}
									chromeRight={layout.chromeRight}
								/>
							) : (
								<CoordinatorHeader layout={layout} title={null} />
							)}
						</div>
						{room.isPending ? (
							<TimelineSkeleton insetTop={HEADER_VEIL + bleedTop} />
						) : (
							<div className="flex flex-1 items-center justify-center p-6">
								{missing ? (
									<EmptyState icon="room" title={t("rooms.notFound")} />
								) : (
									<LoadError query={room} />
								)}
							</div>
						)}
					</>
				)}
			</Sheet>
		</div>
	);
}

function RoomBody({
	room,
	msgs,
	layout,
	compact,
	insetTop,
	expanded,
}: {
	room: Room;
	msgs: ReturnType<typeof useRoomMessages>;
	layout: ScreenHeaderLayout;
	compact: boolean;
	insetTop: number;
	expanded: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const intentKey = useIntentKey();
	const nameOf = useBotNames();
	const [replyTo, setReplyTo] = useState<RoomMessage | null>(null);
	const fetching = useIsFetching({ queryKey: roomKeys.messages(room.id) }) > 0;
	const loadError = (
		<LoadError
			query={{
				// 已经有消息时（取更早的一页或刷新失败）内容照常留着
				data: msgs.messages.length > 0 ? msgs.messages : undefined,
				error: msgs.error,
				isFetching: fetching,
				isFetchNextPageError: msgs.olderFailed,
				fetchNextPage: msgs.fetchOlder,
				refetch: () =>
					qc.refetchQueries({ queryKey: roomKeys.messages(room.id) }),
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
						onReply={archived ? undefined : setReplyTo}
						onRead={onRead}
					/>
				)}
			</div>
			<div className="absolute inset-x-0 top-0 z-30">
				<RoomHeader
					intentKey={intentKey}
					room={room}
					layout={layout}
					compact={compact}
					nameOf={nameOf}
				/>
			</div>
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
							room={room}
							nameOf={nameOf}
							replyTo={archived ? null : replyTo}
							replyAuthor={replyTo ? authorOf(replyTo) : ""}
							onCancelReply={() => setReplyTo(null)}
							disabled={archived}
							anchor={trayRef}
						/>
					</div>
				</div>
			</div>
		</>
	);
}
