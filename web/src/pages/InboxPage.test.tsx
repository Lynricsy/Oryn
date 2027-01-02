/**
 * 收件箱页：分节顺序与行内容取实时索引；分组方式切换并存 localStorage；空状态。项目名走 mock 后端。
 * M48 的 attention 聚合缺省桩成空（`attention = EMPTY`），只有「等你的 / 接下来」的用例改为 null 走 mock 后端的夹具。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../api/client";
import {
	answeredStore,
	useWaitingQueue,
} from "../components/attention/waiting-queue";
import { ownerQuestions, projects } from "../mock/fixtures";
import { resetNotifyMock } from "../mock/notify";
import { MockServer } from "../mock/server";
import { realtime } from "../realtime/socket";
import {
	type AppNotification,
	notificationsStore,
} from "../state/notifications";
import { indexStore } from "../state/stores";
import { toastsStore } from "../state/toasts";
import { InboxPage } from "./InboxPage";

const NOW = Date.now();

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		// 刚停下来问的头几秒先等内容，不马上列
		stateChangedAt: NOW - 5_000,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: NOW,
		updatedAt: NOW,
		lastMessageAt: NOW,
		...p,
	};
}

const sections = () =>
	[...document.querySelectorAll<HTMLElement>("[data-inbox-section]")].map(
		(s) => s.dataset.inboxSection,
	);

/** 等主人的卡，按先后 */
const cards = () => [
	...document.querySelectorAll<HTMLElement>("[data-ask-card]"),
];

const EMPTY = { waiting: [], running: {}, upcoming: [] };

describe("收件箱页", () => {
	/** attention 端点的应答；null = 交给 mock 后端 */
	let attention: object | null = EMPTY;
	let questions: MockServer["ownerQuestions"];

	beforeEach(() => {
		notificationsStore.setState({ loaded: true });
		const server = new MockServer();
		// Space 协调者的提问另有测试（components/space/OwnerQuestions.test.tsx）
		questions = server.ownerQuestions;
		questions.open.length = 0;
		attention = EMPTY;
		vi.stubGlobal(
			"fetch",
			async (input: RequestInfo | URL, init?: RequestInit) => {
				const req = input instanceof Request ? input : new Request(input, init);
				if (attention && req.url.includes("/api/v1/assistant/attention"))
					return Response.json(attention);
				return (
					(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
				);
			},
		);
	});

	afterEach(() => {
		vi.unstubAllGlobals();
		indexStore.getState().setAll([], 0);
		notificationsStore.setState({ items: [] });
		answeredStore.setState(new Set(), true);
		localStorage.clear();
		resetNotifyMock();
	});

	function mount() {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false } },
		});
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter>
					<InboxPage />
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	it("Space 协调者的提问按排版显示：链接单独能点，图片不自动加载；选项和写别的都在这里，来处能点到 Space", async () => {
		const q = ownerQuestions[1];
		if (!q) throw new Error("夹具缺少提问");
		questions.open.push({
			...q,
			question:
				"用 `0.5.0` 吗？见 [说明](https://x.dev/n) ![图](https://x.dev/p.png)",
		});
		mount();
		const link = await screen.findByRole("link", { name: "说明" });
		expect(link).toHaveAttribute("href", "https://x.dev/n");
		const row = link.closest("article") as HTMLElement;
		expect(row.textContent).not.toMatch(/[`[\]]/);
		expect(row.querySelector("img")).toBeNull();
		expect(
			within(row)
				.getAllByRole("link")
				.map((a) => a.getAttribute("href")),
		).toContain(`/space/${q.spaceId}?question=${q.id}`);
		expect(row.querySelectorAll("[data-ask-option]")).toHaveLength(
			q.options.length,
		);
		expect(within(row).getByRole("button", { name: "不用答了" })).toBeVisible();
	});

	it("agent 申请换配置：线程静音、没停下也列出理由，就地能定，计进等你的数；归档或已处理的不列", async () => {
		const orb = (id: string, threadId: string, state: "pending" | "applying") =>
			({
				id,
				type: "medium",
				state: "ready",
				stateChangedAt: 1,
				resize: {
					id: `rsz_${id}`,
					orbId: id,
					threadId,
					fromType: "medium",
					toType: "large",
					reason: "链接阶段内存不够",
					state,
					mode: "live",
					createdAt: 1,
				},
			}) as Orb;
		indexStore
			.getState()
			.setAll(
				[
					th("build", { title: "跑构建", state: "working", muted: true }),
					th("gone", { archivedAt: 1 }),
					th("done"),
				],
				0,
			);
		for (const o of [
			orb("o1", "build", "pending"),
			orb("o2", "gone", "pending"),
			orb("o3", "done", "applying"),
		])
			indexStore.getState().upsertOrb(o);
		mount();
		const reason = await screen.findByText(/它说：链接阶段内存不够/);
		const row = reason.closest("article") as HTMLElement;
		expect(within(row).getByRole("link")).toHaveAttribute("href", "/t/build");
		expect(row.querySelector('[data-approval="approve"]')).toBeEnabled();
		expect(row).toHaveTextContent("跑构建");
		expect(row).toHaveTextContent(/medium.*large/);
		const qc = new QueryClient();
		const { result } = renderHook(() => useWaitingQueue(), {
			wrapper: ({ children }) => (
				<QueryClientProvider client={qc}>{children}</QueryClientProvider>
			),
		});
		expect(result.current).toHaveLength(1);
	});

	it("按状态分节，等你的排最前；在跑的写正在做什么，做完的就地点开；切到按项目并记住", async () => {
		const oryn = projects[0];
		indexStore.getState().setAll(
			[
				th("parent", { title: "🔌 SOCK: 父线程", projectId: oryn?.id }),
				th("run", {
					state: "working",
					activity: "读 socket.ts",
					projectId: oryn?.id,
				}),
				th("wait", { state: "awaiting_input", projectId: oryn?.id }),
				th("done", {
					unread: true,
					lastMessageAt: NOW - 60_000,
					parentThreadId: "parent",
					projectId: oryn?.id,
				}),
				th("err", { state: "error", archivedAt: NOW }),
			],
			1,
		);
		mount();
		await waitFor(() =>
			expect(sections()).toEqual(["you", "ready", "running"]),
		);
		// 等你的只写成卡，不另占一行
		expect(cards().map((c) => c.dataset.askCard)).toEqual(["thread:wait"]);
		expect(document.querySelector('[data-inbox-row="wait"]')).toBeNull();
		const done = document.querySelector(
			'[data-inbox-row="done"]',
		) as HTMLElement;
		// 做完的就地点开，不直接跳走；里面有去对话的链接
		fireEvent.click(within(done).getByRole("button", { name: "done" }));
		expect(
			within(done.closest("li") as HTMLElement).getByRole("link", {
				name: "打开对话",
			}),
		).toHaveAttribute("href", "/t/done");
		const run = document.querySelector('[data-inbox-row="run"]') as HTMLElement;
		expect(
			within(run).getByText("读 socket.ts", {
				selector: "[data-inbox-activity]",
			}),
		).toBeVisible();
		// 空闲已读的父线程、已归档的出错线程都不列
		expect(document.querySelector('[data-inbox-row="parent"]')).toBeNull();
		expect(document.querySelector('[data-inbox-row="err"]')).toBeNull();

		fireEvent.click(screen.getByRole("button", { name: "按项目" }));
		expect(screen.getByRole("button", { name: "按项目" })).toHaveAttribute(
			"aria-pressed",
			"true",
		);
		expect(sections()).toEqual(["you", oryn?.id]);
		expect(localStorage.getItem("oryn.inbox.groupBy")).toBe("project");
	});

	it("等你处理的清单没读到：不说「没有」，说没读到并能重试", async () => {
		const ok = globalThis.fetch;
		let down = true;
		vi.stubGlobal("fetch", (req: Request) =>
			down && req.url.includes("/api/v1/assistant/attention")
				? Promise.resolve(
						Response.json({ code: "internal", message: "x" }, { status: 500 }),
					)
				: ok(req),
		);
		indexStore.getState().setAll([], 1);
		mount();
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"没能读取，请重试",
		);
		expect(screen.queryByTestId("inbox-empty")).toBeNull();
		down = false;
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByTestId("inbox-empty")).toBeVisible();
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("索引变化实时反映；没有条目时是空状态", async () => {
		indexStore.getState().setAll([th("quiet")], 1);
		mount();
		expect(await screen.findByTestId("inbox-empty")).toHaveTextContent(
			"没有需要你处理的",
		);
		act(() =>
			indexStore
				.getState()
				.upsertThread(th("quiet", { state: "awaiting_input" })),
		);
		expect(screen.queryByTestId("inbox-empty")).toBeNull();
		expect(sections()).toEqual(["you"]);
	});

	it("行内预览取该线程未作答的提问与失败原因；状态筛选只留那一类，那一类清空后回到全部", async () => {
		const note = (
			id: string,
			threadId: string,
			p: Partial<AppNotification>,
		): AppNotification => ({
			id,
			kind: "input",
			threadId,
			title: threadId,
			body: "",
			url: `/t/${threadId}`,
			createdAt: NOW,
			deliveries: [],
			...p,
		});
		// 新的在前：已作答的那条较新，预览要跳过它取未作答的
		notificationsStore.setState({
			items: [
				note("n2", "wait", { body: "已经答过的旧问题", resolvedAt: NOW }),
				note("n1", "wait", { body: "允许执行 `rm -rf dist`？" }),
			],
		});
		indexStore.getState().setAll(
			[
				th("wait", { state: "awaiting_input" }),
				th("err", {
					state: "error",
					error: { kind: "agent_failed", reason: "omp exited with status 1" },
				}),
				th("pull", {
					state: "error",
					error: {
						kind: "orb_failed",
						reason: "docker run: exit status 125: pull access denied for x:1",
						cause: "image_pull_denied",
						detail: "x:1",
					},
				}),
				th("run", { state: "working", activity: "跑测试" }),
			],
			1,
		);
		mount();
		const preview = (id: string) =>
			document.querySelector(`[data-inbox-row="${id}"] [data-inbox-preview]`);
		expect(cards()[0]).toHaveTextContent("允许执行 `rm -rf dist`？");
		expect(cards()[0]).not.toHaveTextContent("已经答过");
		// 认不出原因（没有 cause）：原文；认得出：一句人话 + 抽出的镜像名，原文仍在
		expect(preview("err")).toHaveTextContent("omp exited with status 1");
		expect(preview("pull")).toHaveTextContent(
			"环境镜像拉不下来，请检查镜像名和权限x:1docker run",
		);

		fireEvent.click(
			document.querySelector("[data-inbox-filter=stopped]") as HTMLElement,
		);
		expect(sections()).toEqual(["stopped"]);
		act(() => indexStore.getState().upsertThread(th("err", { state: "idle" })));
		expect(sections()).toEqual(["stopped"]);
		act(() =>
			indexStore.getState().upsertThread(th("pull", { state: "idle" })),
		);
		// 离开的行先播完收起动画（LEAVE_MS）才从原分节里消失
		await waitFor(() => expect(sections()).toEqual(["you", "running"]));
	});

	it("行内归档走归档入口：带 worktree 的线程先弹出是否一并移除工作树", () => {
		indexStore.getState().setAll(
			[
				th("wt", {
					state: "error",
					worktree: { repo: "/r", dir: "/r/.wt/x", branch: "oryn/x" },
				}),
			],
			1,
		);
		mount();
		const row = document.querySelector('[data-inbox-row="wt"]')
			?.parentElement as HTMLElement;
		fireEvent.click(within(row).getByRole("button", { name: "归档" }));
		expect(screen.getByTestId("archive-dialog")).toHaveTextContent("/r/.wt/x");
		// 对话框确认前不归档
		expect(indexStore.getState().threads.wt?.archivedAt).toBeUndefined();
	});

	function ask(
		id: string,
		createdAt: number,
		question: string,
		labels = ["允许", "拒绝"],
	): AppNotification {
		return {
			id,
			kind: "input",
			threadId: "wait",
			title: "wait",
			body: question,
			url: "/t/wait",
			createdAt,
			deliveries: [],
			quickAnswer: {
				question,
				options: labels.map((label, i) => ({ i, label })),
			},
		};
	}

	const desktop = ask("n-desk", NOW, "需要你操作桌面（登录）：登录 GitHub", [
		"完成",
		"跳过",
	]);

	it("旧通知里的桌面请求直接去工作线程的桌面，不显示完成或跳过", () => {
		notificationsStore.setState({ items: [desktop] });
		indexStore.getState().setAll([th("wait", { state: "awaiting_input" })], 1);
		mount();
		expect(cards()).toHaveLength(1);
		expect(screen.queryByRole("button", { name: /^(完成|跳过)/ })).toBeNull();
		expect(screen.getByRole("link", { name: /去桌面上操作/ })).toHaveAttribute(
			"href",
			"/t/wait?desktop=1",
		);
	});

	it("服务器磁盘快满：在最上面提醒，不算有事等你；空间恢复后消失", async () => {
		attention = {
			...EMPTY,
			diskLow: { freeBytes: 21_474_836_480, totalBytes: 536_870_912_000 },
		};
		const { unmount } = mount();
		expect(
			await screen.findByRole("link", { name: /服务器磁盘只剩 20.0 GB/ }),
		).toHaveAttribute("href", "/settings/server");
		expect(await screen.findByTestId("inbox-empty")).toBeVisible();
		unmount();
		attention = EMPTY;
		mount();
		expect(await screen.findByTestId("inbox-empty")).toBeVisible();
	});

	it.each(["desktop_ask", "ask"])(
		"Bot 桌面请求（%s）即使附有快答也只给跳转入口",
		async (kind) => {
			attention = {
				...EMPTY,
				waiting: [
					{
						kind,
						botId: "bot_primary",
						threadId: "bt",
						requestId: "req",
						notificationId: "n-bot",
						title: "登录邮箱",
						summary: "",
						createdAt: NOW,
						quickAnswer: desktop.quickAnswer,
					},
				],
			};
			mount();
			const card = await screen.findByRole("article");
			expect(within(card).queryByRole("button")).toBeNull();
			expect(
				within(card).getByRole("link", { name: /去电脑上操作/ }),
			).toHaveAttribute(
				"href",
				kind === "desktop_ask"
					? "/assistant/b/bot_primary?computer=1&ask=1"
					: "/assistant/bt",
			);
		},
	);

	it("旧快答被服务端拒绝时保留待答状态，提示进线程处理", async () => {
		// 本地仍有按钮，但 mock 后端的 …03 不支持快答。
		notificationsStore.setState({
			items: [ask("ntf_01JD0000000000000000000003", NOW, "继续吗？")],
		});
		indexStore.getState().setAll([th("wait", { state: "awaiting_input" })], 1);
		mount();
		fireEvent.click(screen.getByRole("button", { name: /^允许/ }));
		expect(await screen.findByRole("alert")).toHaveTextContent("打开线程");
		expect(notificationsStore.getState().items[0]?.resolvedAt).toBeUndefined();
	});

	it("就地答掉：命令原样显示；答完写一句、件数当场减，再换成同线程更早的未决提问；别处先答了（409）也不再交", async () => {
		// mock 后端里两条带 quickAnswer 的 input 通知：…04（Docker 审批）与 …05（侧栏折叠）
		const q2 = "Command: echo `rm -rf /tmp/x`\n允许？";
		const both = [
			ask("ntf_01JD0000000000000000000004", NOW - 60_000, q2),
			ask("ntf_01JD0000000000000000000005", NOW - 120_000, "更早的提问？"),
		];
		// 线程状态在通知之后才变（agent 断线重放同一请求）：通知仍有效
		notificationsStore.setState({ items: both });
		indexStore
			.getState()
			.setAll(
				[
					th("wait", { state: "awaiting_input", stateChangedAt: NOW - 5_000 }),
					th("other", { state: "awaiting_input", stateChangedAt: NOW - 5_001 }),
				],
				1,
			);
		mount();
		const big = () =>
			document.querySelector("[data-inbox-summary] .tabular-nums");
		const mine = () =>
			cards().find((c) => c.dataset.askCard === "thread:wait") as HTMLElement;
		expect(big()).toHaveTextContent("2");
		// 反引号原样保留：显示的就是会执行的命令
		expect(mine().querySelector("h3")?.textContent).toBe(q2);
		fireEvent.click(within(mine()).getByRole("button", { name: /^允许/ }));
		await waitFor(() =>
			expect(mine().querySelector("[data-ask-settled]")).toHaveTextContent(
				"你选了：允许",
			),
		);
		// 结果还在眼前时，同一条线程的下一问先不叠出来
		expect(
			document.querySelectorAll('[data-ask-card="thread:wait"]'),
		).toHaveLength(1);
		expect(
			notificationsStore
				.getState()
				.items.find((n) => n.id === "ntf_01JD0000000000000000000004")
				?.quickAnswer,
		).toBeUndefined();
		await waitFor(() => expect(mine()).toHaveTextContent("更早的提问？"), {
			timeout: 3000,
		});

		// 本地还当它未决、后端已解决：409 → 提示，不留在眼前等第二次
		act(() => {
			answeredStore.setState(new Set(), true);
			notificationsStore.setState({ items: both });
		});
		await waitFor(() =>
			expect(mine().querySelector("h3")?.textContent).toBe(q2),
		);
		await new Promise((r) => setTimeout(r, 500));
		fireEvent.click(within(mine()).getByRole("button", { name: /^拒绝/ }));
		await waitFor(() =>
			expect(toastsStore.getState().toasts.map((x) => x.text)).toContain(
				"已在别处作答",
			),
		);
	});

	it("高风险在这里点两次，第一下不送达；普通的点一次", async () => {
		const confirm = (id: string, card: object) => ({
			kind: "confirm",
			botId: "bot_primary",
			threadId: "bt",
			requestId: id,
			title: id,
			summary: "",
			createdAt: NOW,
			request: {
				type: "extension_ui_request",
				id,
				method: "confirm",
				title: id,
				message: "",
				oryn: { action: "x", card },
			},
		});
		attention = {
			...EMPTY,
			waiting: [
				confirm("del", {
					kind: "api_call",
					op: "deleteThread",
					object: "删除线程 · 旧清单",
					recover: "none",
					reason: "api_sensitive",
				}),
				confirm("new", {
					kind: "schedule_create",
					object: "巡检",
					repeat: "0 9 * * *",
					reason: "unattended",
				}),
			],
		};
		const send = vi.spyOn(realtime, "answerUi").mockResolvedValue();
		mount();
		await screen.findByText("删除线程 · 旧清单");
		const clock = vi.spyOn(performance, "now");
		const at = performance.now() + 10_000;
		const yes = (key: string) =>
			cards()
				.find((c) => c.dataset.askCard === `confirm:${key}`)
				?.querySelector('[data-approval="approve"]') as HTMLElement;
		clock.mockReturnValue(at);
		fireEvent.click(yes("del"));
		clock.mockReturnValue(at + 200);
		fireEvent.click(yes("del"));
		expect(send).not.toHaveBeenCalled();
		clock.mockReturnValue(at + 900);
		fireEvent.click(yes("del"));
		await waitFor(() => expect(send).toHaveBeenCalledTimes(1));
		clock.mockReturnValue(at + 20_000);
		fireEvent.click(yes("new"));
		await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
		clock.mockRestore();
		send.mockRestore();
	});

	it("进出动效：同一线程回到某节时再次淡入；快速来回切换不留重复的离场行", async () => {
		const pause = (ms: number) =>
			act(
				() =>
					new Promise<void>((resolve) => {
						setTimeout(resolve, ms);
					}),
			);
		const errors = vi.spyOn(console, "error").mockImplementation(() => {});
		const set = (state: Thread["state"]) =>
			act(() => indexStore.getState().upsertThread(th("x", { state })));
		const rowsIn = (section: string) =>
			document.querySelectorAll(
				`[data-inbox-section="${section}"] :is([data-inbox-row="x"], [data-ask-card="thread:x"])`,
			);
		const li = (section: string) => rowsIn(section)[0]?.closest("li");
		indexStore.getState().setAll([th("x", { state: "working" })], 1);
		mount();
		await pause(850); // 首次出场结束

		set("awaiting_input");
		expect(li("you")).toHaveClass("inbox-arrive");
		await pause(400);
		set("working");
		await pause(400);
		// 再次进入「等你处理」：仍是新到的一行
		set("awaiting_input");
		expect(li("you")).toHaveClass("inbox-arrive");

		// 180ms 内来回切换：同键只留一条离场记录
		set("working");
		set("awaiting_input");
		set("working");
		set("awaiting_input");
		expect(rowsIn("running").length).toBeLessThanOrEqual(1);
		expect(
			errors.mock.calls.some((c) => String(c[0]).includes("same key")),
		).toBe(false);
		await waitFor(() => expect(rowsIn("running")).toHaveLength(0));
		errors.mockRestore();
	});

	it("线程、Bot、协调者写成同一种卡，按等了多久排，不列 worker；末尾是「接下来」与「在等的事件」；只能去别处办的给链接", async () => {
		attention = null;
		const q = ownerQuestions[1];
		if (!q) throw new Error("夹具缺少提问");
		questions.open.push(q);
		indexStore.getState().setAll([th("wait", { state: "awaiting_input" })], 1);
		mount();
		await waitFor(() =>
			expect(sections()).toEqual(["you", "upcoming", "events"]),
		);
		await waitFor(() =>
			expect(
				cards().some((c) => c.dataset.askCard?.startsWith("question:")),
			).toBe(true),
		);
		const kinds = new Set(cards().map((c) => c.dataset.askCard?.split(":")[0]));
		expect(kinds).toEqual(
			new Set([
				"thread",
				"question",
				"confirm",
				"gate",
				"gate_queued",
				"ask",
				"desktop_ask",
			]),
		);
		expect(
			document.querySelector("[data-inbox-summary] .tabular-nums"),
		).toHaveTextContent(String(cards().length));
		const of = (kind: string) =>
			cards().find((c) =>
				c.dataset.askCard?.startsWith(`${kind}:`),
			) as HTMLElement;
		// 排队的守门人卡、电脑屏上的请求只给深链
		expect(
			within(of("gate_queued"))
				.getByRole("link", { name: /打开对话/ })
				.getAttribute("href"),
		).toMatch(/^\/assistant\//);
		expect(
			within(of("desktop_ask")).getByRole("link", { name: /去电脑上操作/ }),
		).toHaveAttribute("href", "/assistant/b/bot_primary?computer=1&ask=1");
		// 「在等的事件」按事件生成文案
		expect(
			document.querySelector('[data-inbox-section="events"]'),
		).toHaveTextContent(/等 .+ 有新 PR/);
	});

	it("只有「接下来」时仍是空状态，下面列出接下来", async () => {
		attention = {
			waiting: [],
			running: {},
			upcoming: [
				{
					kind: "schedule",
					botId: "bot_primary",
					id: "sch_1",
					name: "每天早上看 CI",
					nextRunAt: NOW + 3 * 3600_000,
				},
			],
		};
		mount();
		await waitFor(() => expect(sections()).toEqual(["upcoming"]));
		expect(screen.getByTestId("inbox-empty")).toBeVisible();
		expect(
			document.querySelector('[data-inbox-section="upcoming"]'),
		).toHaveTextContent("每天早上看 CI");
	});
});
