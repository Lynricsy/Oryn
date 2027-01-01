/** 应用壳：桌面端侧栏收起 / 展开（按钮、页头开关、Ctrl+B）与持久化；桌面壳里的握手、跳转、重新鉴权与托盘状态（M6）；移动壳的系统栏、分享与连接状态（M7）。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { type ReactNode, useEffect } from "react";
import {
	BrowserRouter,
	MemoryRouter,
	Navigate,
	Route,
	Routes,
	useLocation,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type Thread, UNAUTHORIZED_EVENT } from "../../api/client";
import { qk, useMe } from "../../api/queries";
import i18n from "../../i18n";
import { confirmAction, confirmStore, settleConfirm } from "../../lib/confirm";
import {
	createHost,
	type HostIntake,
	host,
	type MobileHost,
	type NativeRailTap,
	type ShareIntake,
} from "../../lib/host";
import { useIntentKey, useIntentNavigation } from "../../lib/intent";
import { useUnsaved } from "../../lib/leave-page";
import { nativeSink } from "../../lib/native-sink";
import { applyRail } from "../../lib/rail";
import { realtime } from "../../realtime/socket";
import { notificationsStore } from "../../state/notifications";
import { shareIntakeStore } from "../../state/share-intake";
import { connectionStore, indexStore } from "../../state/stores";
import { dismissToast, toastsStore } from "../../state/toasts";
import { SIDEBAR_COLLAPSED_KEY, uiStore } from "../../state/ui";
import { answerConfirm } from "../../test/confirm";
import { ModelPicker } from "../model-picker/ModelPicker";
import { ThreadHeader } from "../thread/ThreadHeader";
import { ConfirmHost } from "../ui/ConfirmHost";
import { AppShell, HostIntents } from "./AppShell";

vi.mock("../../realtime/socket", () => ({
	realtime: {
		connect: vi.fn(),
		close: vi.fn(),
		prepareIntent: vi.fn(),
		prefetchThread: vi.fn(),
		send: vi.fn(),
		onSchedulesChanged: vi.fn(() => () => undefined),
		onGitHubChanged: vi.fn(() => () => undefined),
		onSshChanged: vi.fn(() => () => undefined),
		onProjectRepoChanged: vi.fn(() => () => undefined),
		onProjectTodosChanged: vi.fn(() => () => undefined),
		onOwnerQuestionsChanged: vi.fn(() => () => undefined),
		onHeldAnswer: vi.fn(() => () => undefined),
		onHeldAnswersStale: vi.fn(() => () => undefined),
		onCharactersChanged: vi.fn(() => () => undefined),
		onReconnected: vi.fn(() => () => undefined),
		onProjectLinksChanged: vi.fn(() => () => undefined),
		onBoxesChanged: vi.fn(() => () => undefined),
		onAssistantIdentityChanged: vi.fn(() => () => undefined),
		onBotsChanged: vi.fn(() => () => undefined),
		onComposerChanged: vi.fn(() => () => undefined),
		onComposerDraft: vi.fn(() => () => undefined),
		onAttentionChanged: vi.fn(() => () => undefined),
		onWorkItemsChanged: vi.fn(() => () => undefined),
		onMainTurnTitle: vi.fn(() => () => undefined),
		onRoomsChanged: vi.fn(() => () => undefined),
		onRoomMessage: vi.fn(() => () => undefined),
		onSandboxesChanged: vi.fn(() => () => undefined),
		onArtifactsChanged: vi.fn(() => () => undefined),
		onArtifactConsent: vi.fn(() => () => undefined),
		onArtifactWatchesChanged: vi.fn(() => () => undefined),
	},
}));

function setup(
	page: ReactNode = <ThreadHeader threadId="T-1" sidebarToggle={false} />,
) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
	qc.setQueryData(qk.me, {
		displayName: "Ada",
		createdAt: 1,
		auth: { kind: "web" },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/t/T-1"]}>
				<Routes>
					<Route element={<AppShell />}>
						<Route path="/t/:id" element={page} />
						{/* 切分区会导航到别的页面：壳仍要留在原地 */}
						<Route path="*" element={null} />
					</Route>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const column = () =>
	document.querySelector<HTMLElement>("[data-sidebar]") as HTMLElement;
const headerToggle = () => screen.queryByRole("button", { name: "侧边栏" });

beforeEach(() => {
	window.innerWidth = 1280;
	localStorage.clear();
	uiStore.setState({
		sidebarCollapsed: false,
		sidebarOpen: false,
		sectionPaths: {},
	});
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://x",
			);
			// 选择器会读各账号的额度
			if (/\/(relay-quotas|provider-logins)$/.test(url.pathname))
				return Response.json({ providers: [] });
			if (url.pathname.endsWith("/antigravity"))
				return new Response(null, { status: 404 });
			if (url.pathname === "/api/v1/projects")
				return Response.json({ projects: [] });
			if (url.pathname === "/api/v1/threads")
				return Response.json({ threads: [] });
			// AI 数据共享已同意：同意框不出现
			if (url.pathname === "/api/v1/settings/ai-data-consent")
				return Response.json({
					recipients: [],
					consentedAt: null,
					consentedRecipientIds: [],
					required: false,
				});
			return Response.json({});
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	window.innerWidth = 1024;
});

describe("侧栏收起（expanded）", () => {
	it("点网页推送（service worker 的 oryn.navigate）：有没保存的内容先确认，取消内容还在，确认才打开", async () => {
		const worker = Object.assign(new EventTarget(), {
			register: vi.fn(async () => ({})),
			getRegistration: vi.fn(async () => undefined),
		});
		Object.defineProperty(navigator, "serviceWorker", {
			value: worker,
			configurable: true,
		});
		try {
			setup(<input aria-label="草稿" />);
			const draft = () => screen.queryByLabelText("草稿");
			await waitFor(() => expect(worker.register).toHaveBeenCalled());
			const push = () =>
				act(() => {
					worker.dispatchEvent(
						new MessageEvent("message", {
							data: { type: "oryn.navigate", url: "/items/42" },
						}),
					);
				});
			fireEvent.input(draft() as HTMLElement, {
				target: { value: "写到一半" },
			});
			push();
			await answerConfirm(false);
			expect(draft()).toHaveValue("写到一半");
			push();
			expect(draft()).toHaveValue("写到一半");
			await answerConfirm(true);
			await waitFor(() => expect(draft()).toBeNull());
		} finally {
			// 先卸载：注销监听还要用到它
			cleanup();
			Reflect.deleteProperty(navigator, "serviceWorker");
			for (const x of toastsStore.getState().toasts) dismissToast(x.id);
		}
	});

	it("浏览器里点系统通知：有没保存的内容先确认，取消留在原页，没有则直接打开", async () => {
		const shown: { onclick?: () => void }[] = [];
		class FakeNotification {
			static permission = "granted";
			onclick?: () => void;
			constructor() {
				shown.push(this);
			}
			close() {}
		}
		vi.stubGlobal("Notification", FakeNotification);
		vi.spyOn(host, "isForeground").mockReturnValue(false);
		setup(<input aria-label="草稿" />);
		const draft = () => screen.queryByLabelText("草稿");
		const type = (value: string) =>
			fireEvent.input(draft() as HTMLElement, { target: { value } });
		act(() =>
			notificationsStore.getState().onNotification({
				id: "ntf_sys",
				kind: "done",
				title: "完成",
				body: "",
				url: "/items/42",
				createdAt: Date.now(),
				deliveries: [],
			}),
		);
		type("写到一半");
		act(() => shown[0]?.onclick?.());
		await answerConfirm(false);
		expect(draft()).toHaveValue("写到一半");
		type("");
		act(() => shown[0]?.onclick?.());
		expect(confirmStore.getState().pending).toBeNull();
		await waitFor(() => expect(draft()).toBeNull());
		notificationsStore.setState({ items: [], unread: 0 });
		for (const x of toastsStore.getState().toasts) dismissToast(x.id);
		vi.unstubAllGlobals();
	});

	it("点收起按钮：侧栏列变 inert，页头出现展开开关；点开关再展开", async () => {
		setup();
		expect(column()).not.toHaveAttribute("inert");
		expect(headerToggle()).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "收起侧边栏" }));
		expect(column()).toHaveAttribute("inert");
		expect(column().dataset.sidebar).toBe("collapsed");
		expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe("1");
		const toggle = await waitFor(() => {
			const b = headerToggle();
			expect(b).not.toBeNull();
			return b as HTMLElement;
		});
		fireEvent.click(toggle);
		expect(column()).not.toHaveAttribute("inert");
		expect(headerToggle()).toBeNull();
		expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe("0");
	});

	it("Ctrl+B 切换；焦点在输入框里时不抢", () => {
		setup();
		fireEvent.keyDown(window, { key: "b", ctrlKey: true });
		expect(column()).toHaveAttribute("inert");
		fireEvent.keyDown(window, { key: "B", metaKey: true });
		expect(column()).not.toHaveAttribute("inert");
		// 页面里的任何输入框：Ctrl+B 在里面是光标操作，不切侧栏
		const field = document.body.appendChild(document.createElement("input"));
		fireEvent.keyDown(field, { key: "b", ctrlKey: true });
		expect(column()).not.toHaveAttribute("inert");
		field.remove();
	});

	it("收起状态在重新挂载后保持", () => {
		const first = setup();
		fireEvent.click(screen.getByRole("button", { name: "收起侧边栏" }));
		first.unmount();
		setup();
		expect(column()).toHaveAttribute("inert");
		expect(headerToggle()).not.toBeNull();
	});

	it("1280 宽：侧栏底部是底栏（内嵌底色），没有旧的「已连接 + 图标」底部行", () => {
		setup();
		const bar = screen.getByTestId("section-tabbar");
		expect(column()).toContainElement(bar);
		expect(bar.dataset.tone).toBe("inset");
		expect(screen.queryByTestId("sidebar-footer")).toBeNull();
		// 底栏是侧栏 nav 的最后一个子元素
		expect(column().querySelector("nav")?.lastElementChild).toBe(bar);
	});
});

function Where() {
	const loc = useLocation();
	// me 查询状态：TanStack 的通知经 setTimeout 派发，测试等它变化来确认壳已随查询结果重新渲染
	const me = useMe();
	return (
		<p data-testid="where" data-me={me.status}>
			{loc.pathname}
		</p>
	);
}

function Reopen() {
	const open = useIntentNavigation();
	const intent = useIntentKey();
	return (
		<button type="button" onClick={() => open("/t/T-1")}>
			{intent ? "已定位" : "重开"}
		</button>
	);
}

/** 登录页的查询串（看 `next` 带了什么）。 */
function LoginWhere() {
	const { search, state } = useLocation();
	return (
		<p data-testid="login">{`${search} expired=${state?.expired === true}`}</p>
	);
}

/** 有没保存的改动的整页表单 */
function UnsavedForm() {
	useUnsaved(true);
	return <input aria-label="form" defaultValue="typed" />;
}

describe("桌面壳里（M6）", () => {
	const h = host as { kind: "web" | "tauri" };
	beforeEach(() => {
		h.kind = "tauri";
		indexStore.setState({ threads: {} });
	});
	afterEach(() => {
		h.kind = "web";
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	/**
	 * `me` 为 null：预置身份、不拦 `/api/v1/me`；否则由 `me()` 决定每次 `/api/v1/me` 的应答（抛错 = fetch 拒绝），
	 * `cached` 时另外预置身份（模拟后台重取）。
	 */
	function mount(
		me: (() => Response | Promise<Response>) | null,
		{ cached = false }: { cached?: boolean } = {},
	) {
		if (me) {
			const base = fetch as unknown as (
				input: RequestInfo | URL,
			) => Promise<Response>;
			vi.stubGlobal(
				"fetch",
				vi.fn(async (input: RequestInfo | URL) => {
					const url = new URL(
						input instanceof Request ? input.url : String(input),
						"http://x",
					);
					if (url.pathname === "/api/v1/me") return me();
					return base(input);
				}),
			);
		}
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		if (!me || cached)
			qc.setQueryData(qk.me, {
				displayName: "Ada",
				createdAt: 1,
				auth: { kind: "web", deviceId: "dev_1" },
			});
		const view = render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/t/T-1?tab=files"]}>
					<HostIntents />
					<Routes>
						<Route path="/login" element={<p>LOGIN</p>} />
						<Route element={<AppShell />}>
							<Route path="*" element={<Where />} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		return { ...view, qc };
	}

	/** 壳里的真实 reauth（含每页一次的去重），invoke 记录发给壳的命令。 */
	function shellReauth() {
		const invoke = vi.fn(async () => undefined);
		const doc = Object.assign(new EventTarget(), {
			visibilityState: "visible",
		});
		const shell = createHost(
			Object.assign(new EventTarget(), {
				document: doc,
				__ORYN_HOST__: { kind: "tauri", platform: "linux", bridge: 1 },
				__TAURI__: { core: { invoke } },
			}) as unknown as Window,
		);
		const reauth = vi
			.spyOn(host, "reauth")
			.mockImplementation((p) => shell.reauth(p));
		const sent = () =>
			invoke.mock.calls.filter((c: unknown[]) => c[0] === "host_reauth");
		return { reauth, sent };
	}

	const unauthorized = () =>
		Response.json(
			{ code: "unauthorized", message: "no session" },
			{ status: 401 },
		);

	it("me 401：交给 host.reauth（带当前路径），不去 /login；多个入口报上来也只向壳发一次", async () => {
		const { reauth, sent } = shellReauth();
		vi.spyOn(host, "ready").mockResolvedValue(null);
		mount(unauthorized);
		await waitFor(() => expect(sent()).toHaveLength(1));
		expect(reauth).toHaveBeenCalledWith("/t/T-1?tab=files");
		expect(sent()).toEqual([["host_reauth", { path: "/t/T-1?tab=files" }]]);
		expect(screen.queryByText("LOGIN")).toBeNull();
		expect(screen.getByRole("status")).toBeInTheDocument();
	});

	it("me 500：不 reauth，显示服务器出错与重试；重试成功后进入界面", async () => {
		const reauth = vi.spyOn(host, "reauth").mockImplementation(() => {});
		vi.spyOn(host, "ready").mockResolvedValue(null);
		let reply: () => Response = () =>
			Response.json({ code: "internal", message: "boom" }, { status: 500 });
		mount(() => reply());
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("读取登录信息失败：服务器出错");
		expect(reauth).not.toHaveBeenCalled();
		expect(screen.queryByText("LOGIN")).toBeNull();
		reply = () =>
			Response.json({
				displayName: "Ada",
				createdAt: 1,
				auth: { kind: "web", deviceId: "dev_1" },
			});
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/t/T-1"),
		);
		expect(reauth).not.toHaveBeenCalled();
	});

	it("me 请求被拒（连不上服务器）：不 reauth，提示连不上", async () => {
		const reauth = vi.spyOn(host, "reauth").mockImplementation(() => {});
		vi.spyOn(host, "ready").mockResolvedValue(null);
		mount(() => {
			throw new TypeError("Failed to fetch");
		});
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent("连不上 Oryn 服务器");
		expect(reauth).not.toHaveBeenCalled();
	});

	it("已有身份时后台重取 502：不 reauth，保留当前界面；之后重取 401 才 reauth", async () => {
		const { reauth, sent } = shellReauth();
		vi.spyOn(host, "ready").mockResolvedValue(null);
		let reply: () => Response = () =>
			Response.json({ code: "bad_gateway", message: "" }, { status: 502 });
		const { qc } = mount(() => reply(), { cached: true });
		expect(screen.getByTestId("where")).toHaveTextContent("/t/T-1");
		await act(async () => {
			await qc.refetchQueries({ queryKey: qk.me });
		});
		await waitFor(() =>
			expect(screen.getByTestId("where").dataset.me).toBe("error"),
		);
		expect(screen.getByTestId("where")).toHaveTextContent("/t/T-1");
		expect(reauth).not.toHaveBeenCalled();
		reply = unauthorized;
		await act(async () => {
			await qc.refetchQueries({ queryKey: qk.me });
		});
		await waitFor(() => expect(sent()).toHaveLength(1));
	});

	it("浏览器里首次加载 me 503：显示原因与重试，不去登录页；重试成功后进入界面", async () => {
		h.kind = "web";
		let reply = () =>
			Response.json({ code: "unavailable", message: "" }, { status: 503 });
		mount(() => reply());
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"读取登录信息失败",
		);
		expect(screen.queryByText("LOGIN")).toBeNull();
		reply = () =>
			Response.json({
				displayName: "Ada",
				createdAt: 1,
				auth: { kind: "web", deviceId: "dev_1" },
			});
		fireEvent.click(screen.getByRole("button", { name: "重试" }));
		expect(await screen.findByTestId("where")).toHaveTextContent("/t/T-1");
	});

	it("浏览器里已有身份时重取 503：页面不卸载；之后重取 401 才去登录页", async () => {
		h.kind = "web";
		let reply = () =>
			Response.json({ code: "unavailable", message: "" }, { status: 503 });
		const { qc } = mount(() => reply(), { cached: true });
		const page = screen.getByTestId("where");
		await act(async () => {
			await qc.refetchQueries({ queryKey: qk.me });
		});
		await waitFor(() => expect(page.dataset.me).toBe("error"));
		expect(screen.getByTestId("where")).toBe(page);
		reply = unauthorized;
		await act(async () => {
			await qc.refetchQueries({ queryKey: qk.me });
		});
		expect(await screen.findByText("LOGIN")).toBeVisible();
	});

	it("ready 握手带上语言与当前路径；返回的待开路径与壳推来的 navigate 都走路由跳转", async () => {
		let onNav: ((path: string) => void) | undefined;
		const ready = vi.spyOn(host, "ready").mockResolvedValue("/t/T-2");
		vi.spyOn(host, "onNavigate").mockImplementation((cb) => {
			onNav = cb;
			return () => {};
		});
		mount(null);
		expect(ready).toHaveBeenCalledWith("zh-CN", "/t/T-1?tab=files");
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/t/T-2"),
		);
		act(() => onNav?.("/settings/desktop"));
		expect(screen.getByTestId("where")).toHaveTextContent("/settings/desktop");
	});

	describe("主窗口有未保存内容时，壳（快速提问小窗、托盘、通知）来的跳转先确认", () => {
		const where = () => screen.getByTestId("where").textContent;
		const toast = () => screen.queryByText(i18n.t("hostOpen.stayed"));
		let onNav: (path: string) => void;
		let extra: HTMLElement;

		/** 停在 /t/T-1，页面上另有 `html`。 */
		async function open(html: string) {
			vi.spyOn(host, "ready").mockResolvedValue(null);
			vi.spyOn(host, "onNavigate").mockImplementation((cb) => {
				onNav = (path) => act(() => cb(path));
				return () => {};
			});
			mount(null);
			await act(async () => {});
			extra = document.body.appendChild(document.createElement("div"));
			extra.innerHTML = html;
		}
		const type = (value: string) =>
			fireEvent.input(extra.querySelector("input") as HTMLElement, {
				target: { value },
			});

		afterEach(() => {
			extra.remove();
			for (const x of toastsStore.getState().toasts) dismissToast(x.id);
		});

		it("没有未保存内容：直接打开", async () => {
			await open("<input />");
			onNav("/artifacts/art_9?v=2");
			expect(where()).toBe("/artifacts/art_9");
			expect(confirmStore.getState().pending).toBeNull();
		});

		it("取消：留在原页、内容还在、提示没有打开；从提示里再打开并确认才换页", async () => {
			await open("<input />");
			type("写到一半");
			onNav("/items/42");
			expect(where()).toBe("/t/T-1");
			expect((await answerConfirm(false)).title).toBe(
				i18n.t("uiOpen.leaveTitle"),
			);
			expect(await screen.findByText(i18n.t("hostOpen.stayed"))).toBeVisible();
			expect(where()).toBe("/t/T-1");
			expect(extra.querySelector("input")).toHaveValue("写到一半");

			fireEvent.click(
				screen.getByRole("button", { name: i18n.t("uiOpen.open") }),
			);
			expect(where()).toBe("/t/T-1");
			await answerConfirm(true);
			await waitFor(() => expect(where()).toBe("/items/42"));
			expect(toast()).toBeNull();
		});

		it("取消后又从壳里打开并确认：上一条「没有打开」的提示随之消失", async () => {
			await open("<input />");
			type("写到一半");
			onNav("/items/1");
			await answerConfirm(false);
			await waitFor(() => expect(toast()).toBeVisible());
			onNav("/items/2");
			await answerConfirm(true);
			await waitFor(() => expect(where()).toBe("/items/2"));
			expect(toast()).toBeNull();
		});

		it("会换页的全局快捷键：有内容先确认，没有内容直接走", async () => {
			await open("<input />");
			type("写到一半");
			const newThread = () =>
				fireEvent.keyDown(window, {
					key: "O",
					code: "KeyO",
					ctrlKey: true,
					shiftKey: true,
				});
			newThread();
			await answerConfirm(false);
			expect(where()).toBe("/t/T-1");
			type("");
			newThread();
			expect(confirmStore.getState().pending).toBeNull();
			expect(where()).toBe("/");
		});

		it("只开着模态对话框也先确认", async () => {
			await open('<div role="dialog" aria-modal="true"></div>');
			onNav("/items/42");
			expect(where()).toBe("/t/T-1");
			await answerConfirm(true);
			await waitFor(() => expect(where()).toBe("/items/42"));
		});

		it("确认期间又点了另一个链接：只打开后一个", async () => {
			await open("<input />");
			type("写到一半");
			onNav("/items/1");
			onNav("/items/2");
			await answerConfirm(true);
			await waitFor(() => expect(where()).toBe("/items/2"));
			expect(toast()).toBeNull();
		});

		it("主人正在答别的确认：不替他取消，只提示没有打开", async () => {
			await open('<div role="dialog" aria-modal="true"></div>');
			const deleting = confirmAction({ title: "删除？", action: "删除" });
			onNav("/items/42");
			expect(confirmStore.getState().pending?.title).toBe("删除？");
			expect(toast()).toBeVisible();
			expect(where()).toBe("/t/T-1");
			settleConfirm(true);
			expect(await deleting).toBe(true);
		});

		it("手机 App 里点通知同样先确认", async () => {
			// 测试里的宿主是网页形态，没有 mobile；只看有没有它
			const shell = host as { mobile: unknown };
			await open("<input />");
			type("写到一半");
			shell.mobile = {};
			onNav("/items/42");
			shell.mobile = null;
			expect(where()).toBe("/t/T-1");
			await answerConfirm(true);
			await waitFor(() => expect(where()).toBe("/items/42"));
		});
	});

	it("旧壳握手返回前点了另一条通知，迟到的待开路径不能抢回页面", async () => {
		let onNav: ((path: string) => void) | undefined;
		vi.spyOn(host, "onNavigate").mockImplementation((cb) => {
			onNav = cb;
			return () => {};
		});
		let resolve!: (path: string) => void;
		vi.spyOn(host, "ready").mockReturnValue(
			new Promise((r) => {
				resolve = r;
			}),
		);
		mount(null);
		act(() => onNav?.("/t/new"));
		await act(async () => resolve("/t/old"));
		expect(screen.getByTestId("where")).toHaveTextContent("/t/new");
	});

	it("新点击与 401 同拍：重新鉴权保留通知的目标、查询和片段", async () => {
		let onNav: ((path: string) => void) | undefined;
		vi.spyOn(host, "onNavigate").mockImplementation((cb) => {
			onNav = cb;
			return () => {};
		});
		vi.spyOn(host, "ready").mockResolvedValue(null);
		const { sent } = shellReauth();
		mount(null);
		await act(async () => {
			onNav?.("/assistant/b/bot_x?item=8#details");
			window.dispatchEvent(new Event("oryn:unauthorized"));
		});
		expect(sent()).toEqual([
			["host_reauth", { path: "/assistant/b/bot_x?item=8#details" }],
		]);
	});

	it("线程索引变化后去抖 300ms 把托盘状态交给 host.setStatus（相同状态不重发）", async () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		vi.spyOn(host, "ready").mockResolvedValue(null);
		const setStatus = vi.spyOn(host, "setStatus").mockImplementation(() => {});
		mount(null);
		const thread: Thread = {
			id: "T-a",
			title: "",
			titleSource: "auto",
			state: "awaiting_input",
			stateChangedAt: 1,
			pinned: false,
			labels: [],
			unread: true,
			createdAt: 1,
			updatedAt: 2,
		};
		act(() => {
			indexStore.getState().setAll([thread], 1);
		});
		await act(async () => {
			await vi.advanceTimersByTimeAsync(299);
		});
		expect(setStatus).toHaveBeenCalledTimes(0);
		await act(async () => {
			await vi.advanceTimersByTimeAsync(1);
		});
		expect(setStatus).toHaveBeenLastCalledWith({
			awaiting: 1,
			unread: 0,
			items: [{ threadId: "T-a", title: "未命名线程", kind: "awaiting" }],
		});
		const calls = setStatus.mock.calls.length;
		act(() => {
			indexStore.getState().setAll([{ ...thread }], 2);
		});
		await act(async () => {
			await vi.advanceTimersByTimeAsync(300);
		});
		expect(setStatus).toHaveBeenCalledTimes(calls);
	});

	it("Handoff：线程页交带查询串的路径与线程标题；设置交 null，其它页面标题是 Oryn；卸载交 null", async () => {
		let onNav: ((path: string) => void) | undefined;
		vi.spyOn(host, "ready").mockResolvedValue(null);
		vi.spyOn(host, "onNavigate").mockImplementation((cb) => {
			onNav = cb;
			return () => {};
		});
		const setActivity = vi
			.spyOn(host, "setActivity")
			.mockImplementation(() => {});
		indexStore.setState({
			threads: {
				"T-1": {
					id: "T-1",
					title: "修 bug",
					titleSource: "user",
					state: "idle",
					stateChangedAt: 1,
					pinned: false,
					labels: [],
					unread: false,
					createdAt: 1,
					updatedAt: 2,
				} as Thread,
			},
		});
		const view = mount(null);
		expect(setActivity).toHaveBeenLastCalledWith({
			path: "/t/T-1?tab=files",
			title: "修 bug",
		});
		act(() => onNav?.("/settings/desktop"));
		expect(setActivity).toHaveBeenLastCalledWith(null);
		act(() => onNav?.("/projects"));
		expect(setActivity).toHaveBeenLastCalledWith({
			path: "/projects",
			title: "Oryn",
		});
		view.unmount();
		expect(setActivity).toHaveBeenLastCalledWith(null);
	});

	it("桌面壳的分享（S4，打开方式 / 发送到）：交给落点选择页的 store，不确认、不同步落点", () => {
		const hi = host as { intake: HostIntake | null };
		const intake: HostIntake = {
			import: vi.fn(),
			ack: vi.fn(),
			setTargets: vi.fn(),
		};
		hi.intake = intake;
		let onShare: ((s: ShareIntake) => void) | undefined;
		vi.spyOn(host, "ready").mockResolvedValue(null);
		vi.spyOn(host, "onShare").mockImplementation((cb) => {
			onShare = cb;
			return () => {};
		});
		// 只看交给 store 的内容，不渲染选择页（选择页另有测试）
		const set = vi
			.spyOn(shareIntakeStore.getState(), "set")
			.mockImplementation(() => {});
		try {
			mount(null);
			act(() =>
				onShare?.({
					id: "abcdefgh",
					source: "open",
					text: null,
					files: [{ name: "a.pdf", mime: "application/pdf", size: 3 }],
					rejected: [],
				}),
			);
			expect(set).toHaveBeenCalledTimes(1);
			expect(set.mock.calls[0]?.[0]).toMatchObject({
				id: "abcdefgh",
				source: "open",
				files: [{ name: "a.pdf", mime: "application/pdf", size: 3 }],
			});
			expect(intake.ack).not.toHaveBeenCalled();
			// 桌面壳没有直达分享目标：不取落点同步给壳
			expect(intake.setTargets).not.toHaveBeenCalled();
		} finally {
			hi.intake = null;
		}
	});
});

describe("浏览器里去登录页（M52 PWA 分享）", () => {
	it("未登录：next 带着查询串（/intake?pwa=…），登录回来取得回分享", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () =>
				Response.json(
					{ code: "unauthorized", message: "no session" },
					{ status: 401 },
				),
			),
		);
		render(
			<QueryClientProvider
				client={
					new QueryClient({ defaultOptions: { queries: { retry: false } } })
				}
			>
				<MemoryRouter initialEntries={["/intake?pwa=abcdefgh"]}>
					<Routes>
						<Route path="/login" element={<LoginWhere />} />
						<Route element={<AppShell />}>
							<Route path="*" element={null} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(await screen.findByTestId("login")).toHaveTextContent(
			`?next=${encodeURIComponent("/intake?pwa=abcdefgh")} expired=false`,
		);
	});

	it("用着用着 401：登录页知道是过期，不是第一次打开", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () => Response.json({})),
		);
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		qc.setQueryData(qk.me, {
			displayName: "Ada",
			createdAt: 1,
			auth: { kind: "web" },
		});
		render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/t/T-1"]}>
					<Routes>
						<Route path="/login" element={<LoginWhere />} />
						<Route element={<AppShell />}>
							<Route path="*" element={null} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		act(() => {
			window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
		});
		expect(await screen.findByTestId("login")).toHaveTextContent(
			`?next=${encodeURIComponent("/t/T-1")} expired=true`,
		);
	});

	it("过期时这一页有没保存的表单：留在原处，请主人在新标签页登录，不把内容丢掉", async () => {
		vi.stubGlobal(
			"fetch",
			vi.fn(async () => Response.json({})),
		);
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		qc.setQueryData(qk.me, {
			displayName: "Ada",
			createdAt: 1,
			auth: { kind: "web" },
		});
		render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/settings/git"]}>
					<Routes>
						<Route path="/login" element={<LoginWhere />} />
						<Route element={<AppShell />}>
							<Route path="*" element={<UnsavedForm />} />
						</Route>
					</Routes>
				</MemoryRouter>
				<ConfirmHost />
			</QueryClientProvider>,
		);
		expect(await screen.findByLabelText("form")).toBeInTheDocument();
		act(() => {
			window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
			connectionStore.setState({ status: "unauthorized" });
		});
		fireEvent.click(
			await screen.findByRole("button", { name: i18n.t("auth.reloginInTab") }),
		);
		await waitFor(() =>
			expect(open).toHaveBeenCalledWith("/login", "_blank", "noopener"),
		);
		expect(screen.queryByTestId("login")).not.toBeInTheDocument();
		expect(screen.getByLabelText("form")).toHaveValue("typed");
		act(() => connectionStore.setState({ status: "idle" }));
	});
});

describe("移动壳里（M7）", () => {
	const h = host as {
		kind: "web" | "tauri";
		mobile: MobileHost | null;
		intake: HostIntake | null;
	};
	let mobile: MobileHost;
	let onShare: ((s: ShareIntake) => void) | undefined;
	beforeEach(() => {
		h.kind = "tauri";
		mobile = {
			info: vi.fn(),
			enablePush: vi.fn(),
			disablePush: vi.fn(),
			openExternal: vi.fn(),
			shareAck: vi.fn(),
			setChrome: vi.fn(),
			openNotificationSettings: vi.fn(),
			syncAssistantAvatar: vi.fn(),
			clearNotifications: vi.fn(),
			changeServer: vi.fn(),
			pushTransport: false,
			sink: null,
			tabBar: null,
			header: null,
			rail: null,
			appIcon: null,
			health: null,
		};
		h.mobile = mobile;
		vi.spyOn(host, "ready").mockResolvedValue(null);
		vi.spyOn(host, "onShare").mockImplementation((cb) => {
			onShare = cb;
			return () => {
				onShare = undefined;
			};
		});
		shareIntakeStore.setState({ pending: null });
		document.body.style.backgroundColor = "rgb(238, 240, 244)";
	});
	afterEach(() => {
		h.kind = "web";
		h.mobile = null;
		h.intake = null;
		document.body.style.backgroundColor = "";
		delete document.documentElement.dataset.conn;
		vi.restoreAllMocks();
	});

	function mount() {
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		qc.setQueryData(qk.me, {
			displayName: "Ada",
			createdAt: 1,
			auth: { kind: "web", deviceId: "dev_1" },
		});
		return render(
			<QueryClientProvider client={qc}>
				<MemoryRouter initialEntries={["/t/T-1"]}>
					<HostIntents />
					<Routes>
						<Route element={<AppShell />}>
							<Route path="*" element={<Where />} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
	}

	it("系统栏跟随页面底色", () => {
		mount();
		expect(mobile.setChrome).toHaveBeenCalledWith({
			dark: false,
			color: "#eef0f4",
		});
	});

	it("旧壳的分享（legacy）：交给首屏输入框（seedHome 带附件）、跳到首页、立即 shareAck", async () => {
		mount();
		const att = {
			id: "att_1",
			name: "a.png",
			mime: "image/png",
			size: 3,
			sha256: "0".repeat(64),
			createdAt: 0,
		};
		const share: ShareIntake = {
			id: "s1",
			source: "share",
			text: "m7 share",
			files: [],
			rejected: [],
			legacy: { attachments: [att], failed: [] },
		};
		act(() => onShare?.(share));
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/),
		);
		expect(uiStore.getState().homeSeed).toEqual({
			text: "m7 share",
			attachments: [att],
		});
		expect(shareIntakeStore.getState().pending).toBeNull();
		expect(mobile.shareAck).toHaveBeenCalledWith("s1");
		uiStore.getState().takeHomeSeed();
	});

	it("新壳的分享：存入 share-intake 等落点选择页，不跳转、不确认；鉴权后把落点同步给壳", async () => {
		const intake: HostIntake = {
			import: vi.fn(),
			ack: vi.fn(),
			setTargets: vi.fn(),
		};
		h.intake = intake;
		const targets = [
			{
				kind: "assistant",
				title: "全局助手",
				avatar: { kind: "assistant" },
				pool: "library",
			},
		];
		vi.stubGlobal(
			"fetch",
			vi.fn(async (input: RequestInfo | URL) => {
				const url = new URL(
					input instanceof Request ? input.url : String(input),
					"http://x",
				);
				if (url.pathname === "/api/v1/intake/targets")
					return Response.json({
						targets,
						projects: [],
						limits: { attachmentBytes: 1, libraryBytes: 1, maxFiles: 20 },
					});
				if (url.pathname === "/api/v1/settings/ai-data-consent")
					return Response.json({
						recipients: [],
						consentedAt: null,
						consentedRecipientIds: [],
						required: false,
					});
				return Response.json({ threads: [], projects: [] });
			}),
		);
		mount();
		await waitFor(() =>
			expect(intake.setTargets).toHaveBeenCalledWith(targets),
		);
		act(() =>
			onShare?.({
				id: "abcdefgh",
				source: "share",
				text: "hi",
				files: [],
				rejected: [],
			}),
		);
		expect(shareIntakeStore.getState().pending?.id).toBe("abcdefgh");
		expect(await screen.findByTestId("intake-picker")).toBeInTheDocument();
		expect(screen.getByTestId("where")).toHaveTextContent("/t/T-1");
		expect(mobile.shareAck).not.toHaveBeenCalled();
		expect(intake.ack).not.toHaveBeenCalled();
	});

	it("连接状态写到 <html data-conn>；侧栏玻璃带屏幕同心圆角类", () => {
		// 不用 open：连上会去拉通知列表（本测试的假 fetch 不应答它）
		connectionStore.setState({ status: "reconnecting" });
		mount();
		expect(document.documentElement.dataset.conn).toBe("reconnecting");
		act(() => connectionStore.setState({ status: "idle" }));
		expect(document.documentElement.dataset.conn).toBe("idle");
		const glass = document.querySelector(".glass-sidebar");
		expect(glass?.className).toContain("dc-tl");
		expect(glass?.className).toContain("dc-bl");
	});
});

describe("手机下沉式侧栏（compact）", () => {
	afterEach(() => {
		uiStore.setState({ sidebarOpen: false });
		window.history.replaceState(null, "");
	});

	it("compact 下侧栏在底层（无玻璃外框）、内容是卡片；页头开关打开后卡片 inert", () => {
		window.innerWidth = 390;
		setup();
		expect(document.querySelector(".glass-sidebar")).toBeNull();
		expect(screen.getByTestId("sink-sidebar")).toHaveAttribute("inert");
		expect(
			screen.getByTestId("sink-sidebar").querySelector("nav"),
		).not.toBeNull();
		act(() => uiStore.getState().toggleSidebar());
		expect(screen.getByTestId("sink-card")).toHaveAttribute("data-open");
		expect(screen.getByTestId("sink-content")).toHaveAttribute("inert");
	});

	it("390 宽：底栏在侧栏层里、不在卡片里；翻分区只换侧栏，底下那页不动；收起再打开回到所在页面的分区", async () => {
		window.innerWidth = 390;
		setup();
		const path = window.location.pathname;
		const bar = screen.getByTestId("section-tabbar");
		expect(screen.getByTestId("sink-sidebar")).toContainElement(bar);
		expect(screen.getByTestId("sink-card")).not.toContainElement(bar);
		expect(screen.queryByTestId("sidebar-footer")).toBeNull();
		act(() => uiStore.getState().setSidebar(true));
		const more = bar.querySelector<HTMLElement>('[data-tab="more"]');
		fireEvent.click(more as HTMLElement);
		expect(uiStore.getState().sidebarOpen).toBe(true);
		expect(more).toHaveAttribute("aria-current", "true");
		expect(window.location.pathname).toBe(path);
		// 再点当前这项是回到最上面，不收侧栏
		fireEvent.click(more as HTMLElement);
		expect(uiStore.getState().sidebarOpen).toBe(true);
		fireEvent.click(screen.getByTestId("sidebar-back"));
		expect(uiStore.getState().sidebarOpen).toBe(false);
		await waitFor(() => expect(more).not.toHaveAttribute("aria-current"));
	});

	it("iPhone Duo 竖栏：开关侧栏、页头操作与分区底栏都在竖栏里，不在卡片与侧栏层；页面不重挂载，竖栏撤掉后各回原位", () => {
		window.innerWidth = 466;
		pageMounts = 0;
		setup(
			<>
				<ThreadHeader threadId="T-1" sidebarToggle={false} />
				<MountProbe />
			</>,
		);
		const root = document.documentElement;
		const more = () =>
			screen.getByRole("button", { name: /^更多(操作|动作)$/ });
		act(() =>
			applyRail(root, {
				side: "right",
				frame: { x: 402, y: 54, width: 64, height: 624 },
				safeArea: { top: 0, right: 64, bottom: 21, left: 0 },
			}),
		);
		expect(root.dataset.rail).toBe("right");
		const rail = screen.getByTestId("rail");
		const bar = screen.getByTestId("section-tabbar");
		expect(bar.dataset.tone).toBe("rail");
		expect(rail).toContainElement(bar);
		expect(screen.getByTestId("rail-actions")).toContainElement(more());
		expect(screen.getByTestId("sink-sidebar")).not.toContainElement(rail);
		expect(screen.getByTestId("sink-card")).not.toContainElement(rail);
		fireEvent.click(screen.getByTestId("rail-sidebar"));
		expect(uiStore.getState().sidebarOpen).toBe(true);
		act(() => uiStore.getState().setSidebar(false));

		act(() => applyRail(root, null));
		expect(root.dataset.rail).toBeUndefined();
		expect(root.style.getPropertyValue("--rail-safe-right")).toBe("");
		expect(screen.queryByTestId("rail")).toBeNull();
		expect(screen.getByTestId("sink-card")).toContainElement(more());
		const back = screen.getByTestId("section-tabbar");
		expect(screen.getByTestId("sink-sidebar")).toContainElement(back);
		expect(pageMounts).toBe(1);
	});

	it("iPhone Duo 竖栏：侧栏收着时点分区 = 切到该分区并展开侧栏露出它的列表，再点当前分区收起", () => {
		window.innerWidth = 466;
		setup(<ThreadHeader threadId="T-1" sidebarToggle={false} />);
		act(() =>
			applyRail(document.documentElement, {
				side: "right",
				frame: { x: 402, y: 54, width: 64, height: 624 },
				safeArea: { top: 0, right: 64, bottom: 21, left: 0 },
			}),
		);
		const projects = () =>
			screen
				.getByTestId("rail")
				.querySelector<HTMLElement>('[data-tab="projects"]') as HTMLElement;
		expect(uiStore.getState().sidebarOpen).toBe(false);
		fireEvent.click(projects());
		expect(uiStore.getState().sidebarOpen).toBe(true);
		expect(projects()).toHaveAttribute("aria-current", "true");
		fireEvent.click(projects());
		expect(uiStore.getState().sidebarOpen).toBe(false);
		act(() => applyRail(document.documentElement, null));
	});

	it("iPhone Duo 原生竖栏的点按：开关、页头操作、菜单项、分区走与网页竖栏同一套回调；换页前的旧 key 丢弃", () => {
		window.innerWidth = 466;
		let tap: ((e: NativeRailTap) => void) | undefined;
		const spy = vi.spyOn(host, "onRailTap").mockImplementation((cb) => {
			tap = cb;
			return () => {};
		});
		setup(<ThreadHeader threadId="T-1" sidebarToggle={false} />);
		act(() =>
			applyRail(document.documentElement, {
				side: "right",
				frame: { x: 402, y: 54, width: 64, height: 624 },
				safeArea: { top: 0, right: 64, bottom: 21, left: 0 },
			}),
		);
		const key = "/t/T-1";
		act(() => tap?.({ part: "lead", key: "/t/T-0" }));
		expect(uiStore.getState().sidebarOpen).toBe(false);
		act(() => tap?.({ part: "lead", key }));
		expect(uiStore.getState().sidebarOpen).toBe(true);
		act(() => uiStore.getState().setSidebar(false));
		act(() => tap?.({ part: "action", key, id: "tree" }));
		expect(uiStore.getState().dialog).toEqual({ kind: "tree" });
		act(() => tap?.({ part: "item", key, id: "more", item: "rename" }));
		expect(uiStore.getState().dialog).toEqual({ kind: "rename" });
		act(() => uiStore.getState().close());
		act(() => tap?.({ part: "tab", key, id: "projects" }));
		expect(uiStore.getState().sidebarOpen).toBe(true);
		expect(
			screen.getByTestId("rail").querySelector('[data-tab="projects"]'),
		).toHaveAttribute("aria-current", "true");
		act(() => applyRail(document.documentElement, null));
		spy.mockRestore();
	});

	it("侧栏里重开当前线程：最新消息定位后，返回一次就能离开线程", async () => {
		window.innerWidth = 390;
		window.history.replaceState({ idx: 0 }, "", "/inbox");
		window.history.pushState({ idx: 1, key: "thread" }, "", "/t/T-1");
		const qc = new QueryClient();
		qc.setQueryData(qk.me, {
			displayName: "Ada",
			createdAt: 1,
			auth: { kind: "web" },
		});
		render(
			<QueryClientProvider client={qc}>
				<BrowserRouter>
					<Reopen />
					<Routes>
						<Route element={<AppShell />}>
							<Route path="*" element={<Where />} />
						</Route>
					</Routes>
				</BrowserRouter>
			</QueryClientProvider>,
		);
		act(() => uiStore.getState().setSidebar(true));
		fireEvent.click(screen.getByRole("button", { name: "重开" }));
		await screen.findByText("已定位");
		await waitFor(() => expect(window.history.state.key).toBe("thread"));
		await waitFor(() =>
			expect(window.history.state.orynSidebar).toBeUndefined(),
		);
		expect(screen.getByTestId("sink-content")).not.toHaveAttribute("inert");
		act(() => window.history.back());
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent("/inbox"),
		);
		window.history.replaceState(null, "", "/");
	});

	it("iPhone Duo 竖栏（真实历史）：首次点「助手」经 replace 重定向后，收起侧栏再按返回回到原线程，侧栏保持收起", async () => {
		window.innerWidth = 466;
		window.history.replaceState(null, "", "/t/T-1");
		const qc = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		qc.setQueryData(qk.me, {
			displayName: "Ada",
			createdAt: 1,
			auth: { kind: "web" },
		});
		render(
			<QueryClientProvider client={qc}>
				<BrowserRouter>
					<Where />
					<Routes>
						<Route element={<AppShell />}>
							<Route path="/t/:id" element={null} />
							{/* 与全局助手页一样：没有记住的对话时 replace 到具体对话 */}
							<Route
								path="/assistant"
								element={<Navigate replace to="/assistant/A-1" />}
							/>
							<Route path="*" element={null} />
						</Route>
					</Routes>
				</BrowserRouter>
			</QueryClientProvider>,
		);
		act(() =>
			applyRail(document.documentElement, {
				side: "right",
				frame: { x: 402, y: 54, width: 64, height: 624 },
				safeArea: { top: 0, right: 64, bottom: 21, left: 0 },
			}),
		);
		const where = () => screen.getByTestId("where").textContent;
		const assistant = () =>
			screen
				.getByTestId("rail")
				.querySelector<HTMLElement>('[data-tab="assistant"]') as HTMLElement;
		// 整页侧栏（没有原生跟随滑动）：只翻侧栏，页面不动
		fireEvent.click(assistant());
		expect(uiStore.getState().sidebarOpen).toBe(true);
		expect(where()).toBe("/t/T-1");
		fireEvent.click(assistant());
		expect(uiStore.getState().sidebarOpen).toBe(false);
		act(() => uiStore.getState().setPhoneSection(null));
		await new Promise((r) => setTimeout(r, 50));
		// 原生跟随滑动的 App：页面跟着走
		const engaged = vi.spyOn(nativeSink, "engaged").mockReturnValue(true);
		fireEvent.click(assistant());
		await waitFor(() => expect(where()).toBe("/assistant/A-1"));
		expect(uiStore.getState().sidebarOpen).toBe(true);
		// 再点当前分区收起侧栏，然后按返回
		fireEvent.click(assistant());
		expect(uiStore.getState().sidebarOpen).toBe(false);
		act(() => window.history.back());
		await waitFor(() => expect(where()).toBe("/t/T-1"));
		expect(uiStore.getState().sidebarOpen).toBe(false);
		act(() => applyRail(document.documentElement, null));
		engaged.mockRestore();
	});
});

/** 跨断点往返用的路由页：记挂载次数；不受控输入框的内容与焦点只活在 DOM 节点上，页面一重挂载就丢。 */
let pageMounts = 0;
function MountProbe(): ReactNode {
	useEffect(() => {
		pageMounts++;
	}, []);
	return <input aria-label="草稿" />;
}

describe("跨 compact 断点（折叠屏折叠 / 展开）", () => {
	afterEach(() => {
		uiStore.setState({ sidebarOpen: false });
		window.history.replaceState(null, "");
	});

	it("390 → 700 → 390 往返：路由页不重挂载，输入内容与焦点都留着", () => {
		pageMounts = 0;
		const resize = (width: number) =>
			act(() => {
				window.innerWidth = width;
				window.dispatchEvent(new Event("resize"));
			});
		window.innerWidth = 390;
		setup(<MountProbe />);
		const input = screen.getByRole<HTMLInputElement>("textbox", {
			name: "草稿",
		});
		expect(screen.getByTestId("sink-content")).toContainElement(input);
		input.value = "没发出去的半句话";
		input.focus();

		// 展开：内屏进入 medium，下沉侧栏换成列侧栏
		resize(700);
		expect(screen.queryByTestId("sink-content")).toBeNull();
		expect(column()).not.toBeNull();
		expect(screen.getByRole("textbox", { name: "草稿" })).toBe(input);
		expect(input.value).toBe("没发出去的半句话");
		expect(document.activeElement).toBe(input);

		// 合上：回到外屏的下沉侧栏
		resize(390);
		expect(screen.getByTestId("sink-content")).toContainElement(input);
		expect(input.value).toBe("没发出去的半句话");
		expect(document.activeElement).toBe(input);
		expect(pageMounts).toBe(1);
	});
});

describe("定时查询对账（M9 审查 W6）", () => {
	it("应用壳订阅 realtime.onSchedulesChanged（定时查询与 M48 的 attention 各一次），卸载时都取消", () => {
		const off = vi.fn();
		const on = vi.mocked(realtime.onSchedulesChanged);
		on.mockClear();
		on.mockReturnValue(off);
		const { unmount } = setup();
		expect(on).toHaveBeenCalledTimes(2);
		expect(off).not.toHaveBeenCalled();
		unmount();
		expect(off).toHaveBeenCalledTimes(2);
		on.mockReturnValue(() => undefined);
	});
});

describe("页内快捷键优先（审查 WU1-02）", () => {
	it("选择器搜索框里按 Ctrl+2：选中第二行，且不切分区；没有对应行的数字仍切分区", async () => {
		const models = [
			{
				provider: "anthropic",
				id: "a",
				name: "Model A",
				selector: "anthropic/a",
			},
			{
				provider: "anthropic",
				id: "b",
				name: "Model B",
				selector: "anthropic/b",
			},
		];
		const onPick = vi.fn();
		setup(<ModelPicker models={models} onPick={onPick} />);
		const input = await screen.findByRole("textbox");
		input.focus();
		fireEvent.keyDown(input, { key: "2", code: "Digit2", ctrlKey: true });
		expect(onPick).toHaveBeenCalledWith({ kind: "model", model: models[1] });
		// 选择器已消费这次按键：页面仍在（没有导航去助手分区）
		expect(screen.queryByRole("textbox")).toBe(input);
		// 选过的模型进了「最近」组，共三行；Ctrl+4 没有对应行，选择器不处理，照常切到第四个分区，页面离开
		fireEvent.keyDown(input, { key: "4", code: "Digit4", ctrlKey: true });
		expect(onPick).toHaveBeenCalledTimes(1);
		expect(screen.queryByRole("textbox")).toBeNull();
	});
});
