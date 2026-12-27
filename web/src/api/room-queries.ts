/**
 * 群聊房间（M46）的查询与写入：房间列表与单个房间、房间的行（从新到旧按 seq 分页）、建 / 改 / 归档 / 成员 / 发言 / 已读、
 * 共享白板（当前版本、保留的版本、整体改写、恢复旧版）。
 * - 实时：`rooms.changed {roomId?}` 让该房间（及列表）失效，房间页开着时连行与白板一起重拉（卡片帖状态、在忙、白板版本都随之更新）；
 *   `room.message {roomId, seq}` 按 seq 补拉：已加载了该房间最新的行时只取缺的那几行并入首页，接不上（缺口太大、还没加载）
 *   才让行查询失效；房间列表（最新一行、未读）一并失效。WS 每次（重新）连上都以 null 通知，全部房间查询失效。
 * - 主人发言成功后把返回的行直接并入首页（`room.message` 推送之外的兜底，推送到时按 seq 去重）。
 * - 白板写成功后用返回的版本更新白板缓存与房间的 `boardVersion`，版本列表、房间与列表失效。
 */
import {
	type InfiniteData,
	infiniteQueryOptions,
	type QueryClient,
	useInfiniteQuery,
	useMutation,
	useMutationState,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { ApiError, api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type Room = Schemas["Room"];
export type RoomMember = Schemas["RoomMember"];
export type RoomMessage = Schemas["RoomMessage"];
export type RoomBoard = Schemas["RoomBoard"];
type RoomMessagePage = Schemas["RoomMessagePage"];
type MessagesData = InfiniteData<RoomMessagePage, number | undefined>;

/** 房间成员数的上下限（同服务端）。 */
export const ROOM_MIN_MEMBERS = 2;
export const ROOM_MAX_MEMBERS = 6;
/** 房间名的长度上限（同服务端）。 */
export const ROOM_NAME_MAX = 72;
export const ROOM_TOPIC_MAX = 280;
/** 每页行数（服务端上限 500）。 */
export const ROOM_MESSAGES_PAGE = 100;
/** 白板正文（去首尾空白后）的字符数上限（同服务端）。 */
export const ROOM_BOARD_MAX = 4000;

export const roomKeys = {
	/** 前缀：全部房间查询 */
	all: ["rooms"] as const,
	/** 前缀：两种列表一起失效 */
	lists: ["rooms", "list"] as const,
	/** `archived` = 只列已归档的 */
	list: (archived: boolean) => ["rooms", "list", archived] as const,
	room: (id: string) => ["rooms", "room", id] as const,
	messages: (id: string) => ["rooms", "messages", id] as const,
	board: (id: string) => ["rooms", "board", id] as const,
	boardVersions: (id: string) => ["rooms", "boardVersions", id] as const,
};

/** 房间列表：最近活跃的在前；`archived` 时只列已归档的。 */
export function useRooms(archived = false, enabled = true) {
	return useQuery({
		queryKey: roomKeys.list(archived),
		enabled,
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/rooms", {
					params: { query: archived ? { archived: true } : {} },
				}),
			),
	});
}

function roomQuery(id: string) {
	return {
		queryKey: roomKeys.room(id),
		queryFn: () =>
			unwrap(api.GET("/api/v1/rooms/{id}", { params: { path: { id } } })),
	};
}

/** 一个房间（含已归档的）；若列表缓存中已有该房间则先直接命中，消除列表进详情的串行等待。 */
export function useRoom(id: string) {
	const qc = useQueryClient();
	return useQuery({
		...roomQuery(id),
		enabled: Boolean(id),
		staleTime: 30_000,
		initialData: () => {
			if (!id) return undefined;
			const active = qc.getQueryData<{ rooms: Room[] }>(roomKeys.list(false));
			const found = active?.rooms.find((r) => r.id === id);
			if (found) return found;
			const archived = qc.getQueryData<{ rooms: Room[] }>(roomKeys.list(true));
			return archived?.rooms.find((r) => r.id === id);
		},
		initialDataUpdatedAt: () =>
			qc.getQueryState(roomKeys.list(false))?.dataUpdatedAt ??
			qc.getQueryState(roomKeys.list(true))?.dataUpdatedAt,
	});
}

function fetchMessages(id: string, limit: number, cursor?: number) {
	return unwrap(
		api.GET("/api/v1/rooms/{id}/messages", {
			params: {
				path: { id },
				query: cursor === undefined ? { limit } : { limit, cursor },
			},
		}),
	);
}

function messagesQuery(id: string) {
	return infiniteQueryOptions({
		queryKey: roomKeys.messages(id),
		initialPageParam: undefined as number | undefined,
		queryFn: ({ pageParam }) =>
			fetchMessages(id, ROOM_MESSAGES_PAGE, pageParam),
		getNextPageParam: (last) => last.nextCursor,
	});
}

/** 通知到达时与路由分块并发取详情和消息；命中多页缓存时只补最新一页，不串行重读全部历史。 */
export async function warmRoom(qc: QueryClient, id: string): Promise<void> {
	const messages = roomKeys.messages(id);
	const cached = qc.getQueryData<MessagesData>(messages);
	const refresh = async () => {
		if (!cached) {
			await qc.prefetchInfiniteQuery({ ...messagesQuery(id), staleTime: 0 });
			return;
		}
		try {
			const page = await fetchMessages(id, ROOM_MESSAGES_PAGE);
			qc.setQueryData<MessagesData>(messages, (data) => {
				const first = data?.pages[0];
				if (!data || !first) return data;
				const top = page.items[0]?.seq ?? 0;
				// 更晚的请求、实时推送或本机刚发的消息已到，不能用旧页覆盖它。
				if ((first.items[0]?.seq ?? 0) > top) return data;
				const oldest = page.items.at(-1)?.seq ?? 0;
				// 有断层时先交最新页，沿新游标向前取，不能把两段不相邻的历史拼起来。
				if (page.nextCursor == null || oldest > (first.items[0]?.seq ?? 0) + 1)
					return { pages: [page], pageParams: [undefined] };
				const items = [
					...page.items,
					...first.items.filter((m) => m.seq < oldest),
				];
				return {
					...data,
					pages: [{ ...first, items }, ...data.pages.slice(1)],
				};
			});
		} catch {
			await qc.invalidateQueries({ queryKey: messages });
		}
	};
	await Promise.all([
		qc.prefetchQuery({ ...roomQuery(id), staleTime: 0 }),
		refresh(),
	]);
}

/**
 * 房间的行：返回从旧到新排好、按 seq 去重的列表；`fetchOlder` 取更早一页（服务端从新到旧分页，游标是 seq）。
 */
export function useRoomMessages(id: string) {
	const q = useInfiniteQuery({
		...messagesQuery(id),
		enabled: Boolean(id),
		staleTime: 30_000,
	});
	const pages = q.data?.pages;
	const messages = useMemo(() => {
		if (!pages) return [];
		const bySeq = new Map<number, RoomMessage>();
		for (const p of pages) for (const m of p.items) bySeq.set(m.seq, m);
		return [...bySeq.values()].sort((a, b) => a.seq - b.seq);
	}, [pages]);
	return {
		messages,
		isPending: q.isPending,
		error: q.error,
		hasOlder: q.hasNextPage,
		loadingOlder: q.isFetchingNextPage,
		fetchOlder: q.fetchNextPage,
		isFetching: q.isFetching,
		refetch: q.refetch,
		olderFailed: q.isFetchNextPageError,
	};
}

/** 把新到的行（任意顺序）并入行缓存的首页（按 seq 去重，首页保持从新到旧）。 */
export function mergeRoomMessages(
	qc: QueryClient,
	id: string,
	items: readonly RoomMessage[],
): void {
	qc.setQueryData<MessagesData>(roomKeys.messages(id), (data) => {
		if (!data || data.pages.length === 0) return data;
		const known = new Set<number>();
		for (const p of data.pages) for (const m of p.items) known.add(m.seq);
		const fresh = items.filter((m) => !known.has(m.seq));
		if (fresh.length === 0) return data;
		const [first, ...rest] = data.pages as [
			RoomMessagePage,
			...RoomMessagePage[],
		];
		const merged = [...fresh, ...first.items].sort((a, b) => b.seq - a.seq);
		return { ...data, pages: [{ ...first, items: merged }, ...rest] };
	});
}

/** 行缓存里最新的 seq；还没加载时 undefined。 */
function newestSeq(qc: QueryClient, id: string): number | undefined {
	const data = qc.getQueryData<MessagesData>(roomKeys.messages(id));
	if (!data) return undefined;
	let max = 0;
	for (const p of data.pages)
		for (const m of p.items) max = Math.max(max, m.seq);
	return max;
}

/**
 * `room.message` 的补拉：缓存里有该房间的行时只取缺的那几行并入；取到的最早一行接不上缓存（中间还有行）
 * 或还没有缓存时让行查询失效（没在看的房间不重拉）。导出给测试。
 */
export async function catchUpRoom(
	qc: QueryClient,
	id: string,
	seq: number,
): Promise<void> {
	const newest = newestSeq(qc, id);
	if (newest === undefined) return;
	if (seq <= newest) return;
	const gap = seq - newest;
	if (gap > ROOM_MESSAGES_PAGE) {
		await qc.invalidateQueries({ queryKey: roomKeys.messages(id) });
		return;
	}
	// 多取几行：补拉途中可能又写了新行
	const limit = Math.min(500, gap + 10);
	try {
		const page = await fetchMessages(id, limit);
		const fresh = page.items.filter((m) => m.seq > newest);
		const oldest = fresh.reduce((min, m) => Math.min(min, m.seq), Infinity);
		// 取到的全是新行、最早一行又接不上缓存：中间还有没取到的
		const broken = fresh.length > 0 && fresh.length === page.items.length;
		if (broken && oldest > newest + 1)
			await qc.invalidateQueries({ queryKey: roomKeys.messages(id) });
		else mergeRoomMessages(qc, id, fresh);
	} catch {
		await qc.invalidateQueries({ queryKey: roomKeys.messages(id) });
	}
}

/** 把一个房间写进单项缓存与所在的列表缓存（列表顺序不动，`rooms.changed` 的重拉会排好）。 */
function putRoom(qc: QueryClient, room: Room): void {
	qc.setQueryData(roomKeys.room(room.id), room);
	for (const archived of [false, true])
		qc.setQueryData<Schemas["RoomList"]>(roomKeys.list(archived), (list) =>
			list
				? {
						rooms: list.rooms.map((r) => (r.id === room.id ? room : r)),
					}
				: list,
		);
}

/** 新建房间；成功后写进缓存、列表失效。 */
export function useCreateRoom() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["RoomCreate"]) =>
			unwrap(api.POST("/api/v1/rooms", { body })),
		onSuccess: (room) => {
			qc.setQueryData(roomKeys.room(room.id), room);
			void qc.invalidateQueries({ queryKey: roomKeys.lists });
		},
	});
}

/** 改房间名或话题（省略的不变，话题空串 = 清除）。 */
export function useUpdateRoom(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["RoomUpdate"]) =>
			unwrap(
				api.PATCH("/api/v1/rooms/{id}", { params: { path: { id } }, body }),
			),
		onSuccess: (room) => putRoom(qc, room),
	});
}

/** 归档 / 取消归档房间；两种列表都要失效（房间换了列表）。 */
export function useSetRoomArchived(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (archived: boolean) =>
			archived
				? unwrap(
						api.POST("/api/v1/rooms/{id}/archive", {
							params: { path: { id } },
						}),
					)
				: unwrap(
						api.POST("/api/v1/rooms/{id}/unarchive", {
							params: { path: { id } },
						}),
					),
		onSuccess: (room) => {
			qc.setQueryData(roomKeys.room(room.id), room);
			void qc.invalidateQueries({ queryKey: roomKeys.lists });
			void qc.invalidateQueries({ queryKey: roomKeys.messages(id) });
		},
	});
}

/**
 * 改一个在场成员的「自动回复」。`saving` 是还在存的值：在途状态按房间与成员记在 mutation 缓存里，成员行和详情里的开关一致，
 * 换页、返回也不丢；`onFailed` 离开后照样调用。成功只并入这一个成员，几个成员先后应答乱序也不会互相盖掉。
 */
export function useSetRoomMemberAutoReply(
	id: string,
	botId: string,
	onFailed: (e: unknown) => void,
) {
	const qc = useQueryClient();
	const mutationKey = ["room-auto-reply", id, botId];
	const { mutate } = useMutation({
		mutationKey,
		mutationFn: (autoReply: boolean) =>
			unwrap(
				api.PATCH("/api/v1/rooms/{id}/members/{botId}", {
					params: { path: { id, botId } },
					body: { autoReply },
				}),
			),
		onSuccess: (_, autoReply) => {
			qc.setQueryData<Room>(roomKeys.room(id), (room) =>
				room
					? {
							...room,
							members: room.members.map((m) =>
								m.botId === botId ? { ...m, autoReply } : m,
							),
						}
					: room,
			);
			void qc.invalidateQueries({ queryKey: roomKeys.room(id) });
			void qc.invalidateQueries({ queryKey: roomKeys.lists });
		},
		onError: onFailed,
	});
	const saving = useMutationState({
		filters: { mutationKey, status: "pending" },
		select: (m) => m.state.variables as boolean,
	}).at(-1);
	return { saving, mutate };
}

/** 整体替换成员（2–6 个未归档的 Bot）。 */
export function usePutRoomMembers(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (botIds: string[]) =>
			unwrap(
				api.PUT("/api/v1/rooms/{id}/members", {
					params: { path: { id } },
					body: { botIds },
				}),
			),
		onSuccess: (room) => {
			putRoom(qc, room);
			void qc.invalidateQueries({ queryKey: roomKeys.messages(id) });
		},
	});
}

/** 主人发言；返回的行直接并入首页，房间与列表失效（最新一行变了）。 */
export function usePostRoomMessage(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["RoomPost"]) =>
			unwrap(
				api.POST("/api/v1/rooms/{id}/messages", {
					params: { path: { id } },
					body,
				}),
			),
		onSuccess: (msg) => {
			mergeRoomMessages(qc, id, [msg]);
			void qc.invalidateQueries({ queryKey: roomKeys.room(id) });
			void qc.invalidateQueries({ queryKey: roomKeys.lists });
		},
	});
}

/** 主人读到了第 seq 行：先在缓存里清掉未读（侧栏未读点立即消失），再 `POST rooms/{id}/read`。 */
export async function markRoomRead(
	qc: QueryClient,
	room: Room,
	seq: number,
): Promise<void> {
	if (seq <= room.ownerReadSeq && room.unread === 0) return;
	putRoom(qc, {
		...room,
		unread: 0,
		ownerReadSeq: Math.max(room.ownerReadSeq, seq),
	});
	await unwrap(
		api.POST("/api/v1/rooms/{id}/read", {
			params: { path: { id: room.id } },
			body: { seq },
		}),
	).catch(() => {
		void qc.invalidateQueries({ queryKey: roomKeys.room(room.id) });
		void qc.invalidateQueries({ queryKey: roomKeys.lists });
	});
}

/** 白板（当前版本；从没写过时 `version` 为 0、正文为空）。 */
export function useRoomBoard(id: string) {
	return useQuery({
		queryKey: roomKeys.board(id),
		enabled: Boolean(id),
		staleTime: 30_000,
		queryFn: () =>
			unwrap(api.GET("/api/v1/rooms/{id}/board", { params: { path: { id } } })),
	});
}

/** 白板保留的版本（至多 20 版，含当前版本，从新到旧）；看历史时才取。 */
export function useRoomBoardVersions(id: string, enabled: boolean) {
	return useQuery({
		queryKey: roomKeys.boardVersions(id),
		enabled: Boolean(id) && enabled,
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/rooms/{id}/board/versions", {
					params: { path: { id } },
				}),
			),
	});
}

/** 写白板（改写或恢复）成功：返回的版本写进白板缓存、房间的 `boardVersion` 跟上；版本列表、房间与列表失效。 */
function boardWritten(qc: QueryClient, id: string, board: RoomBoard): void {
	qc.setQueryData(roomKeys.board(id), board);
	const room = qc.getQueryData<Room>(roomKeys.room(id));
	if (room && room.boardVersion !== board.version)
		putRoom(qc, { ...room, boardVersion: board.version });
	void qc.invalidateQueries({ queryKey: roomKeys.boardVersions(id) });
	void qc.invalidateQueries({ queryKey: roomKeys.room(id) });
	void qc.invalidateQueries({ queryKey: roomKeys.lists });
}

/** 白板写入失败：冲突（别人先改了）时重拉白板与版本列表，好让主人基于最新版继续。 */
function boardWriteFailed(qc: QueryClient, id: string, err: unknown): void {
	if (!isBoardConflict(err)) return;
	void qc.invalidateQueries({ queryKey: roomKeys.board(id) });
	void qc.invalidateQueries({ queryKey: roomKeys.boardVersions(id) });
}

/** 409 `board_conflict`：白板在 `baseVersion` 之后又被改过。 */
export function isBoardConflict(err: unknown): boolean {
	return (
		err instanceof ApiError &&
		err.status === 409 &&
		err.code === "board_conflict"
	);
}

/** 主人整体改写白板（`baseVersion` 是开始编辑时看到的版本）。 */
export function usePutRoomBoard(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["RoomBoardInput"]) =>
			unwrap(
				api.PUT("/api/v1/rooms/{id}/board", {
					params: { path: { id } },
					body,
				}),
			),
		onSuccess: (board) => boardWritten(qc, id, board),
		onError: (err) => boardWriteFailed(qc, id, err),
	});
}

/** 把白板恢复为某个保留的旧版本（作为新的一版；`baseVersion` 是当前版本）。 */
export function useRestoreRoomBoard(id: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["RoomBoardRestore"]) =>
			unwrap(
				api.POST("/api/v1/rooms/{id}/board/restore", {
					params: { path: { id } },
					body,
				}),
			),
		onSuccess: (board) => boardWritten(qc, id, board),
		onError: (err) => boardWriteFailed(qc, id, err),
	});
}

/** 房间查询与服务端对账（见文件头）。在应用壳里调用一次。 */
export function useRealtimeRoomsSync(
	client: Pick<RealtimeClient, "onRoomsChanged" | "onRoomMessage"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(() => {
		const offChanged = client.onRoomsChanged((roomId) => {
			if (!roomId) {
				invalidateRealtime(qc, client, { queryKey: roomKeys.all });
				return;
			}
			invalidateRealtime(qc, client, { queryKey: roomKeys.room(roomId) });
			invalidateRealtime(qc, client, { queryKey: roomKeys.lists });
			invalidateRealtime(qc, client, { queryKey: roomKeys.messages(roomId) });
			invalidateRealtime(qc, client, { queryKey: roomKeys.board(roomId) });
			invalidateRealtime(qc, client, {
				queryKey: roomKeys.boardVersions(roomId),
			});
		});
		const offMessage = client.onRoomMessage((roomId, seq) => {
			void catchUpRoom(qc, roomId, seq);
			void qc.invalidateQueries({ queryKey: roomKeys.room(roomId) });
			void qc.invalidateQueries({ queryKey: roomKeys.lists });
		});
		return () => {
			offChanged();
			offMessage();
		};
	}, [client, qc]);
}
