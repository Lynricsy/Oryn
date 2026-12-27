/**
 * `public/sw.js`（手写、不经打包）在假的 `self` 上加载，逐个分支驱动 push / notificationclick / fetch。
 * 假窗口按是否装着应用接收器（`lib/push.ts`）应答 `oryn.probe` / `oryn.navigate`；
 * 没有接收器的窗口（匿名分享页、登录页）不应答。Cache Storage 与 `Response` 用内存替身（`test/intake-cache.ts`）。
 */
import { describe, expect, it, vi } from "vitest";
import SOURCE from "../../public/sw.js?raw";
import { FakeResponse, fakeCaches } from "../test/intake-cache";

interface FakeWindow {
	url: string;
	focused: boolean;
	focus: ReturnType<typeof vi.fn>;
	postMessage: ReturnType<typeof vi.fn>;
	/** 收到的消息类型 */
	got: string[];
}

type Handler = (event: Record<string, unknown>) => void;

function loadWorker({
	windows = [] as FakeWindow[],
	userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0 Safari/537.36",
	language = "en-US",
	maxActions = 2,
	shown = [] as unknown[],
	fetchStatus = 200 as number | Error,
	fetchImpl = undefined as (() => Promise<unknown>) | undefined,
	live = false,
	caches = fakeCaches(),
} = {}) {
	const handlers = new Map<string, Handler>();
	// live：通知中心按 tag 保存最近一条（同 tag 后到的替换先到的），getNotifications 读它
	const center = new Map<string, Record<string, unknown>>();
	const self = {
		location: { origin: "https://oryn.test" },
		navigator: { userAgent, language },
		Notification: { maxActions },
		addEventListener: (type: string, fn: Handler) => handlers.set(type, fn),
		skipWaiting: vi.fn(),
		clients: {
			claim: vi.fn(async () => {}),
			matchAll: vi.fn(async () => windows),
			openWindow: vi.fn(async () => null),
		},
		registration: {
			showNotification: vi.fn(
				async (title: string, opts: Record<string, unknown>) => {
					if (live) center.set(String(opts.tag), { title, ...opts });
				},
			),
			getNotifications: vi.fn(async ({ tag }: { tag: string }) =>
				live ? [...center.values()].filter((n) => n.tag === tag) : shown,
			),
		},
		fetch: vi.fn(async () => {
			if (fetchImpl) return fetchImpl();
			if (fetchStatus instanceof Error) throw fetchStatus;
			return {
				ok: fetchStatus < 300,
				status: fetchStatus,
				json: async () => ({}),
			};
		}),
		caches,
		crypto: globalThis.crypto,
	};
	new Function("self", "Response", SOURCE)(self, FakeResponse);
	/** 派发事件并等 `waitUntil` 里的 promise 落地。 */
	const dispatch = async (type: string, event: Record<string, unknown>) => {
		let pending: Promise<unknown> = Promise.resolve();
		handlers.get(type)?.({
			...event,
			waitUntil: (p: Promise<unknown>) => {
				pending = p;
			},
		});
		await pending;
	};
	/** 派发 fetch 事件；处理器没有调 `respondWith` 时为 undefined。 */
	const fetchEvent = async (request: Record<string, unknown>) => {
		let responded: Promise<FakeResponse> | undefined;
		handlers.get("fetch")?.({
			request,
			respondWith: (p: Promise<FakeResponse>) => {
				responded = p;
			},
		});
		return responded ? await responded : undefined;
	};
	return { self, dispatch, center, fetchEvent };
}

/**
 * `app`：装着应用接收器，探询时应答 `{app: true, toasts}`；`ackNavigate=false` 模拟页面收到跳转却没应答（已卸载）。
 * 不给 `app` = 匿名分享页 / 登录页：什么都不应答。
 */
function win(
	focused: boolean,
	{
		url = "https://oryn.test/",
		app,
		ackNavigate = true,
	}: { url?: string; app?: { toasts: boolean }; ackNavigate?: boolean } = {},
): FakeWindow {
	const got: string[] = [];
	return {
		url,
		focused,
		got,
		focus: vi.fn(async () => {}),
		postMessage: vi.fn((msg: { type: string }, ports: MessagePort[] = []) => {
			got.push(msg.type);
			if (!app) return;
			if (msg.type === "oryn.probe")
				ports[0]?.postMessage({ app: true, toasts: app.toasts });
			if (msg.type === "oryn.navigate" && ackNavigate)
				ports[0]?.postMessage({ ok: true });
		}),
	};
}

const appWin = (focused: boolean, toasts = true) =>
	win(focused, { url: "https://oryn.test/t/T-1", app: { toasts } });
const shareWin = (focused: boolean) =>
	win(focused, { url: "https://oryn.test/s/0123456789abcdef0123456789abcdef" });

const PAYLOAD = {
	v: 1,
	id: "ntf_1",
	kind: "done",
	title: "t",
	body: "b",
	url: "/t/x",
	tag: "oryn-x",
};
const push = { data: { json: () => PAYLOAD } };

describe("service worker", () => {
	it("install / activate：立即接管", async () => {
		const { self, dispatch } = loadWorker();
		await dispatch("install", {});
		await dispatch("activate", {});
		expect(self.skipWaiting).toHaveBeenCalled();
		expect(self.clients.claim).toHaveBeenCalled();
	});

	it("聚焦的应用窗口确认会自己弹站内提示：不弹系统通知", async () => {
		const { self, dispatch } = loadWorker({ windows: [appWin(true)] });
		await dispatch("push", push);
		expect(self.registration.showNotification).not.toHaveBeenCalled();
	});

	it("只聚焦着匿名分享页（没有通知接收器）：照样弹系统通知", async () => {
		const share = shareWin(true);
		const { self, dispatch } = loadWorker({ windows: [share, appWin(false)] });
		await dispatch("push", push);
		expect(share.got).toEqual(["oryn.probe"]);
		expect(self.registration.showNotification).toHaveBeenCalledTimes(1);
	});

	it("聚焦的应用窗口此刻弹不了站内提示（实时连接断开）：弹系统通知", async () => {
		const { self, dispatch } = loadWorker({ windows: [appWin(true, false)] });
		await dispatch("push", push);
		expect(self.registration.showNotification).toHaveBeenCalledTimes(1);
	});

	it("没有聚焦的窗口：按载荷显示通知", async () => {
		const { self, dispatch } = loadWorker({ windows: [appWin(false)] });
		await dispatch("push", push);
		expect(self.registration.showNotification).toHaveBeenCalledWith("t", {
			body: "b",
			tag: "oryn-x",
			data: { url: "/t/x", id: "ntf_1", actions: [] },
			icon: "/icon-192.png",
			badge: "/icon-192.png",
		});
	});

	it("Safari 即使有聚焦的应用窗口也必须显示（否则会吊销订阅）；载荷缺字段时用缺省值", async () => {
		const { self, dispatch } = loadWorker({
			windows: [appWin(true)],
			userAgent:
				"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15",
		});
		await dispatch("push", { data: null });
		expect(self.registration.showNotification).toHaveBeenCalledWith("Oryn", {
			body: "",
			tag: undefined,
			data: { url: "/", actions: [] },
			icon: "/icon-192.png",
			badge: "/icon-192.png",
		});
	});

	const click = { notification: { close: vi.fn(), data: { url: "/t/x" } } };
	const nextClick = {
		notification: { close: vi.fn(), data: { url: "/t/y" } },
	};

	it("点击通知：没有窗口时打开新窗口", async () => {
		const { self, dispatch } = loadWorker();
		const notification = { close: vi.fn(), data: { url: "/t/x" } };
		await dispatch("notificationclick", { notification });
		expect(notification.close).toHaveBeenCalled();
		expect(self.clients.openWindow).toHaveBeenCalledWith("/t/x");
	});

	it("点击通知：无法枚举窗口也打开原目标", async () => {
		const { self, dispatch } = loadWorker();
		self.clients.matchAll.mockRejectedValueOnce(new TypeError("unavailable"));
		await dispatch("notificationclick", click);
		expect(self.clients.openWindow).toHaveBeenCalledWith("/t/x");
	});

	it("点击通知：跳过排在前面的分享页，让确认过的应用窗口站内跳转并聚焦", async () => {
		const share = shareWin(true);
		const app = appWin(false);
		const { self, dispatch } = loadWorker({ windows: [share, app] });
		await dispatch("notificationclick", click);
		expect(share.got).toEqual(["oryn.probe"]);
		expect(share.focus).not.toHaveBeenCalled();
		expect(app.got).toEqual(["oryn.probe", "oryn.navigate"]);
		expect(app.postMessage).toHaveBeenLastCalledWith(
			{ type: "oryn.navigate", url: "/t/x" },
			expect.any(Array),
		);
		expect(app.focus).toHaveBeenCalled();
		expect(self.clients.openWindow).not.toHaveBeenCalled();
	});

	it("点击通知：多个应用窗口时优先聚焦的那个", async () => {
		const a = appWin(false);
		const b = appWin(true);
		const { dispatch } = loadWorker({ windows: [a, b] });
		await dispatch("notificationclick", click);
		expect(b.got).toContain("oryn.navigate");
		expect(a.got).not.toContain("oryn.navigate");
	});

	it("点击通知：聚焦应用确认就跳转，不等低优先级分享页超时", async () => {
		const app = appWin(true);
		const { dispatch } = loadWorker({ windows: [shareWin(false), app] });
		vi.useFakeTimers();
		try {
			// 冻结探询的超时计时器，只有不依赖分享页的交付才能完成。
			await dispatch("notificationclick", click);
			expect(app.focus).toHaveBeenCalled();
		} finally {
			vi.runOnlyPendingTimers();
			vi.useRealTimers();
		}
	});

	it("点击通知：前一次探询晚回不能把窗口跳回旧线程", async () => {
		const app = appWin(true);
		const { self, dispatch } = loadWorker({ windows: [app] });
		const firstProbe = new Promise<MessagePort>((resolve) => {
			app.postMessage.mockImplementationOnce((_, [port]) => resolve(port));
		});
		const first = dispatch("notificationclick", click);
		const port = await firstProbe;
		await dispatch("notificationclick", nextClick);
		port.postMessage({ app: true, toasts: true });
		await first;
		expect(app.postMessage).toHaveBeenLastCalledWith(
			{ type: "oryn.navigate", url: "/t/y" },
			expect.any(Array),
		);
		expect(app.focus).toHaveBeenCalledTimes(1);
		expect(self.clients.openWindow).not.toHaveBeenCalled();
	});

	it("点击通知：前一次跳转未获确认，超时后也不能打开旧线程", async () => {
		const app = appWin(true);
		const { self, dispatch } = loadWorker({ windows: [app] });
		const firstNavigate = new Promise<void>((resolve) => {
			app.postMessage
				.mockImplementationOnce((_, [port]) => port.postMessage({ app: true }))
				.mockImplementationOnce(() => resolve());
		});
		const first = dispatch("notificationclick", click);
		await firstNavigate;
		await dispatch("notificationclick", nextClick);
		await first;
		expect(app.focus).toHaveBeenCalledTimes(1);
		expect(self.clients.openWindow).not.toHaveBeenCalled();
	});

	it("点击通知：确认跳转后窗口已关闭，聚焦失败则新开原目标", async () => {
		const app = appWin(true);
		app.focus.mockRejectedValueOnce(new TypeError("closed"));
		const { self, dispatch } = loadWorker({ windows: [app] });
		await dispatch("notificationclick", click);
		expect(self.clients.openWindow).toHaveBeenCalledWith("/t/x");
	});

	it("点击通知：旧窗口聚焦失败晚于下一次点击，不再补开旧目标", async () => {
		const app = appWin(true);
		const { self, dispatch } = loadWorker({ windows: [app] });
		app.focus.mockImplementationOnce(async () => {
			await dispatch("notificationclick", nextClick);
			throw new TypeError("closed");
		});
		await dispatch("notificationclick", click);
		expect(app.focus).toHaveBeenCalledTimes(2);
		expect(self.clients.openWindow).not.toHaveBeenCalled();
	});

	it("点击通知：只有分享页 / 登录页时新开窗口，不把分享页当成跳转成功", async () => {
		const share = shareWin(true);
		const { self, dispatch } = loadWorker({ windows: [share] });
		await dispatch("notificationclick", click);
		expect(share.focus).not.toHaveBeenCalled();
		expect(self.clients.openWindow).toHaveBeenCalledWith("/t/x");
	});

	it("点击通知：应用窗口收到跳转却没有应答：退回新开窗口", async () => {
		const app = win(true, { app: { toasts: true }, ackNavigate: false });
		const { self, dispatch } = loadWorker({ windows: [app] });
		await dispatch("notificationclick", click);
		expect(app.focus).not.toHaveBeenCalled();
		expect(self.clients.openWindow).toHaveBeenCalledWith("/t/x");
	});

	it.each([
		["/\\evil.example", "/"],
		["\\\\evil.example/x", "/"],
		["https://evil.example/t/x", "/"],
		["//evil.example/t/x", "/"],
		["https://oryn.test//evil.example/t/x", "/"],
		["javascript:alert(1)", "/"],
		[42, "/"],
		["https://oryn.test/t/y?a=1#b", "/t/y?a=1#b"],
		["/t/\nx", "/t/x"],
	])("点击通知：落点 %j 只允许本站（不同源落到 /）→ %s", async (raw, want) => {
		const notification = { close: vi.fn(), data: { url: raw } };
		const fresh = loadWorker();
		await fresh.dispatch("notificationclick", { notification });
		expect(fresh.self.clients.openWindow).toHaveBeenCalledWith(want);

		const app = appWin(true);
		const { self, dispatch } = loadWorker({ windows: [app] });
		await dispatch("notificationclick", { notification });
		expect(app.postMessage).toHaveBeenLastCalledWith(
			{ type: "oryn.navigate", url: want },
			expect.any(Array),
		);
		expect(self.clients.openWindow).not.toHaveBeenCalled();
	});
});

describe("service worker：通知上的作答按钮", () => {
	const input = (actions: unknown) => ({
		data: {
			json: () => ({
				v: 1,
				id: "ntf_01ABC",
				kind: "input",
				title: "线程",
				body: "Allow tool: bash\nCommand: ls",
				url: "/t/T-1",
				tag: "oryn-1",
				actions,
			}),
		},
	});
	const two = [
		{ i: 0, label: "Approve" },
		{ i: 1, label: "Deny" },
	];
	/** 最近一次 showNotification 的选项。 */
	const optionsOf = (self: {
		registration: { showNotification: { mock: { calls: unknown[][] } } };
	}) =>
		self.registration.showNotification.mock.calls.at(-1)?.[1] as Record<
			string,
			unknown
		>;

	it("可一触作答的 input 显示按钮，data 记下 id 与按钮", async () => {
		const { self, dispatch } = loadWorker();
		await dispatch("push", input(two));
		const want = [
			{ action: "0", title: "Approve" },
			{ action: "1", title: "Deny" },
		];
		expect(optionsOf(self)).toMatchObject({
			body: "Allow tool: bash\nCommand: ls",
			actions: want,
			data: { url: "/t/T-1", id: "ntf_01ABC", actions: want },
		});
	});

	it("confirm 的 role 按浏览器语言显示「是 / 否」", async () => {
		const { self, dispatch } = loadWorker({ language: "zh-CN" });
		await dispatch(
			"push",
			input([
				{ i: 0, label: "Yes", role: "yes" },
				{ i: 1, label: "No", role: "no" },
			]),
		);
		expect(optionsOf(self).actions).toEqual([
			{ action: "0", title: "是" },
			{ action: "1", title: "否" },
		]);
	});

	it.each([
		[
			"按钮多于浏览器上限：一个都不显示（免得漏掉拒绝）",
			[...two, { i: 2, label: "Always" }],
			2,
		],
		["浏览器不支持按钮", two, 0],
		[
			"按钮不合法",
			[
				{ i: "0", label: "A" },
				{ i: 1, label: "B" },
			],
			2,
		],
		["只有一个按钮", [{ i: 0, label: "A" }], 2],
	])("%s", async (_name, actions, maxActions) => {
		const { self, dispatch } = loadWorker({ maxActions });
		await dispatch("push", input(actions));
		expect(optionsOf(self)).not.toHaveProperty("actions");
	});

	const shownNotification = () => ({
		title: "线程",
		body: "Allow tool: bash",
		tag: "oryn-1",
		close: vi.fn(),
		data: {
			url: "/t/T-1",
			id: "ntf_01ABC",
			actions: [
				{ action: "0", title: "Approve" },
				{ action: "1", title: "Deny" },
			],
		},
	});

	it("点按钮时请求已过期：写明没有执行，去掉按钮", async () => {
		const { self, dispatch } = loadWorker({
			fetchImpl: async () => ({
				ok: false,
				status: 409,
				json: async () => ({ code: "input_expired" }),
			}),
		});
		await dispatch("notificationclick", {
			notification: shownNotification(),
			action: "0",
		});
		expect(self.registration.showNotification).toHaveBeenCalledWith(
			"线程",
			expect.objectContaining({
				body: "Expired. Nothing was run.",
				tag: "oryn-1",
			}),
		);
		const [, opts] = self.registration.showNotification.mock.calls[0] ?? [];
		expect(opts?.actions ?? []).toEqual([]);
	});

	it.each([
		[200, "Answered", false],
		[409, "Already answered or expired", false],
		[422, "Tap to open the thread and respond there.", false],
		[500, "Allow tool: bash\nCouldn't answer. Tap to open Oryn.", true],
		[
			new TypeError("offline"),
			"Allow tool: bash\nCouldn't answer. Tap to open Oryn.",
			true,
		],
	])(
		"点按钮：HTTP %s → 「%s」，不打开窗口",
		async (status, body, keepActions) => {
			const { self, dispatch } = loadWorker({ fetchStatus: status });
			const notification = shownNotification();
			await dispatch("notificationclick", { notification, action: "1" });
			expect(self.fetch).toHaveBeenCalledWith(
				"/api/v1/notifications/ntf_01ABC/answer",
				{
					method: "POST",
					credentials: "same-origin",
					headers: { "Content-Type": "application/json", "X-Oryn-CSRF": "1" },
					body: JSON.stringify({ option: 1 }),
				},
			);
			expect(self.registration.showNotification).toHaveBeenCalledWith(
				"线程",
				expect.objectContaining({ body, tag: "oryn-1", silent: true }),
			);
			const opts = optionsOf(self);
			if (keepActions) expect(opts.actions).toEqual(notification.data.actions);
			else expect(opts).not.toHaveProperty("actions");
			expect(notification.close).not.toHaveBeenCalled();
			expect(self.clients.openWindow).not.toHaveBeenCalled();
		},
	);

	it("点按钮：通知 id 不合法时不发请求，按失败显示", async () => {
		const { self, dispatch } = loadWorker();
		const notification = shownNotification();
		notification.data.id = "../../x";
		await dispatch("notificationclick", { notification, action: "0" });
		expect(self.fetch).not.toHaveBeenCalled();
		expect(optionsOf(self).body).toContain("Couldn't answer");
	});

	it("撤回：只把仍显示着同一 id、未作答的通知换成「已处理过或已过期」", async () => {
		const same = shownNotification();
		const newer = {
			...shownNotification(),
			data: { url: "/t/T-1", id: "ntf_02NEW" },
		};
		const { self, dispatch } = loadWorker({ shown: [same, newer] });
		const withdraw = {
			data: {
				json: () => ({
					v: 1,
					kind: "withdraw",
					id: "ntf_01ABC",
					tag: "oryn-1",
				}),
			},
		};
		await dispatch("push", withdraw);
		expect(self.registration.getNotifications).toHaveBeenCalledWith({
			tag: "oryn-1",
		});
		expect(self.registration.showNotification).toHaveBeenCalledTimes(1);
		expect(self.registration.showNotification).toHaveBeenCalledWith("线程", {
			body: "Already answered or expired",
			tag: "oryn-1",
			data: { url: "/t/T-1", id: "ntf_01ABC", actions: [], state: "elsewhere" },
			icon: "/icon-192.png",
			badge: "/icon-192.png",
			silent: true,
		});

		// 已作答（替换版带 state）：撤回不再动它
		const answered = {
			...shownNotification(),
			data: { ...shownNotification().data, state: "answered" },
		};
		const again = loadWorker({ shown: [answered] });
		await again.dispatch("push", withdraw);
		expect(again.self.registration.showNotification).not.toHaveBeenCalled();

		// 作答失败的替换版保留了按钮：别处作答后仍要撤回，换成「已处理过或已过期」并去掉按钮
		const failed = {
			...shownNotification(),
			data: { ...shownNotification().data, state: "failed" },
		};
		const retry = loadWorker({ shown: [failed] });
		await retry.dispatch("push", withdraw);
		expect(retry.self.registration.showNotification).toHaveBeenCalledTimes(1);
		expect(optionsOf(retry.self)).toMatchObject({
			body: "Already answered or expired",
			data: { id: "ntf_01ABC", actions: [], state: "elsewhere" },
		});
		expect(optionsOf(retry.self)).not.toHaveProperty("actions");
	});

	describe("作答结果迟到：按 tag + 通知 id 复核", () => {
		/** 可延迟的作答请求：`settle` 决定何时以什么结果返回。 */
		function deferred() {
			type Res = { ok: boolean; status: number };
			// tsconfig 的 lib 是 ES2023，没有 Promise.withResolvers，手写等价的三件套
			let resolve!: (v: Res) => void;
			let reject!: (e: Error) => void;
			const promise = new Promise<Res>((res, rej) => {
				resolve = res;
				reject = rej;
			});
			return {
				fetchImpl: () => promise,
				settle: (v: Res | Error) =>
					v instanceof Error ? reject(v) : resolve(v),
			};
		}
		const click = (n: Record<string, unknown>) => ({
			notification: {
				...n,
				close: vi.fn(),
				data: n.data,
			},
			action: "0",
		});
		const withdrawN1 = {
			data: {
				json: () => ({
					v: 1,
					kind: "withdraw",
					id: "ntf_01ABC",
					tag: "oryn-1",
				}),
			},
		};
		const pushN2 = {
			data: {
				json: () => ({
					v: 1,
					id: "ntf_02NEW",
					kind: "done",
					title: "线程",
					body: "完成了",
					url: "/t/T-1",
					tag: "oryn-1",
				}),
			},
		};

		it("请求在途时同线程来了新通知：N1 的迟到结果不覆盖 N2", async () => {
			const d = deferred();
			const w = loadWorker({ live: true, fetchImpl: d.fetchImpl });
			await w.dispatch("push", input(two));
			const n1 = w.center.get("oryn-1") as Record<string, unknown>;
			const answering = w.dispatch("notificationclick", click(n1));
			await w.dispatch("push", pushN2);
			d.settle({ ok: true, status: 200 });
			await answering;
			expect(w.center.get("oryn-1")).toMatchObject({
				body: "完成了",
				data: { id: "ntf_02NEW" },
			});
		});

		it("撤回先到、网络失败后到：不复活旧按钮", async () => {
			const d = deferred();
			const w = loadWorker({ live: true, fetchImpl: d.fetchImpl });
			await w.dispatch("push", input(two));
			const n1 = w.center.get("oryn-1") as Record<string, unknown>;
			const answering = w.dispatch("notificationclick", click(n1));
			await w.dispatch("push", withdrawN1);
			d.settle(new TypeError("offline"));
			await answering;
			const now = w.center.get("oryn-1");
			expect(now).toMatchObject({
				body: "Already answered or expired",
				data: { id: "ntf_01ABC", state: "elsewhere", actions: [] },
			});
			expect(now).not.toHaveProperty("actions");
		});

		it("连点两下，一次得知已过期、另一次网络失败后到：不复活旧按钮", async () => {
			const d = deferred();
			let first = true;
			const w = loadWorker({
				live: true,
				fetchImpl: async () => {
					if (!first)
						return {
							ok: false,
							status: 409,
							json: async () => ({ code: "input_expired" }),
						};
					first = false;
					return d.fetchImpl();
				},
			});
			await w.dispatch("push", input(two));
			const n1 = w.center.get("oryn-1") as Record<string, unknown>;
			const slow = w.dispatch("notificationclick", click(n1));
			await w.dispatch("notificationclick", click(n1));
			d.settle(new TypeError("offline"));
			await slow;
			const now = w.center.get("oryn-1");
			expect(now).toMatchObject({
				body: "Expired. Nothing was run.",
				data: { state: "expired" },
			});
			expect(now).not.toHaveProperty("actions");
		});

		it("撤回先到、本次作答成功后到：显示「已作答」（撤回正是这次作答引起的）", async () => {
			const d = deferred();
			const w = loadWorker({ live: true, fetchImpl: d.fetchImpl });
			await w.dispatch("push", input(two));
			const n1 = w.center.get("oryn-1") as Record<string, unknown>;
			const answering = w.dispatch("notificationclick", click(n1));
			await w.dispatch("push", withdrawN1);
			d.settle({ ok: true, status: 200 });
			await answering;
			expect(w.center.get("oryn-1")).toMatchObject({
				body: "Answered",
				data: { id: "ntf_01ABC", state: "answered" },
			});
		});
	});
});

// F09-02：同 tag 的通知按载荷 ts（通知创建时间）排序；更旧的投递迟到（服务端重试）时不替换已显示的更新的通知。
describe("service worker：同 tag 迟到的旧通知", () => {
	const SAFARI_UA =
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15";
	const pushOf = (p: Record<string, unknown>) => ({ data: { json: () => p } });
	const newer = pushOf({
		v: 1,
		id: "ntf_B",
		kind: "input",
		title: "t",
		body: "选 A 还是 B？",
		url: "/t/T-1",
		tag: "oryn-T1",
		ts: 1_800_000_003_000,
		actions: [
			{ i: 0, label: "A" },
			{ i: 1, label: "B" },
		],
	});
	const older = pushOf({
		v: 1,
		id: "ntf_A",
		kind: "done",
		title: "t",
		body: "完成了",
		url: "/t/T-1",
		tag: "oryn-T1",
		ts: 1_800_000_000_000,
	});

	it("旧 done 重试后到：不覆盖更新的 input 及其按钮", async () => {
		const w = loadWorker({ live: true });
		await w.dispatch("push", newer);
		await w.dispatch("push", older);
		const shown = w.center.get("oryn-T1");
		expect(shown).toMatchObject({
			body: "选 A 还是 B？",
			data: { id: "ntf_B", ts: 1_800_000_003_000 },
		});
		expect(shown).toHaveProperty("actions");
		expect(w.self.registration.showNotification).toHaveBeenCalledTimes(1);
	});

	it("Safari 每次推送都要显示：静默重显更新的那条，不换成旧的", async () => {
		const w = loadWorker({ live: true, userAgent: SAFARI_UA });
		await w.dispatch("push", newer);
		await w.dispatch("push", older);
		expect(w.self.registration.showNotification).toHaveBeenCalledTimes(2);
		expect(w.center.get("oryn-T1")).toMatchObject({
			body: "选 A 还是 B？",
			data: { id: "ntf_B" },
			silent: true,
		});
	});

	it("更新的通知后到：照常替换", async () => {
		const w = loadWorker({ live: true });
		await w.dispatch("push", older);
		await w.dispatch("push", newer);
		expect(w.center.get("oryn-T1")).toMatchObject({ data: { id: "ntf_B" } });
	});
});

describe("service worker：PWA 分享目标（POST /intake）", () => {
	const post = (
		form: FormData | (() => Promise<FormData>),
		path = "/intake",
	) => ({
		method: "POST",
		url: `https://oryn.test${path}`,
		formData: typeof form === "function" ? form : async () => form,
	});
	const shareForm = (files: File[] = []) => {
		const form = new FormData();
		form.set("title", "标题");
		form.set("text", "看看这个");
		form.set("url", "https://example.com/a");
		for (const f of files) form.append("files", f);
		return form;
	};

	it("其它请求一律不接：GET /intake、别的路径的 POST、别的源的 /intake", async () => {
		const w = loadWorker();
		expect(
			await w.fetchEvent({ method: "GET", url: "https://oryn.test/intake" }),
		).toBeUndefined();
		expect(
			await w.fetchEvent(post(shareForm(), "/api/v1/attachments")),
		).toBeUndefined();
		expect(
			await w.fetchEvent({
				...post(shareForm()),
				url: "https://evil.example/intake",
			}),
		).toBeUndefined();
	});

	it("存进 Cache Storage（meta 与逐个文件，空文件域跳过）并 303 到 /intake?pwa=<id>", async () => {
		const caches = fakeCaches();
		const w = loadWorker({ caches });
		const pdf = new File(["%PDF"], "报告 1.pdf", { type: "application/pdf" });
		const empty = new File([], "");
		const r = await w.fetchEvent(post(shareForm([pdf, empty])));
		expect(r?.status).toBe(303);
		const loc = new URL(r?.headers.get("location") ?? "");
		expect(loc.origin + loc.pathname).toBe("https://oryn.test/intake");
		const id = loc.searchParams.get("pwa") ?? "";
		expect(id).toMatch(/^[A-Za-z0-9_-]{8,64}$/);
		const store = caches.stores.get("oryn-intake");
		const base = `https://oryn.test/__oryn_intake/${id}/`;
		expect([...(store?.keys() ?? [])].sort()).toEqual([
			`${base}0`,
			`${base}meta`,
		]);
		expect(await store?.get(`${base}meta`)?.json()).toMatchObject({
			title: "标题",
			text: "看看这个",
			url: "https://example.com/a",
			files: 1,
			dropped: [],
		});
		const file = store?.get(`${base}0`);
		expect(file?.body).toBe(pdf);
		expect(file?.headers.get("x-oryn-name")).toBe(
			encodeURIComponent("报告 1.pdf"),
		);
		expect(file?.headers.get("content-type")).toBe("application/pdf");
	});

	it("超过 20 个文件：只存前 20 个，其余的名字记进 dropped", async () => {
		const caches = fakeCaches();
		const w = loadWorker({ caches });
		const files = Array.from(
			{ length: 22 },
			(_, i) => new File(["x"], `f${i}.txt`),
		);
		const r = await w.fetchEvent(post(shareForm(files)));
		const id = new URL(r?.headers.get("location") ?? "").searchParams.get(
			"pwa",
		);
		const meta = await caches.stores
			.get("oryn-intake")
			?.get(`https://oryn.test/__oryn_intake/${id}/meta`)
			?.json();
		expect(meta).toMatchObject({ files: 20, dropped: ["f20.txt", "f21.txt"] });
	});

	it("读不出表单或存不下（配额）：303 到 /intake?lost=1，不留半截", async () => {
		const w = loadWorker();
		const bad = await w.fetchEvent(
			post(async () => {
				throw new TypeError("bad body");
			}),
		);
		expect(bad?.headers.get("location")).toBe(
			"https://oryn.test/intake?lost=1",
		);

		const caches = fakeCaches({ failPut: 2 });
		const full = loadWorker({ caches });
		const r = await full.fetchEvent(
			post(shareForm([new File(["a"], "a.txt"), new File(["b"], "b.txt")])),
		);
		expect(r?.headers.get("location")).toBe("https://oryn.test/intake?lost=1");
		expect(caches.stores.get("oryn-intake")?.size).toBe(0);
	});

	it("新的分享到来时清掉存满一天没被取走的旧分享，新近的留着", async () => {
		const caches = fakeCaches();
		const store = await caches.open("oryn-intake");
		const old = `${(Date.now() - 25 * 3600_000).toString(36)}-aaaaaaaa`;
		const fresh = `${(Date.now() - 3600_000).toString(36)}-bbbbbbbb`;
		for (const id of [old, fresh])
			await store.put(
				`https://oryn.test/__oryn_intake/${id}/meta`,
				new FakeResponse("{}"),
			);
		const w = loadWorker({ caches });
		await w.fetchEvent(post(shareForm()));
		const keys = [...(caches.stores.get("oryn-intake")?.keys() ?? [])];
		expect(keys.some((k) => k.includes(old))).toBe(false);
		expect(keys.some((k) => k.includes(fresh))).toBe(true);
		expect(keys).toHaveLength(2);
	});
});
