/**
 * 房间查询（M46）：`room.message` 按 seq 补拉并入首页（接不上才失效）、`rooms.changed` 的失效范围、发言后并入、已读先清未读。
 */
import {
	type InfiniteData,
	QueryClient,
	QueryClientProvider,
} from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "./client";
import {
	catchUpRoom,
	markRoomRead,
	mergeRoomMessages,
	type Room,
	type RoomMessage,
	roomKeys,
	usePutRoomBoard,
	useRealtimeRoomsSync,
	warmRoom,
} from "./room-queries";

const ROOM = "room_01JDROOMLAUNCH000000000001";

const line = (seq: number): RoomMessage => ({
	seq,
	authorKind: "bot",
	botId: "bot_a",
	kind: "text",
	text: `#${seq}`,
	depth: 1,
	createdAt: seq,
});

const roomOf = (p: Partial<Room>): Room => ({
	id: ROOM,
	shortId: "k3v9q2ma",
	name: "发布前对齐",
	createdBy: "owner",
	members: [],
	unread: 0,
	seq: 0,
	ownerReadSeq: 0,
	boardVersion: 0,
	createdAt: 0,
	updatedAt: 0,
	...p,
});

/** 服务端的全部行（从旧到新）；`GET messages` 从新到旧按 limit / cursor 切。 */
let rows: RoomMessage[] = [];
let pageLimit = Infinity;
let calls: URL[] = [];
/** `rooms/{id}/board` 的回应 */
let boardReply: () => Response;

beforeEach(() => {
	rows = [];
	pageLimit = Infinity;
	calls = [];
	boardReply = () => Response.json({ version: 0, text: "" });
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const url = new URL(req.url, "http://x");
			calls.push(url);
			if (url.pathname.endsWith("/messages")) {
				const limit = Math.min(
					Number(url.searchParams.get("limit") ?? 100),
					pageLimit,
				);
				const items = [...rows].reverse().slice(0, limit);
				return Response.json({
					items,
					nextCursor: rows.length > limit ? items.at(-1)?.seq : undefined,
				} satisfies Schemas["RoomMessagePage"]);
			}
			if (url.pathname.endsWith("/read"))
				return new Response(null, { status: 204 });
			if (url.pathname.endsWith("/board")) return boardReply();
			return Response.json({});
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
});

function seeded(seqs: number[]): QueryClient {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	qc.setQueryData(roomKeys.messages(ROOM), {
		pages: [{ items: [...seqs].reverse().map(line) }],
		pageParams: [undefined],
	});
	return qc;
}

const loaded = (qc: QueryClient) =>
	qc
		.getQueryData<InfiniteData<Schemas["RoomMessagePage"]>>(
			roomKeys.messages(ROOM),
		)
		?.pages[0]?.items.map((m) => m.seq);

it("房间意图跳过新鲜期，补齐首页并保留已读过的旧页，不刷新别的房间", async () => {
	const qc = seeded([2]);
	qc.setQueryData(roomKeys.messages(ROOM), {
		pages: [{ items: [line(2)], nextCursor: 2 }, { items: [line(1)] }],
		pageParams: [undefined, 2],
	});
	qc.setQueryData(roomKeys.room(ROOM), roomOf({ seq: 2 }));
	pageLimit = 2;
	rows = [1, 2, 3].map(line);
	await warmRoom(qc, ROOM);
	expect(loaded(qc)).toEqual([3, 2]);
	expect(
		qc.getQueryData<InfiniteData<Schemas["RoomMessagePage"]>>(
			roomKeys.messages(ROOM),
		)?.pages[1]?.items,
	).toEqual([line(1)]);
	expect(calls.map((u) => u.pathname).sort()).toEqual([
		`/api/v1/rooms/${ROOM}`,
		`/api/v1/rooms/${ROOM}/messages`,
	]);
});

it("断层时先显示最新页，沿新游标仍可向前翻；晚到的旧响应不回滚", async () => {
	const qc = seeded([1, 2]);
	pageLimit = 2;
	rows = [1, 2, 3, 4, 5].map(line);
	await warmRoom(qc, ROOM);
	expect(loaded(qc)).toEqual([5, 4]);
	expect(
		qc.getQueryData<InfiniteData<Schemas["RoomMessagePage"]>>(
			roomKeys.messages(ROOM),
		)?.pages[0]?.nextCursor,
	).toBe(4);
	rows = [1, 2, 3].map(line);
	await warmRoom(qc, ROOM);
	expect(loaded(qc)).toEqual([5, 4]);
});

describe("catchUpRoom", () => {
	it("只取缺的几行并入首页（从新到旧），不让行查询失效", async () => {
		const qc = seeded([1, 2, 3]);
		const spy = vi.spyOn(qc, "invalidateQueries");
		rows = [1, 2, 3, 4, 5].map(line);
		await catchUpRoom(qc, ROOM, 5);
		expect(loaded(qc)).toEqual([5, 4, 3, 2, 1]);
		expect(spy).not.toHaveBeenCalled();
		expect(calls[0]?.searchParams.get("limit")).toBe("12");
	});

	it("已加载过的 seq 不发请求", async () => {
		const qc = seeded([1, 2, 3]);
		await catchUpRoom(qc, ROOM, 3);
		expect(calls).toHaveLength(0);
	});

	it("取到的全是新行又接不上缓存：让行查询失效", async () => {
		const qc = seeded([1, 2]);
		const spy = vi.spyOn(qc, "invalidateQueries");
		// 服务端此刻已有 40 行，按 seq 3 的缺口只取 11 行，接不上
		rows = Array.from({ length: 40 }, (_, i) => line(i + 1));
		await catchUpRoom(qc, ROOM, 3);
		expect(spy).toHaveBeenCalledWith({ queryKey: roomKeys.messages(ROOM) });
	});

	it("还没加载过该房间的行：什么都不做（没在看的房间不重拉）", async () => {
		const qc = new QueryClient();
		await catchUpRoom(qc, ROOM, 9);
		expect(calls).toHaveLength(0);
	});
});

describe("mergeRoomMessages / markRoomRead", () => {
	it("按 seq 去重并入", () => {
		const qc = seeded([1, 2]);
		mergeRoomMessages(qc, ROOM, [line(2), line(3)]);
		expect(loaded(qc)).toEqual([3, 2, 1]);
	});

	it("已读：先在列表缓存里清掉未读，再 POST read", async () => {
		const qc = new QueryClient();
		const room = roomOf({ unread: 2, ownerReadSeq: 3, seq: 5 });
		qc.setQueryData(roomKeys.list(false), { rooms: [room] });
		const done = markRoomRead(qc, room, 5);
		const list = qc.getQueryData<Schemas["RoomList"]>(roomKeys.list(false));
		expect(list?.rooms[0]?.unread).toBe(0);
		await done;
		const read = calls.find((u) => u.pathname.endsWith("/read"));
		expect(read?.pathname).toBe(`/api/v1/rooms/${ROOM}/read`);
	});

	it("已经读到这里且没有未读：不发请求", async () => {
		const qc = new QueryClient();
		await markRoomRead(qc, roomOf({ ownerReadSeq: 5, seq: 5 }), 5);
		expect(calls).toHaveLength(0);
	});
});

describe("useRealtimeRoomsSync", () => {
	it("rooms.changed 带 roomId：该房间、列表、它的行与白板失效；null：全部房间查询失效；room.message：补拉并让列表失效", async () => {
		const qc = seeded([1]);
		const spy = vi.spyOn(qc, "invalidateQueries");
		let changed: (id: string | undefined | null) => void = () => undefined;
		let message: (id: string, seq: number) => void = () => undefined;
		const client = {
			onRoomsChanged: (cb: typeof changed) => {
				changed = cb;
				return () => undefined;
			},
			onRoomMessage: (cb: typeof message) => {
				message = cb;
				return () => undefined;
			},
		};
		const wrapper = ({ children }: { children: ReactNode }) =>
			createElement(QueryClientProvider, { client: qc }, children);
		renderHook(() => useRealtimeRoomsSync(client), { wrapper });
		changed(ROOM);
		const keys = () => spy.mock.calls.map((c) => c[0]?.queryKey);
		expect(keys()).toEqual([
			roomKeys.room(ROOM),
			roomKeys.lists,
			roomKeys.messages(ROOM),
			roomKeys.board(ROOM),
			roomKeys.boardVersions(ROOM),
		]);
		spy.mockClear();
		changed(null);
		expect(keys()).toEqual([roomKeys.all]);
		spy.mockClear();
		rows = [1, 2].map(line);
		message(ROOM, 2);
		expect(keys()).toEqual([roomKeys.room(ROOM), roomKeys.lists]);
		await vi.waitFor(() => expect(loaded(qc)).toEqual([2, 1]));
	});
});

describe("usePutRoomBoard", () => {
	function setup() {
		const qc = new QueryClient();
		const room = roomOf({ boardVersion: 3 });
		qc.setQueryData(roomKeys.room(ROOM), room);
		qc.setQueryData(roomKeys.list(false), { rooms: [room] });
		const spy = vi.spyOn(qc, "invalidateQueries");
		const wrapper = ({ children }: { children: ReactNode }) =>
			createElement(QueryClientProvider, { client: qc }, children);
		const { result } = renderHook(() => usePutRoomBoard(ROOM), { wrapper });
		const keys = () => spy.mock.calls.map((c) => c[0]?.queryKey);
		return { qc, result, keys };
	}

	it("写成功：白板缓存换成返回的版本，房间（单项与列表）的 boardVersion 跟上，版本列表失效", async () => {
		boardReply = () =>
			Response.json({
				version: 4,
				text: "结论",
				authorKind: "owner",
				updatedAt: 1,
			} satisfies Schemas["RoomBoard"]);
		const { qc, result, keys } = setup();
		await result.current.mutateAsync({ text: "结论", baseVersion: 3 });
		expect(qc.getQueryData(roomKeys.board(ROOM))).toMatchObject({
			version: 4,
			text: "结论",
		});
		expect(qc.getQueryData<Room>(roomKeys.room(ROOM))?.boardVersion).toBe(4);
		expect(
			qc.getQueryData<Schemas["RoomList"]>(roomKeys.list(false))?.rooms[0]
				?.boardVersion,
		).toBe(4);
		expect(keys()).toContainEqual(roomKeys.boardVersions(ROOM));
	});

	it("409 board_conflict：白板与版本列表失效（好基于最新版继续），房间缓存不动", async () => {
		boardReply = () =>
			Response.json(
				{ code: "board_conflict", message: "白板已被更新" },
				{ status: 409 },
			);
		const { qc, result, keys } = setup();
		await expect(
			result.current.mutateAsync({ text: "草稿", baseVersion: 3 }),
		).rejects.toMatchObject({ status: 409, code: "board_conflict" });
		expect(keys()).toEqual([
			roomKeys.board(ROOM),
			roomKeys.boardVersions(ROOM),
		]);
		expect(qc.getQueryData<Room>(roomKeys.room(ROOM))?.boardVersion).toBe(3);
	});
});
