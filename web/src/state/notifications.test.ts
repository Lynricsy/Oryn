import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import i18n from "../i18n";
import { host, type MobileHost } from "../lib/host";
import {
	type AppNotification,
	notificationHref,
	notificationsStore,
	notificationTag,
	notificationText,
	readTargetOf,
	setNotificationNavigator,
	TOAST_MS,
	watchThread,
} from "./notifications";
import { indexStore } from "./stores";

const TID = "T-0193a1b2-0000-7000-8000-0000000000n1";

function note(p: Partial<AppNotification> = {}): AppNotification {
	return {
		id: `ntf_${Math.random()}`,
		kind: "done",
		threadId: TID,
		title: "线程",
		body: "",
		url: `/t/${TID}`,
		createdAt: 1,
		deliveries: [],
		...p,
	};
}

class FakeNotification {
	static permission: NotificationPermission = "granted";
	static created: FakeNotification[] = [];
	onclick: (() => void) | null = null;
	closed = false;
	readonly title: string;
	readonly options: NotificationOptions;
	constructor(title: string, options: NotificationOptions) {
		this.title = title;
		this.options = options;
		FakeNotification.created.push(this);
	}
	close() {
		this.closed = true;
	}
}

let visibility: DocumentVisibilityState;

/** 推进微任务直到条件成立（请求经 openapi-fetch 的中间件后才真正调用 fetch）。 */
async function until(cond: () => boolean) {
	for (let i = 0; i < 100 && !cond(); i++) await Promise.resolve();
}

beforeEach(() => {
	vi.useFakeTimers();
	visibility = "visible";
	vi.spyOn(document, "visibilityState", "get").mockImplementation(
		() => visibility,
	);
	FakeNotification.permission = "granted";
	FakeNotification.created = [];
	vi.stubGlobal("Notification", FakeNotification);
	history.replaceState(null, "", "/");
	notificationsStore.setState({
		items: [],
		unread: 0,
		toasts: [],
		loaded: false,
		pushActive: false,
	});
});

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

const s = () => notificationsStore.getState();

describe("通知 store", () => {
	it("额度核实后静默替换当前通知，保留首次倒计时；未缓存的旧提醒不响也不计数", () => {
		const pending = note({ kind: "error", title: "原任务" });
		s().onNotification(pending);
		vi.advanceTimersByTime(TOAST_MS - 1);
		const updated = {
			...pending,
			silentUpdate: true,
			title: "同组任务",
			recovery: {
				phase: "waiting",
				reason: "quota",
				provider: "lab",
				providerName: "Lab",
				count: 2,
				resumeAt: 12345,
				tasks: [
					{ threadId: TID, title: "原任务" },
					{ threadId: "other", title: "另一个任务" },
				],
			},
		};
		s().onNotification(updated);
		expect(s().items).toEqual([updated]);
		expect(s().toasts).toEqual([updated]);
		expect(s().unread).toBe(1);
		vi.advanceTimersByTime(1);
		expect(s().toasts).toEqual([]);
		visibility = "hidden";
		s().onNotification({ ...updated, id: "old" });
		s().onNotification(updated);
		expect(FakeNotification.created).toEqual([]);
		expect(s().items).toEqual([updated]);
		expect(s().unread).toBe(1);
	});
	it("先收着的不计时；放出来时已读的不再弹，其余从那时起算", () => {
		s().onNotification(note({ id: "a", threadId: "T-a" }));
		s().holdToasts(true);
		s().onNotification(note({ id: "b", threadId: "T-b" }));
		vi.advanceTimersByTime(TOAST_MS * 3);
		expect(s().toasts.map((n) => n.id)).toEqual(["a", "b"]);
		s().onRead({ threadId: "T-a" });
		s().holdToasts(false);
		expect(s().toasts.map((n) => n.id)).toEqual(["b"]);
		vi.advanceTimersByTime(TOAST_MS - 1);
		expect(s().toasts).toHaveLength(1);
		vi.advanceTimersByTime(1);
		expect(s().toasts).toEqual([]);
	});

	it("页面可见：进列表、未读 +1、弹 toast，6s 后自动消失", () => {
		const n = note();
		s().onNotification(n);
		expect(s().items).toEqual([n]);
		expect(s().unread).toBe(1);
		expect(s().toasts).toEqual([n]);
		vi.advanceTimersByTime(TOAST_MS);
		expect(s().toasts).toEqual([]);
		expect(FakeNotification.created).toHaveLength(0);
	});

	it("同一条再来：原位换上选项和原文，不弹、不加未读、不改次序，已读的还是已读", () => {
		const bare = note({ kind: "input" });
		const later = note();
		s().onNotification(bare);
		s().onNotification(later);
		notificationsStore.setState({
			items: s().items.map((n) => (n.id === bare.id ? { ...n, readAt: 7 } : n)),
			unread: 1,
			toasts: [],
		});
		const quickAnswer = { question: "发不发？", options: [], ask: true };
		const request = { type: "extension_ui_request", id: "r" };
		for (const seen of ["visible", "hidden"] as const) {
			visibility = seen;
			s().onNotification({ ...bare, quickAnswer, request });
		}
		expect(s().items).toEqual([
			later,
			{ ...bare, quickAnswer, request, readAt: 7 },
		]);
		expect(s().unread).toBe(1);
		expect(s().toasts).toEqual([]);
		expect(FakeNotification.created).toHaveLength(0);
	});

	it("同一条再来：已经答完、撤掉的不会又出现；这台刚答过的仍记着答过", () => {
		const done = note({ kind: "input" });
		const mine = note({ kind: "input" });
		s().onNotification(done);
		s().onNotification(mine);
		s().onResolved([done.id], 5);
		s().onResolved([mine.id], { localAnswerFor: 9 });
		const quickAnswer = { question: "发不发？", options: [], ask: true };
		s().onNotification({ ...done, quickAnswer });
		s().onNotification({ ...mine, quickAnswer });
		expect(s().items.find((n) => n.id === done.id)).toMatchObject({
			resolvedAt: 5,
			quickAnswer: undefined,
		});
		expect(s().items.find((n) => n.id === mine.id)).toMatchObject({
			localAnswerFor: 9,
		});
	});

	it("到达时已读（静音线程的待答请求）：只进列表，前台不弹 toast、后台不弹系统通知", () => {
		const a = note({ kind: "input", readAt: 1 });
		s().onNotification(a);
		visibility = "hidden";
		const b = note({ kind: "input", readAt: 1 });
		s().onNotification(b);
		expect(s().items).toEqual([b, a]);
		expect(s().unread).toBe(0);
		expect(s().toasts).toEqual([]);
		expect(FakeNotification.created).toHaveLength(0);
	});

	it("提问卡：点开带上包含的卡；答完或撤回后，还没消失的提示一并收掉", () => {
		const n = note({ kind: "input", questionIds: ["oqs_1", "oqs_2"] });
		expect(notificationHref(n)).toBe(`${n.url}?question=oqs_1,oqs_2`);
		s().onNotification(n);
		expect(s().toasts).toHaveLength(1);
		s().onResolved([n.id], 1);
		expect(s().toasts).toEqual([]);
	});

	it("正停在该线程页时不弹 toast（仍计入未读）", () => {
		history.replaceState(null, "", `/t/${TID}`);
		s().onNotification(note());
		expect(s().toasts).toEqual([]);
		expect(s().unread).toBe(1);
	});

	it("线程正开在对话旁边时不弹 toast（仍计入未读），关掉后照弹", () => {
		let inView = true;
		const close = watchThread(TID, () => inView);
		s().onNotification(note());
		expect(s().toasts).toEqual([]);
		expect(s().unread).toBe(1);
		// 侧栏收起，还没关
		inView = false;
		s().onNotification(note());
		expect(s().toasts).toHaveLength(1);
		inView = true;
		close();
		s().onNotification(note());
		expect(s().toasts).toHaveLength(2);
	});

	it("线程开在对话旁边，但标签页在后台：系统通知照发", () => {
		const close = watchThread(TID, () => true);
		visibility = "hidden";
		s().onNotification(note());
		close();
		expect(FakeNotification.created).toHaveLength(1);
	});

	it("正停在该助手对话页 /assistant/<id> 时同样不弹 toast；停在别的对话上照弹（M19）", () => {
		history.replaceState(null, "", `/assistant/${TID}`);
		s().onNotification(note());
		expect(s().toasts).toEqual([]);
		history.replaceState(null, "", "/assistant/T-other");
		s().onNotification(note({ id: "b" }));
		expect(s().toasts.map((n) => n.id)).toEqual(["b"]);
		expect(s().unread).toBe(2);
	});

	it("正停在专职 Bot 主线的落地页 /assistant/b/<botId> 时不弹该主线的 toast；别的 Bot 的照弹（M44）", () => {
		indexStore.getState().setAll(
			[
				{
					id: TID,
					title: "Main",
					kind: "assistant",
					main: true,
					botId: "bot_r",
				} as Thread,
			],
			1,
		);
		try {
			history.replaceState(null, "", "/assistant/b/bot_r");
			s().onNotification(note());
			expect(s().toasts).toEqual([]);
			// 服务端直接给落地页地址时同样认得
			s().onNotification(
				note({ id: "b", threadId: "T-x", url: "/assistant/b/bot_r" }),
			);
			expect(s().toasts).toEqual([]);
			history.replaceState(null, "", "/assistant/b/bot_other");
			s().onNotification(note({ id: "c" }));
			expect(s().toasts.map((n) => n.id)).toEqual(["c"]);
		} finally {
			indexStore.getState().setAll([], 0);
		}
	});

	it("没有线程的房间通知：正停在该房间页时不弹 toast，别的房间照弹（M46）", () => {
		const room = (id: string, roomId: string) =>
			note({ id, threadId: undefined, url: `/assistant/rooms/${roomId}` });
		history.replaceState(null, "", "/assistant/rooms/room_A");
		s().onNotification(room("a", "room_A"));
		expect(s().toasts).toEqual([]);
		s().onNotification(room("b", "room_B"));
		expect(s().toasts.map((n) => n.id)).toEqual(["b"]);
		expect(s().unread).toBe(2);
	});

	it("同一条通知重复到达只算一次", () => {
		const n = note();
		s().onNotification(n);
		s().onNotification(n);
		expect(s().items).toHaveLength(1);
		expect(s().unread).toBe(1);
	});

	it("页面隐藏、已授权、本浏览器未订阅推送：弹系统通知，点击跳转", () => {
		visibility = "hidden";
		const navigate = vi.fn();
		const off = setNotificationNavigator(navigate);
		const focus = vi.spyOn(window, "focus").mockImplementation(() => {});
		s().onNotification(note({ kind: "input", body: "" }));
		expect(s().toasts).toEqual([]);
		const [sys] = FakeNotification.created;
		expect(sys?.title).toBe("线程");
		// 空正文用该 kind 的缺省文案
		expect(sys?.options).toEqual({
			body: "等待你的回答",
			tag: notificationTag({ threadId: TID, kind: "input" }),
		});
		expect(notificationTag({ threadId: TID, kind: "input" })).toBe(
			`oryn-${TID.slice(-12)}`,
		);
		sys?.onclick?.();
		expect(focus).toHaveBeenCalled();
		expect(navigate).toHaveBeenCalledWith(`/t/${TID}`);
		expect(sys?.closed).toBe(true);
		off();
	});

	it("本地系统通知按房间分组，不互相替换", () => {
		visibility = "hidden";
		for (const suffix of ["abcdefghijkl", "abcdefghijkl", "mnopqrstuvwx"]) {
			s().onNotification(
				note({ threadId: undefined, url: `/assistant/rooms/room_${suffix}` }),
			);
		}
		expect(FakeNotification.created.map((n) => n.options.tag)).toEqual([
			"oryn-room-abcdefghijkl",
			"oryn-room-abcdefghijkl",
			"oryn-room-mnopqrstuvwx",
		]);
	});

	it("应用路由卸载后点击已发出的系统通知仍能打开落点", () => {
		visibility = "hidden";
		vi.spyOn(window, "focus").mockImplementation(() => {});
		const navigate = vi.fn();
		const off = setNotificationNavigator(navigate);
		s().onNotification(note({ url: "/#latest" }));
		off();
		FakeNotification.created.at(-1)?.onclick?.();
		expect(navigate).not.toHaveBeenCalled();
		expect(location.hash).toBe("#latest");
	});

	it("页面隐藏但已有推送订阅：交给 service worker，页面不弹", () => {
		visibility = "hidden";
		s().setPushActive(true);
		s().onNotification(note());
		expect(FakeNotification.created).toHaveLength(0);
		expect(s().unread).toBe(1);
	});

	it("页面隐藏且没有通知权限：什么都不弹", () => {
		visibility = "hidden";
		FakeNotification.permission = "default";
		s().onNotification(note());
		expect(FakeNotification.created).toHaveLength(0);
		expect(s().toasts).toEqual([]);
	});

	it("notifications.read：按线程或全部清未读与 toast", () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(() => new Promise<Response>(() => {})),
		);
		const other = "T-0193a1b2-0000-7000-8000-0000000000n2";
		s().onNotification(note({ id: "a" }));
		s().onNotification(note({ id: "b", threadId: other, url: `/t/${other}` }));
		expect(s().unread).toBe(2);
		s().onRead({ threadId: TID });
		expect(s().unread).toBe(1);
		expect(s().items.find((n) => n.id === "a")?.readAt).toBeDefined();
		expect(s().items.find((n) => n.id === "b")?.readAt).toBeUndefined();
		expect(s().toasts.map((n) => n.id)).toEqual(["b"]);
		s().onRead();
		expect(s().unread).toBe(0);
		expect(s().toasts).toEqual([]);
	});

	it("markRead：乐观清零并 POST notifications/read，之后重新取权威未读数", async () => {
		const fetch = vi.fn(async (req: Request) =>
			new URL(req.url).pathname === "/api/v1/notifications/read"
				? new Response(null, { status: 204 })
				: Response.json({ notifications: [], unread: 0 }),
		);
		vi.stubGlobal("fetch", fetch);
		s().onNotification(note());
		await s().markRead({ threadId: TID });
		expect(s().unread).toBe(0);
		const reqs = fetch.mock.calls.map((c) => (c as unknown as [Request])[0]);
		const req = reqs[0] as Request;
		expect(new URL(req.url).pathname).toBe("/api/v1/notifications/read");
		expect(req.headers.get("X-Oryn-CSRF")).toBe("1");
		expect(await req.json()).toEqual({ threadId: TID });
		expect(reqs.map((r) => `${r.method} ${new URL(r.url).pathname}`)).toEqual([
			"POST /api/v1/notifications/read",
			"GET /api/v1/notifications",
		]);
	});

	it("按线程已读：本地最近 50 条之外还有该线程的未读时，以服务端的总数为准", async () => {
		// 同一线程 60 条未读，本地只持有最近 50 条
		const local = Array.from({ length: 50 }, (_, i) => note({ id: `n${i}` }));
		notificationsStore.setState({ items: local, unread: 60 });
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json({
					notifications: local.map((n) => ({ ...n, readAt: 5 })),
					unread: 0,
				}),
			),
		);
		s().onRead({ threadId: TID });
		await vi.waitFor(() => expect(s().unread).toBe(0));
	});

	it("load 期间经 WS 到达的通知并入结果，不被较早的应答覆盖", async () => {
		let respond: (r: Response) => void = () => {};
		const old = note({ id: "old" });
		let asked = false;
		const fetch = vi.fn(
			() =>
				new Promise<Response>((r) => {
					asked = true;
					respond = r;
				}),
		);
		vi.stubGlobal("fetch", fetch);
		const pending = s().load();
		await until(() => asked);
		s().onNotification(note({ id: "live" }));
		respond(Response.json({ notifications: [old], unread: 3 }));
		await pending;
		expect(s().items.map((n) => n.id)).toEqual(["live", "old"]);
		expect(s().unread).toBe(4);
	});

	it("连续刷新通知：较早请求迟到不覆盖最新列表与未读数", async () => {
		const responses: ((r: Response) => void)[] = [];
		vi.stubGlobal(
			"fetch",
			() => new Promise<Response>((resolve) => responses.push(resolve)),
		);
		const first = s().load();
		await until(() => responses.length === 1);
		const second = s().load();
		await until(() => responses.length === 2);
		const latest = note({ id: "latest" });
		responses[1]?.(Response.json({ notifications: [latest], unread: 1 }));
		await second;
		responses[0]?.(Response.json({ notifications: [], unread: 0 }));
		await first;
		expect(s()).toMatchObject({ items: [latest], unread: 1 });
	});

	it("load 期间又有已读：丢弃可能过期的应答，再取一次", async () => {
		const answers = [
			{ notifications: [note({ id: "a" })], unread: 9 },
			{ notifications: [note({ id: "a", readAt: 1 })], unread: 0 },
		];
		const resolvers: ((r: Response) => void)[] = [];
		vi.stubGlobal(
			"fetch",
			vi.fn(
				() =>
					new Promise<Response>((r) => {
						resolvers.push(r);
					}),
			),
		);
		const pending = s().load();
		await until(() => resolvers.length === 1);
		s().onRead();
		resolvers[0]?.(Response.json(answers[0]));
		await until(() => resolvers.length === 2);
		expect(resolvers).toHaveLength(2);
		resolvers[1]?.(Response.json(answers[1]));
		await pending;
		expect(s().unread).toBe(0);
	});

	it("load 期间同一条补上了原文：不被更早的应答盖回去，再取一次", async () => {
		const bare = note({ kind: "input" });
		const request = { type: "extension_ui_request", id: "r" };
		s().onNotification(bare);
		const resolvers: ((r: Response) => void)[] = [];
		vi.stubGlobal(
			"fetch",
			vi.fn(
				() =>
					new Promise<Response>((r) => {
						resolvers.push(r);
					}),
			),
		);
		const pending = s().load();
		await until(() => resolvers.length === 1);
		s().onNotification({ ...bare, request });
		resolvers[0]?.(Response.json({ notifications: [bare], unread: 1 }));
		await until(() => resolvers.length === 2);
		expect(s().items[0]?.request).toEqual(request);
		resolvers[1]?.(
			Response.json({ notifications: [{ ...bare, request }], unread: 1 }),
		);
		await pending;
		expect(s().items[0]?.request).toEqual(request);
	});

	it("load：取最近 50 条与未读数", async () => {
		const n = note();
		const fetch = vi.fn(async () =>
			Response.json({ notifications: [n], unread: 7 }),
		);
		vi.stubGlobal("fetch", fetch);
		await s().load();
		const req = (fetch.mock.calls[0] as unknown as [Request])[0];
		expect(new URL(req.url).search).toBe("?limit=50");
		expect(s()).toMatchObject({ items: [n], unread: 7, loaded: true });
	});

	it("markRead({id})：请求体只有 id，只清这一条（别的未读与 toast 保留）", async () => {
		const fetch = vi.fn(async (req: Request) =>
			new URL(req.url).pathname === "/api/v1/notifications/read"
				? new Response(null, { status: 204 })
				: new Promise<Response>(() => {}),
		);
		vi.stubGlobal("fetch", fetch);
		const nothread = { threadId: undefined };
		s().onNotification(
			note({ ...nothread, id: "bud", kind: "budget", url: "/stats/usage" }),
		);
		s().onNotification(
			note({
				...nothread,
				id: "sch",
				kind: "error",
				url: "/settings/automations",
			}),
		);
		s().onNotification(note({ id: "thr" }));
		void s().markRead({ id: "bud" });
		expect(s().unread).toBe(2);
		expect(s().items.find((n) => n.id === "bud")?.readAt).toBeDefined();
		expect(s().items.find((n) => n.id === "sch")?.readAt).toBeUndefined();
		expect(s().items.find((n) => n.id === "thr")?.readAt).toBeUndefined();
		expect(s().toasts.map((n) => n.id)).toEqual(["sch", "thr"]);
		await until(() => fetch.mock.calls.length > 0);
		const req = (fetch.mock.calls[0] as unknown as [Request])[0];
		expect(new URL(req.url).pathname).toBe("/api/v1/notifications/read");
		expect(await req.json()).toEqual({ id: "bud" });
	});

	it("onRead({id})：只影响这一条，随后重新 load", async () => {
		const fetch = vi.fn(() => new Promise<Response>(() => {}));
		vi.stubGlobal("fetch", fetch);
		s().onNotification(note({ id: "x", threadId: undefined, kind: "budget" }));
		s().onNotification(note({ id: "y", threadId: undefined, kind: "budget" }));
		s().onRead({ id: "x" });
		expect(s().unread).toBe(1);
		expect(s().items.find((n) => n.id === "y")?.readAt).toBeUndefined();
		await until(() => fetch.mock.calls.length > 0);
		const req = (fetch.mock.calls[0] as unknown as [Request])[0];
		expect(`${req.method} ${new URL(req.url).pathname}`).toBe(
			"GET /api/v1/notifications",
		);
	});

	it("readTargetOf：有线程 → {threadId}；没有线程 → {id}", () => {
		expect(readTargetOf({ id: "n1", threadId: TID })).toEqual({
			threadId: TID,
		});
		expect(readTargetOf({ id: "n1" })).toEqual({ id: "n1" });
	});

	it("notificationTag：线程 id 末 12 位 / oryn-budget / oryn-automations", () => {
		expect(notificationTag({ threadId: TID, kind: "done" })).toBe(
			`oryn-${TID.slice(-12)}`,
		);
		expect(notificationTag({ kind: "budget" })).toBe("oryn-budget");
		expect(notificationTag({ kind: "error" })).toBe("oryn-automations");
	});

	it("守门人请求：正文的英文开头按界面语言写", () => {
		expect(
			notificationText(
				{
					kind: "input",
					title: "发周报",
					body: "The bot wants to act outside Oryn: Email the report New address.",
				},
				i18n.t,
			),
		).toEqual({
			title: "发周报",
			body: "想在 Oryn 外操作：Email the report New address.",
		});
	});

	it("不认识的 kind：正文回落为空串，不抛错", () => {
		expect(
			notificationText(
				{ kind: "whatever" as AppNotification["kind"], title: "X", body: "" },
				i18n.t,
			),
		).toEqual({ title: "X", body: "" });
	});

	describe("markRead 请求失败：撤回乐观已读并对账（WA1-07）", () => {
		/** POST notifications/read 一律 503；GET 列表按 `list` 应答（null = 也失败，如断网）。 */
		function stubServer(
			list: { notifications: AppNotification[]; unread: number } | null,
		) {
			vi.stubGlobal(
				"fetch",
				vi.fn(async (req: Request) => {
					const path = new URL(req.url).pathname;
					if (path === "/api/v1/notifications" && list)
						return Response.json(list);
					return Response.json(
						{ code: "unavailable", message: "unavailable" },
						{ status: 503 },
					);
				}),
			);
		}

		it("全部已读 POST 失败（列表也取不到）：未读数与条目恢复，调用方收到错误", async () => {
			s().onNotification(note({ id: "a" }));
			s().onNotification(note({ id: "b", threadId: undefined, url: "/stats" }));
			stubServer(null);
			await expect(s().markRead()).rejects.toThrow();
			// 本页不能停在 0：0 时「全部已读」被禁用，无从重试
			expect(s().unread).toBe(2);
			expect(
				s()
					.items.filter((n) => !n.readAt)
					.map((n) => n.id),
			).toEqual(["b", "a"]);
		});

		it("点开单条（有线程）POST 失败：按服务端权威状态对账，该条仍未读", async () => {
			const a = note({ id: "a" });
			s().onNotification(a);
			stubServer({ notifications: [a], unread: 1 });
			await expect(s().markRead({ threadId: TID })).rejects.toThrow();
			expect(s().unread).toBe(1);
			expect(s().items[0]?.readAt).toBeUndefined();
		});

		it("撤回只动本次标的条目：别的已读条目保持已读", async () => {
			s().onNotification(note({ id: "old", readAt: 3 }));
			s().onNotification(note({ id: "x", threadId: undefined, url: "/stats" }));
			stubServer(null);
			await expect(s().markRead({ id: "x" })).rejects.toThrow();
			expect(s().items.find((n) => n.id === "old")?.readAt).toBe(3);
			expect(s().items.find((n) => n.id === "x")?.readAt).toBeUndefined();
			expect(s().unread).toBe(1);
		});
	});
});

describe("桌面壳里（M6）", () => {
	const h = host as { kind: "web" | "tauri" };
	let foreground: boolean;
	beforeEach(() => {
		h.kind = "tauri";
		foreground = true;
		vi.spyOn(host, "isForeground").mockImplementation(() => foreground);
	});
	afterEach(() => {
		h.kind = "web";
	});

	it("窗口不在前台：交给 host.notify（正文为空时用该 kind 的缺省文案），不构造 Notification", () => {
		const notify = vi.spyOn(host, "notify").mockImplementation(() => {});
		foreground = false;
		// 即使浏览器侧已授权、没有推送订阅，壳里也不走 Notification API
		const n = note({ kind: "input", title: "部署", body: "" });
		s().onNotification(n);
		expect(notify).toHaveBeenCalledWith({
			id: n.id,
			title: "部署",
			body: "等待你的回答",
			path: `/t/${TID}`,
			timestamp: n.createdAt,
			avatar: { kind: "thread" },
		});
		expect(s().toasts).toEqual([]);
		expect(s().unread).toBe(1);
	});

	it("窗口在前台：照常弹 toast，不发系统通知", () => {
		const notify = vi.spyOn(host, "notify").mockImplementation(() => {});
		s().onNotification(note());
		expect(s().toasts).toHaveLength(1);
		expect(notify).not.toHaveBeenCalled();
		expect(FakeNotification.created).toHaveLength(0);
	});
});

describe("移动壳里：已读时清掉通知中心的系统通知", () => {
	const h = host as { mobile: MobileHost | null };
	const clearNotifications = vi.fn();
	beforeEach(() => {
		vi.stubGlobal(
			"fetch",
			vi.fn(() => new Promise<Response>(() => {})),
		);
		h.mobile = { clearNotifications } as unknown as MobileHost;
	});
	afterEach(() => {
		h.mobile = null;
		clearNotifications.mockReset();
	});

	it("线程已读只清该线程，全部已读清全部，单条（无线程）不清", () => {
		s().onRead({ threadId: TID });
		s().onRead();
		s().onRead({ id: "x" });
		expect(clearNotifications.mock.calls).toEqual([[TID], []]);
	});
});
