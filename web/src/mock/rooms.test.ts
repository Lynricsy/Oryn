/**
 * mock 的群聊房间（M46）：列表与归档筛选、建房间校验与系统行、主人发言后成员「思考」再回帖并广播事件、
 * 行的 seq 游标分页、已读、Bot 归档时成员离席（经 MockServer 联动）。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas } from "../api/client";
import { M44_IDS, M46_IDS } from "./fixtures";
import { MockRooms } from "./rooms";
import { MockServer } from "./server";

type Json = Record<string, unknown>;

let sent: Json[];
let rooms: MockRooms;

const NAMES: Record<string, string> = {
	[M44_IDS.primary]: "全局助手",
	[M44_IDS.researcher]: "研究员",
	[M46_IDS.writer]: "写手",
	[M46_IDS.ops]: "运维",
};

beforeEach(() => {
	vi.useFakeTimers();
	sent = [];
	rooms = new MockRooms({
		broadcast: (m) => sent.push(m),
		botState: (id) =>
			id === M46_IDS.ops ? "archived" : NAMES[id] ? "ok" : undefined,
		botName: (id) => NAMES[id] ?? id,
		replyDelayMs: 100,
	});
});

afterEach(() => {
	vi.useRealTimers();
});

async function call<T>(
	method: string,
	path: string,
	body?: unknown,
): Promise<{ status: number; body: T }> {
	const req = new Request(`http://localhost/api/v1/${path}`, {
		method,
		...(body === undefined
			? {}
			: {
					body: JSON.stringify(body),
					headers: { "content-type": "application/json" },
				}),
	});
	const res = await rooms.handle(req, path.split("?")[0] ?? "", method);
	if (!res) throw new Error(`${method} ${path} 没有处理`);
	const text = await res.text();
	return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
}

describe("MockRooms", () => {
	it("列表缺省只列未归档的、最近活跃的在前；archived=true 只列已归档的", async () => {
		const open = await call<Schemas["RoomList"]>("GET", "rooms");
		expect(open.body.rooms.map((r) => r.id)).toEqual([
			M46_IDS.launch,
			M46_IDS.left,
			M46_IDS.empty,
		]);
		const launch = open.body.rooms[0];
		expect(launch?.unread).toBe(1);
		expect(launch?.members.filter((m) => m.working)).toHaveLength(2);
		const archived = await call<Schemas["RoomList"]>(
			"GET",
			"rooms?archived=true",
		);
		expect(archived.body.rooms.map((r) => r.id)).toEqual([M46_IDS.archived]);
	});

	it("建房间：成员 2–6 个、不能有已归档的 Bot；建好写系统行并推事件", async () => {
		expect(
			(await call("POST", "rooms", { name: "x", botIds: [M44_IDS.primary] }))
				.status,
		).toBe(400);
		const archived = await call<{ code: string }>("POST", "rooms", {
			name: "x",
			botIds: [M44_IDS.primary, M46_IDS.ops],
		});
		expect(archived.body.code).toBe("bot_archived");
		const ok = await call<Schemas["Room"]>("POST", "rooms", {
			name: " 新房间 ",
			botIds: [M44_IDS.primary, M46_IDS.writer, M46_IDS.writer],
		});
		expect(ok.status).toBe(201);
		expect(ok.body.name).toBe("新房间");
		expect(ok.body.members).toHaveLength(2);
		expect(ok.body.lastMessage?.text).toBe(
			"主人创建了房间，成员：全局助手、写手",
		);
		expect(ok.body.unread).toBe(0);
		expect(sent.map((m) => m.type)).toEqual(["room.message", "rooms.changed"]);
	});

	it("行从新到旧按 seq 游标分页", async () => {
		const first = await call<Schemas["RoomMessagePage"]>(
			"GET",
			`rooms/${M46_IDS.launch}/messages?limit=4`,
		);
		expect(first.body.items.map((m) => m.seq)).toEqual([8, 7, 6, 5]);
		expect(first.body.nextCursor).toBe(5);
		const second = await call<Schemas["RoomMessagePage"]>(
			"GET",
			`rooms/${M46_IDS.launch}/messages?limit=10&cursor=5`,
		);
		expect(second.body.items.map((m) => m.seq)).toEqual([4, 3, 2, 1]);
		expect(second.body.nextCursor).toBeUndefined();
	});

	it("主人 @ 一个成员：它先在想，稍后回一帖（回复主人那一行），各推事件", async () => {
		const posted = await call<Schemas["RoomMessage"]>(
			"POST",
			`rooms/${M46_IDS.empty}/messages`,
			{ text: "@写手 起个标题" },
		);
		expect(posted.status).toBe(201);
		expect(posted.body.authorKind).toBe("owner");
		const during = await call<Schemas["Room"]>("GET", `rooms/${M46_IDS.empty}`);
		expect(
			during.body.members.filter((m) => m.working).map((m) => m.botId),
		).toEqual([M46_IDS.writer]);
		sent = [];
		await vi.advanceTimersByTimeAsync(150);
		const after = await call<Schemas["Room"]>("GET", `rooms/${M46_IDS.empty}`);
		expect(after.body.members.some((m) => m.working)).toBe(false);
		expect(after.body.lastMessage).toMatchObject({
			authorKind: "bot",
			botId: M46_IDS.writer,
			replyToSeq: posted.body.seq,
		});
		expect(after.body.unread).toBe(1);
		expect(sent).toEqual([
			{ type: "room.message", roomId: M46_IDS.empty, seq: posted.body.seq + 1 },
			{ type: "rooms.changed", roomId: M46_IDS.empty },
		]);
	});

	it("活跃成员不足 2 个：照样写入，不叫醒任何人；归档的房间不能发言", async () => {
		await call("POST", `rooms/${M46_IDS.left}/messages`, { text: "在吗" });
		const left = await call<Schemas["Room"]>("GET", `rooms/${M46_IDS.left}`);
		expect(left.body.members.some((m) => m.working)).toBe(false);
		const archived = await call<{ code: string }>(
			"POST",
			`rooms/${M46_IDS.archived}/messages`,
			{ text: "在吗" },
		);
		expect(archived.status).toBe(409);
		expect(archived.body.code).toBe("room_archived");
	});

	it("已读只增不减，推进了才推 rooms.changed", async () => {
		const res = await call("POST", `rooms/${M46_IDS.launch}/read`, {
			seq: 8,
		});
		expect(res.status).toBe(204);
		const room = await call<Schemas["Room"]>("GET", `rooms/${M46_IDS.launch}`);
		expect(room.body.unread).toBe(0);
		expect(sent).toEqual([{ type: "rooms.changed", roomId: M46_IDS.launch }]);
		await call("POST", `rooms/${M46_IDS.launch}/read`, { seq: 3 });
		expect(sent).toHaveLength(1);
	});
});

describe("MockServer：Bot 归档联动房间成员", () => {
	it("归档写手：它所在房间里离席并写系统行；取消归档后回来", async () => {
		vi.useRealTimers();
		const server = new MockServer();
		const req = (method: string, path: string) =>
			server.handleFetch(
				new Request(`http://localhost/api/v1/${path}`, { method }),
			);
		await req("POST", `bots/${M46_IDS.writer}/archive`);
		const res = await req("GET", `rooms/${M46_IDS.launch}`);
		const room = (await res?.json()) as Schemas["Room"];
		expect(room.members.find((m) => m.botId === M46_IDS.writer)).toMatchObject({
			active: false,
			inactiveReason: "bot_archived",
			working: false,
		});
		expect(room.lastMessage?.text).toBe("写手 已归档，离开了房间");
		await req("POST", `bots/${M46_IDS.writer}/unarchive`);
		const back = (await (
			await req("GET", `rooms/${M46_IDS.launch}`)
		)?.json()) as Schemas["Room"];
		expect(back.members.find((m) => m.botId === M46_IDS.writer)?.active).toBe(
			true,
		);
	});
});
