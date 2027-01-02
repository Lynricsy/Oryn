/**
 * Desktop 面板：连接条件（ready、displayReady、前台，缺一不连；后台满 60 秒断开）、休眠遮罩与唤醒、
 * 意外断开重试三次后出现「重新连接」、4429 不重试、浏览器未运行时的「启动浏览器」、
 * Profile 横幅（被占用 → 冲突对话框 → 接管；装载失败 → 重试；被接管 → 只读，随 orb 推送实时出现）、
 * Profile 菜单（被占用 / 409 → 对话框 → 只读使用；只读副本换另一个被占用的 Profile 仍可只读）、可控制 / 仅观看开关、全屏与回退、
 * 迟到的 REST 应答不盖掉更新的推送、键盘进出舞台、软键盘期间点画面不抢焦点、剪贴板只在显式操作时收发、
 * 桌面控制状态（agent 强制仅观看并可接管、user 续期与交还、ask 横幅作答同一条请求）。
 * 按屏（M45）：非 main 屏不等 displayReady 就连接且会话带屏幕 id，没就绪时显示「正在启动这块屏」，控制状态取该屏的镜像、
 * 请求带 `screen`，4409 提示电脑不支持分屏，换屏即重建会话。
 * 假会话照 noVNC 1.7 的画布行为：tabIndex=-1、focusOnClick 时 mousedown / touchstart 抢焦点、keydown 全部 preventDefault。
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ComponentProps } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { acceptOrbPush, getThreadStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { ConfirmHost } from "../ui/ConfirmHost";
import DesktopPanel, { OrbDesktop, RETRY_MS } from "./DesktopPanel";
import { AWAY_MS } from "./page-away";
import type { DesktopHandlers } from "./session";

const answerUi = vi.hoisted(() => vi.fn(async () => true));
vi.mock("../../state/actions", async (orig) => ({
	...(await orig<object>()),
	answerUi,
}));

interface FakeSession {
	target: HTMLElement;
	orbId: string;
	screen: string;
	h: DesktopHandlers;
	setViewOnly: ReturnType<typeof vi.fn>;
	setScale: ReturnType<typeof vi.fn>;
	pointer: ReturnType<typeof vi.fn>;
	paste: ReturnType<typeof vi.fn>;
	offer: ReturnType<typeof vi.fn>;
	sendKey: ReturnType<typeof vi.fn>;
	focus: ReturnType<typeof vi.fn>;
	setFocusOnClick: ReturnType<typeof vi.fn>;
	close: ReturnType<typeof vi.fn>;
	canvas: HTMLCanvasElement;
	/** noVNC 收到（并拦下）的按键 */
	novncKeys: string[];
}

const sessions: FakeSession[] = [];

vi.mock("./session", () => ({
	openDesktopSession: (
		target: HTMLElement,
		orbId: string,
		h: DesktopHandlers,
		screen = "main",
	) => {
		// 与 noVNC 1.7 的画布一致（core/rfb.js:231、584-585、693-699；input/keyboard.js 的 stopEvent）
		const canvas = document.createElement("canvas");
		canvas.tabIndex = -1;
		target.appendChild(canvas);
		let focusOnClick = true;
		const grab = () => {
			if (focusOnClick) canvas.focus({ preventScroll: true });
		};
		canvas.addEventListener("mousedown", grab);
		canvas.addEventListener("touchstart", grab);
		const novncKeys: string[] = [];
		canvas.addEventListener("keydown", (e) => {
			novncKeys.push(e.key);
			e.stopPropagation();
			e.preventDefault();
		});
		const s: FakeSession = {
			target,
			orbId,
			screen,
			h,
			setViewOnly: vi.fn(),
			setScale: vi.fn(),
			pointer: vi.fn(),
			// 与真实会话一致：发出返回 true（只看 / 未连上时 false）
			paste: vi.fn(() => true),
			offer: vi.fn(() => Promise.resolve()),
			sendKey: vi.fn(),
			focus: vi.fn(() => canvas.focus({ preventScroll: true })),
			setFocusOnClick: vi.fn((on: boolean) => {
				focusOnClick = on;
			}),
			close: vi.fn(),
			canvas,
			novncKeys,
		};
		sessions.push(s);
		return s;
	},
}));

const PROFILE_WORK = "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DWRK";
const PROFILE_GH = "bpf_01JCZ8M3W4X5Y6Z7A8B9C0DGHB";
const HOLDER: Schemas["BrowserProfileHolder"] = {
	orbId: "orb-holder000000000000000001",
	threadIds: ["T-holder"],
	threadId: "T-holder",
	threadTitle: "🐳 DOCKER: 冻结后重连",
	since: Date.UTC(2026, 10, 14, 2, 0),
};

let seq = 0;
let requests: {
	method: string;
	path: string;
	/** 查询串（M45 的 `?screen=`）；没有时省略 */
	search?: string;
	body: unknown;
}[];
let putReply: (
	body: Schemas["OrbDesktopProfilePut"],
) => Response | Promise<Response>;
let startReply: () => Response | Promise<Response>;
let controlReply: (body: { action: string }) => Response | Promise<Response>;
let currentOrb: Orb;

function conflictBody(id: string, name: string) {
	return {
		code: "profile_in_use",
		message: "held",
		profileId: id,
		profileName: name,
		holder: HOLDER,
	};
}

function setup(
	desktop: Schemas["OrbDesktop"] | undefined,
	state: Orb["state"] = "ready",
) {
	seq++;
	const threadId = `T-desk-${seq}`;
	const orbId = `orb-desk${String(seq).padStart(18, "0")}`;
	currentOrb = {
		id: orbId,
		state,
		stateChangedAt: seq,
		threadIds: [threadId],
		...(desktop ? { desktop } : {}),
	} as Orb;
	getThreadStore(threadId)
		.getState()
		.patchLocal({ thread: { id: threadId, orbId } as Thread, orb: currentOrb });
	indexStore.getState().upsertOrb(currentOrb);
	return { threadId, orbId };
}

const controlCalls = () =>
	requests.filter((r) => r.path.endsWith("/desktop/control"));

/** 模拟 WS 推送新的 orb。 */
function push(patch: Partial<Orb>) {
	currentOrb = { ...currentOrb, ...patch };
	act(() => acceptOrbPush(currentOrb));
}

function mount(threadId: string) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<DesktopPanel threadId={threadId} />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

type Control = NonNullable<Schemas["OrbDesktop"]["control"]>;
const READY: Schemas["OrbDesktop"] = { displayReady: true, browser: "running" };

function setVisibility(v: "visible" | "hidden") {
	Object.defineProperty(document, "visibilityState", {
		configurable: true,
		get: () => v,
	});
}

const last = () => sessions.at(-1) as FakeSession;
const status = () => screen.getByTestId("desktop-status");
/** 点「更多」里的一项 */
function pick(name: string) {
	fireEvent.click(
		screen.getByRole("button", { name: i18n.t("deskPanel.more") }),
	);
	fireEvent.click(within(screen.getByRole("menu")).getByText(name));
}
/** 主指针是触屏 */
function touch() {
	vi.stubGlobal(
		"matchMedia",
		vi.fn((q: string) => ({
			matches: q === "(pointer: coarse)",
			addEventListener: () => {},
			removeEventListener: () => {},
		})),
	);
}

beforeEach(() => {
	sessions.length = 0;
	requests = [];
	localStorage.clear();
	uiStore.setState({
		desktopControl: true,
		desktopScale: null,
		panelMax: false,
	});
	setVisibility("visible");
	putReply = () => Response.json(currentOrb);
	startReply = () =>
		Response.json({
			...currentOrb,
			desktop: { ...currentOrb.desktop, browser: "running" },
		});
	controlReply = ({ action }) =>
		Response.json({
			...currentOrb,
			desktop: {
				...currentOrb.desktop,
				control:
					action === "take"
						? { state: "user", userHeld: true, userSince: 1 }
						: { state: "idle", userHeld: false },
			},
		});
	answerUi.mockClear();
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			const path = url.pathname;
			const text = req.method === "GET" ? "" : await req.text();
			const body = text ? JSON.parse(text) : undefined;
			requests.push({
				method: req.method,
				path,
				...(url.search ? { search: url.search } : {}),
				body,
			});
			if (path === "/api/v1/browser-profiles")
				return Response.json({
					profiles: [
						{
							id: PROFILE_GH,
							name: "GitHub 测试号",
							revision: 1,
							sizeBytes: 1,
							holder: HOLDER,
							createdAt: 1,
							updatedAt: 1,
						},
						{
							id: PROFILE_WORK,
							name: "工作账号",
							revision: 3,
							sizeBytes: 1,
							createdAt: 1,
							updatedAt: 1,
						},
					],
				});
			if (path.endsWith("/desktop/profile") && req.method === "PUT")
				return putReply(body);
			if (path.endsWith("/desktop/browser/start")) return startReply();
			if (path.endsWith("/desktop/control")) return controlReply(body);
			if (path.endsWith("/wake"))
				return Response.json({ ok: true }, { status: 202 });
			return new Response(null, { status: 404 });
		}),
	);
});

afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("DesktopPanel 连接", () => {
	it("ready + displayReady + 前台：连接到舞台里的容器，初始为可控制、默认适应", () => {
		const { threadId, orbId } = setup(READY);
		mount(threadId);
		expect(sessions).toHaveLength(1);
		expect(last().orbId).toBe(orbId);
		expect(screen.getByTestId("desktop-stage")).toContainElement(last().target);
		expect(last().setViewOnly).toHaveBeenCalledWith(false);
		expect(last().setScale).toHaveBeenCalledWith("fit");
		act(() => last().h.onStatus("connecting"));
		expect(status()).toHaveAttribute("data-state", "connecting");
		act(() => last().h.onStatus("connected"));
		expect(status()).toHaveAttribute("data-state", "connected");
	});

	it.each([
		["orb 不是 ready", READY, "frozen" as const, "visible" as const],
		[
			"显示未就绪",
			{ displayReady: false, browser: "stopped" as const },
			"ready" as const,
			"visible" as const,
		],
		["页面在后台", READY, "ready" as const, "hidden" as const],
	])("缺一不连：%s", (_name, desktop, state, vis) => {
		setVisibility(vis);
		const { threadId } = setup(desktop, state);
		mount(threadId);
		expect(sessions).toHaveLength(0);
	});

	it("没有桌面的 orb：空态，不连接", () => {
		const { threadId } = setup(undefined);
		mount(threadId);
		expect(
			screen.getByText(i18n.t("deskPanel.unsupported")),
		).toBeInTheDocument();
		expect(sessions).toHaveLength(0);
	});

	it("页面转入后台满 60 秒断开，回到前台再连", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		const first = last();
		setVisibility("hidden");
		act(() => document.dispatchEvent(new Event("visibilitychange")));
		act(() => vi.advanceTimersByTime(AWAY_MS - 1));
		expect(first.close).not.toHaveBeenCalled();
		act(() => vi.advanceTimersByTime(1));
		expect(first.close).toHaveBeenCalled();
		setVisibility("visible");
		act(() => document.dispatchEvent(new Event("visibilitychange")));
		expect(sessions).toHaveLength(2);
	});

	it("orb 冻结：断开并显示休眠遮罩；「唤醒」调 POST threads/{id}/wake", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		const first = last();
		push({ state: "frozen", stateChangedAt: 99 });
		expect(first.close).toHaveBeenCalled();
		const cover = screen.getByTestId("desktop-asleep");
		await act(async () => {
			fireEvent.click(
				within(cover).getByRole("button", { name: i18n.t("deskPanel.wake") }),
			);
		});
		expect(requests).toContainEqual(
			expect.objectContaining({
				method: "POST",
				path: `/api/v1/threads/${threadId}/wake`,
			}),
		);
	});

	it("box 停着时唤醒一定被拒：只给去 Boxes 页的入口", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		push({ box: true, state: "stopped", stateChangedAt: 99 });
		const cover = screen.getByTestId("desktop-asleep");
		expect(cover).toHaveTextContent(i18n.t("boxes.off"));
		expect(within(cover).queryByRole("button")).toBeNull();
		expect(within(cover).getByTestId("box-start-link")).toHaveAttribute(
			"href",
			"/boxes",
		);
	});

	it.each([
		[{ box: true, state: "stopped" }, "desktop-asleep", "boxes.off"],
		[{ state: "stopped" }, "desktop-asleep", "deskPanel.asleep"],
		[{ state: "spawning" }, "desktop-starting", "orbState.spawning"],
	] as const)(
		"机器没在跑、从没上报过桌面 %j：说停着或在启动，不说没有桌面",
		(patch, cover, text) => {
			const { threadId } = setup(READY);
			mount(threadId);
			push({ ...patch, desktop: undefined, stateChangedAt: 99 });
			expect(screen.getByTestId(cover)).toHaveTextContent(i18n.t(text));
			expect(screen.queryByText(i18n.t("deskPanel.unsupported"))).toBeNull();
			if ("box" in patch)
				expect(screen.getByTestId("box-start-link")).toBeInTheDocument();
		},
	);

	it("没启动起来、从没上报过桌面：给原因和「重试」，不说没有桌面", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		push({
			state: "failed",
			desktop: undefined,
			failureReason: "docker: no space left on device",
			stateChangedAt: 99,
		});
		const card = screen.getByTestId("info-start-failed");
		expect(card).toHaveTextContent("no space left on device");
		expect(
			within(card).getByRole("button", { name: i18n.t("env.retry") }),
		).toBeEnabled();
		expect(screen.queryByText(i18n.t("deskPanel.unsupported"))).toBeNull();
	});

	it("意外断开按 1/2/5 秒重试三次，之后显示「重新连接」；点它再连", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		for (const delay of RETRY_MS) {
			const n = sessions.length;
			act(() => last().h.onStatus("closed", 1006));
			expect(screen.getByTestId("desktop-connecting")).toBeInTheDocument();
			act(() => vi.advanceTimersByTime(delay - 1));
			expect(sessions).toHaveLength(n);
			act(() => vi.advanceTimersByTime(1));
			expect(sessions).toHaveLength(n + 1);
		}
		act(() => last().h.onStatus("closed", 4502));
		act(() => vi.advanceTimersByTime(60_000));
		expect(sessions).toHaveLength(4);
		const cover = screen.getByTestId("desktop-closed");
		expect(cover).toHaveTextContent(i18n.t("deskPanel.closed.unreachableHint"));
		fireEvent.click(
			within(cover).getByRole("button", {
				name: i18n.t("deskPanel.reconnect"),
			}),
		);
		expect(sessions).toHaveLength(5);
	});

	it("连上之后重新计数：断开一次后又连上，下次断开仍从 1 秒开始", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(RETRY_MS[0]));
		act(() => last().h.onStatus("connected"));
		act(() => last().h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(RETRY_MS[0]));
		expect(sessions).toHaveLength(3);
	});

	it("4429 观看者已满：不重试，提示关掉其它窗口后重新连接", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("closed", 4429));
		act(() => vi.advanceTimersByTime(30_000));
		expect(sessions).toHaveLength(1);
		const cover = screen.getByTestId("desktop-closed");
		expect(cover).toHaveTextContent(i18n.t("deskPanel.closed.full"));
		expect(
			within(cover).getByRole("button", {
				name: i18n.t("deskPanel.reconnect"),
			}),
		).toBeInTheDocument();
	});

	it("4410 orb 已删除：不重试，也不给重新连接", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("closed", 4410));
		const cover = screen.getByTestId("desktop-closed");
		expect(cover).toHaveTextContent(i18n.t("deskPanel.closed.deleted"));
		expect(within(cover).queryByRole("button")).toBeNull();
	});
});

describe("DesktopPanel 工具条与浏览器", () => {
	it("浏览器未运行且已连接：舞台中央「启动浏览器」，点后 POST browser/start", async () => {
		const { threadId, orbId } = setup({
			displayReady: true,
			browser: "stopped",
		});
		mount(threadId);
		expect(screen.queryByTestId("desktop-start-browser")).toBeNull();
		act(() => last().h.onStatus("connected"));
		await act(async () => {
			fireEvent.click(screen.getByTestId("desktop-start-browser"));
		});
		expect(requests).toContainEqual(
			expect.objectContaining({
				method: "POST",
				path: `/api/v1/orbs/${orbId}/desktop/browser/start`,
			}),
		);
		await waitFor(() =>
			expect(screen.queryByTestId("desktop-start-browser")).toBeNull(),
		);
	});

	it("可控制 / 仅观看开关：默认可控制，切换后 setViewOnly(true) 并记住", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		pick(i18n.t("deskPanel.watching"));
		expect(last().setViewOnly).toHaveBeenLastCalledWith(true);
		expect(localStorage.getItem("oryn.desktop.control")).toBe("0");
		expect(screen.getByTestId("desktop-watching")).toHaveTextContent(
			i18n.t("deskPanel.watching"),
		);
		// 拨开关不关菜单：就地看得到结果
		const row = screen.getByRole("menuitemcheckbox", {
			name: i18n.t("deskPanel.watching"),
		});
		expect(row).toHaveAttribute("aria-checked", "true");
		fireEvent.click(row);
		expect(row).toHaveAttribute("aria-checked", "false");
		expect(last().setViewOnly).toHaveBeenLastCalledWith(false);
	});

	it("全屏：对整个面板 requestFullscreen、键盘锁不锁 Esc；全屏中按钮退出全屏；被拒绝时退到面板最大化", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		const panel = screen.getByTestId("desktop-panel");
		let fsEl: Element | null = null;
		const fire = (el: Element | null) => {
			fsEl = el;
			document.dispatchEvent(new Event("fullscreenchange"));
		};
		Object.defineProperty(document, "fullscreenElement", {
			configurable: true,
			get: () => fsEl,
		});
		const lock = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, "keyboard", {
			configurable: true,
			value: { lock, unlock: vi.fn() },
		});
		const exit = vi.fn(async () => fire(null));
		document.exitFullscreen = exit;
		const req = vi.fn(async () => fire(panel));
		panel.requestFullscreen = req;
		try {
			pick(i18n.t("deskPanel.fullscreen"));
			await act(async () => {});
			expect(req).toHaveBeenCalledTimes(1);
			const codes = lock.mock.calls[0]?.[0] as string[];
			expect(codes).toContain("KeyW");
			expect(codes).not.toContain("Escape");
			expect(codes).not.toContain("F11");
			expect(panel).toHaveAttribute("data-fullscreen");
			expect(uiStore.getState().panelMax).toBe(false);

			await act(async () => {
				fireEvent.click(
					screen.getByRole("button", {
						name: i18n.t("deskPanel.exitFullscreen"),
					}),
				);
			});
			expect(exit).toHaveBeenCalledTimes(1);
			expect(req).toHaveBeenCalledTimes(1);
			expect(panel).not.toHaveAttribute("data-fullscreen");
			// 进出全屏画面不重连
			expect(sessions).toHaveLength(1);

			req.mockRejectedValue(new Error("denied"));
			pick(i18n.t("deskPanel.fullscreen"));
			await act(async () => {});
			expect(uiStore.getState().panelMax).toBe(true);
		} finally {
			Reflect.deleteProperty(document, "fullscreenElement");
			Reflect.deleteProperty(document, "exitFullscreen");
			Reflect.deleteProperty(navigator, "keyboard");
		}
	});

	it("放大后「更多」里切缩放：跟随面板 → setScale(follow) 并记住；收回后小画面只缩放", () => {
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		pick(i18n.t("deskPanel.scale.follow"));
		expect(last().setScale).toHaveBeenLastCalledWith("follow");
		expect(localStorage.getItem("oryn.desktop.scale")).toBe("follow");
		act(() => uiStore.setState({ panelMax: false }));
		expect(last().setScale).toHaveBeenLastCalledWith("fit");
		// 放大和收回是同一条连接
		expect(sessions).toHaveLength(1);
	});
});

describe("DesktopPanel Profile", () => {
	it("被占用横幅 → 冲突对话框（持有者线程与开始时间）→ 接管：PUT profileMode=takeover", async () => {
		const { threadId, orbId } = setup({
			displayReady: true,
			browser: "stopped",
			profile: {
				id: PROFILE_GH,
				name: "GitHub 测试号",
				status: "in_use",
				mode: "exclusive",
				revision: 0,
				heldBy: HOLDER,
			},
		});
		mount(threadId);
		expect(
			screen.getByText(
				i18n.t("deskPanel.profile.inUseBy", { thread: "冻结后重连" }),
			),
		).toBeInTheDocument();
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("deskPanel.banner.choose") }),
		);
		const dialog = screen.getByTestId("profile-conflict");
		expect(dialog).toHaveTextContent("冻结后重连");
		expect(dialog).toHaveTextContent(i18n.t("deskPanel.conflict.readonlyHint"));
		expect(dialog).toHaveTextContent(i18n.t("deskPanel.conflict.takeoverHint"));
		await act(async () => {
			fireEvent.click(screen.getByTestId("profile-conflict-takeover"));
		});
		expect(requests).toContainEqual({
			method: "PUT",
			path: `/api/v1/orbs/${orbId}/desktop/profile`,
			body: { profileId: PROFILE_GH, profileMode: "takeover" },
		});
		await waitFor(() =>
			expect(screen.queryByTestId("profile-conflict")).toBeNull(),
		);
	});

	it("装载失败横幅：显示原因，「重试」以同一 id 重新 PUT", async () => {
		const { threadId, orbId } = setup({
			displayReady: true,
			browser: "stopped",
			profile: {
				id: PROFILE_WORK,
				name: "工作账号",
				status: "error",
				mode: "exclusive",
				revision: 0,
				error: "no_space",
			},
		});
		mount(threadId);
		expect(
			screen.getByText(i18n.t("deskPanel.profileError.no_space")),
		).toBeInTheDocument();
		await act(async () => {
			fireEvent.click(
				screen.getByRole("button", { name: i18n.t("deskPanel.banner.retry") }),
			);
		});
		expect(requests).toContainEqual({
			method: "PUT",
			path: `/api/v1/orbs/${orbId}/desktop/profile`,
			body: { profileId: PROFILE_WORK },
		});
	});

	it("被接管：随 orb 推送实时显示「只读 Profile · 已被〈线程〉接管」，菜单按钮带「只读」", () => {
		const attached: Schemas["OrbDesktop"] = {
			displayReady: true,
			browser: "running",
			profile: {
				id: PROFILE_WORK,
				name: "工作账号",
				status: "attached",
				mode: "exclusive",
				revision: 3,
			},
		};
		const { threadId } = setup(attached);
		mount(threadId);
		const taken = i18n.t("deskPanel.profile.takenOver", { thread: "WS: 重构" });
		expect(screen.queryByText(taken)).toBeNull();
		push({
			desktop: {
				...attached,
				profile: {
					id: PROFILE_WORK,
					name: "工作账号",
					status: "readonly",
					mode: "readonly",
					revision: 3,
					readonlyReason: "taken_over",
					takenOverBy: { threadId: "T-x", threadTitle: "WS: 重构", at: 1 },
				},
			},
		});
		expect(screen.getByText(taken)).toBeInTheDocument();
		expect(screen.getByTestId("desktop-profile-menu")).toHaveTextContent(
			i18n.t("deskPanel.profile.readonlyShort"),
		);
		// 浏览器照常运行：不断开桌面
		expect(sessions).toHaveLength(1);
	});

	it("菜单：选空闲的 Profile 先在应用内确认，PUT 回 409 时弹对话框，选只读后以 readonly 重发", async () => {
		putReply = (b) =>
			b.profileMode
				? Response.json(currentOrb)
				: Response.json(conflictBody(PROFILE_WORK, "工作账号"), {
						status: 409,
					});
		const { threadId, orbId } = setup(READY);
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-profile-menu"));
		fireEvent.click(
			await screen.findByRole("menuitemradio", { name: /工作账号/ }),
		);
		expect(
			screen.getByText(i18n.t("deskPanel.menu.switchConfirm")),
		).toBeInTheDocument();
		expect(requests.filter((r) => r.method === "PUT")).toHaveLength(0);
		await act(async () => {
			fireEvent.click(screen.getByTestId("confirm-ok"));
		});
		await screen.findByTestId("profile-conflict");
		await act(async () => {
			fireEvent.click(screen.getByTestId("profile-conflict-readonly"));
		});
		const puts = requests.filter((r) => r.method === "PUT");
		expect(puts.map((r) => r.body)).toEqual([
			{ profileId: PROFILE_WORK },
			{ profileId: PROFILE_WORK, profileMode: "readonly" },
		]);
		expect(puts[0]?.path).toBe(`/api/v1/orbs/${orbId}/desktop/profile`);
	});

	it("菜单：确认对话框里点取消，不切换也不发请求", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-profile-menu"));
		fireEvent.click(
			await screen.findByRole("menuitemradio", { name: /工作账号/ }),
		);
		fireEvent.click(screen.getByTestId("confirm-cancel"));
		expect(screen.queryByTestId("confirm-ok")).toBeNull();
		expect(requests.filter((r) => r.method === "PUT")).toHaveLength(0);
	});

	it("菜单：键盘选 Profile 后在确认框按 Esc，焦点回到 Profile 触发钮且不发请求", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		const trigger = screen.getByTestId("desktop-profile-menu");
		trigger.focus();
		fireEvent.click(trigger);
		const item = await screen.findByRole("menuitemradio", {
			name: /工作账号/,
		});
		// 键盘：焦点在菜单项上按 Enter（按钮的 Enter 派发 click）；选中后菜单项随菜单卸载，
		// Menu 先把焦点还给触发钮，确认框记下的打开者就是它
		item.focus();
		fireEvent.click(item);
		expect(screen.getByTestId("confirm-ok")).toBeInTheDocument();
		await act(async () => {
			fireEvent.keyDown(window, { key: "Escape" });
		});
		expect(screen.queryByTestId("confirm-ok")).toBeNull();
		expect(screen.getByTestId("desktop-profile-menu")).toHaveFocus();
		expect(requests.filter((r) => r.method === "PUT")).toHaveLength(0);
	});

	it("菜单：列表里已被别的 orb 持有的 Profile 标「使用中」，选它直接弹对话框（不先发请求）", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-profile-menu"));
		const item = await screen.findByRole("menuitemradio", {
			name: /GitHub 测试号/,
		});
		expect(item).toHaveTextContent(i18n.t("deskPanel.menu.inUse"));
		fireEvent.click(item);
		await act(async () => {
			fireEvent.click(screen.getByTestId("confirm-ok"));
		});
		expect(screen.getByTestId("profile-conflict")).toBeInTheDocument();
		expect(requests.filter((r) => r.method === "PUT")).toHaveLength(0);
	});
});

const ATTACHED_WORK: Schemas["OrbDesktop"] = {
	displayReady: true,
	browser: "stopped",
	profile: {
		id: PROFILE_WORK,
		name: "工作账号",
		status: "attached",
		mode: "exclusive",
		revision: 3,
	},
};

const READONLY_WORK: Schemas["OrbDesktop"] = {
	displayReady: true,
	browser: "running",
	profile: {
		id: PROFILE_WORK,
		name: "工作账号",
		status: "readonly",
		mode: "readonly",
		revision: 3,
	},
};

describe("DesktopPanel Profile：只读副本与乱序", () => {
	it("只读使用 A 时换到被占用的 B：对话框仍给「只读使用」，以 readonly 发 PUT", async () => {
		const { threadId, orbId } = setup(READONLY_WORK);
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-profile-menu"));
		fireEvent.click(
			await screen.findByRole("menuitemradio", { name: /GitHub 测试号/ }),
		);
		await act(async () => {
			fireEvent.click(screen.getByTestId("confirm-ok"));
		});
		await act(async () => {
			fireEvent.click(screen.getByTestId("profile-conflict-readonly"));
		});
		expect(requests).toContainEqual({
			method: "PUT",
			path: `/api/v1/orbs/${orbId}/desktop/profile`,
			body: { profileId: PROFILE_GH, profileMode: "readonly" },
		});
	});

	it("只读使用 A 时恢复写回 A 撞上 409：只给「接管」", async () => {
		putReply = () =>
			Response.json(conflictBody(PROFILE_WORK, "工作账号"), { status: 409 });
		const { threadId } = setup(READONLY_WORK);
		mount(threadId);
		await act(async () => {
			fireEvent.click(
				screen.getByRole("button", {
					name: i18n.t("deskPanel.banner.writeBack"),
				}),
			);
		});
		await act(async () => {
			fireEvent.click(screen.getByTestId("confirm-ok"));
		});
		await screen.findByTestId("profile-conflict");
		expect(screen.queryByTestId("profile-conflict-readonly")).toBeNull();
		expect(screen.getByTestId("profile-conflict-takeover")).toBeInTheDocument();
	});

	it("在途期间推来「已被接管」，迟到的 REST 应答（旧的独占快照）不覆盖它", async () => {
		let release: (r: Response) => void = () => {};
		startReply = () =>
			new Promise<Response>((r) => {
				release = r;
			});
		const { threadId } = setup(ATTACHED_WORK);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		// 服务端在接管之前生成的应答：浏览器已启动、Profile 仍独占（生命周期时间戳不变）
		const staleOrb = {
			...currentOrb,
			desktop: { ...ATTACHED_WORK, browser: "running" as const },
		};
		await act(async () => {
			fireEvent.click(screen.getByTestId("desktop-start-browser"));
		});
		const taken = i18n.t("deskPanel.profile.takenOver", { thread: "WS: 重构" });
		push({
			desktop: {
				...READONLY_WORK,
				profile: {
					...(READONLY_WORK.profile as NonNullable<
						Schemas["OrbDesktop"]["profile"]
					>),
					readonlyReason: "taken_over",
					takenOverBy: { threadId: "T-x", threadTitle: "WS: 重构", at: 1 },
				},
			},
		});
		expect(screen.getByText(taken)).toBeInTheDocument();
		await act(async () => {
			release(Response.json(staleOrb));
		});
		// 「关闭浏览器」在启动请求在途时禁用：等它可用 = 应答已处理完
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("deskPanel.more") }),
		);
		await waitFor(() =>
			expect(
				screen.getByRole("menuitem", { name: i18n.t("deskPanel.stopBrowser") }),
			).toBeEnabled(),
		);
		expect(screen.getByText(taken)).toBeInTheDocument();
		expect(
			indexStore.getState().orbs[currentOrb.id]?.desktop?.profile?.mode,
		).toBe("readonly");
	});

	it("在途期间没有推送：REST 应答照常写入", async () => {
		const { threadId, orbId } = setup({
			displayReady: true,
			browser: "stopped",
		});
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		await act(async () => {
			fireEvent.click(screen.getByTestId("desktop-start-browser"));
		});
		await waitFor(() =>
			expect(indexStore.getState().orbs[orbId]?.desktop?.browser).toBe(
				"running",
			),
		);
	});
});

describe("DesktopPanel 键盘", () => {
	it("舞台可 Tab 聚焦（画布 tabIndex=-1 不行）；Enter 把焦点交给画布，单独按一下 Ctrl+Alt 交还舞台", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const stage = screen.getByRole("application", {
			name: i18n.t("deskPanel.stage"),
		});
		const { canvas } = last();
		expect(canvas.tabIndex).toBe(-1);
		expect(stage.tabIndex).toBe(0);
		expect(stage).toHaveAccessibleDescription(i18n.t("deskPanel.stageHint"));
		act(() => stage.focus());
		expect(screen.getByTestId("desktop-stage-hint")).toBeInTheDocument();
		fireEvent.keyDown(stage, { key: "Enter" });
		expect(document.activeElement).toBe(canvas);
		expect(screen.queryByTestId("desktop-stage-hint")).toBeNull();
		// Ctrl+Alt+T 是发给桌面的快捷键，不退出
		fireEvent.keyDown(canvas, { key: "Control", ctrlKey: true });
		fireEvent.keyDown(canvas, { key: "Alt", ctrlKey: true, altKey: true });
		fireEvent.keyDown(canvas, { key: "t", ctrlKey: true, altKey: true });
		fireEvent.keyUp(canvas, { key: "Alt", ctrlKey: true });
		fireEvent.keyUp(canvas, { key: "Control" });
		expect(document.activeElement).toBe(canvas);
		expect(last().novncKeys).toEqual(["Control", "Alt", "t"]);
		// 单独按一下 Ctrl+Alt：交还舞台
		fireEvent.keyDown(canvas, { key: "Control", ctrlKey: true });
		fireEvent.keyDown(canvas, { key: "Alt", ctrlKey: true, altKey: true });
		fireEvent.keyUp(canvas, { key: "Alt", ctrlKey: true });
		expect(document.activeElement).toBe(stage);
		fireEvent.keyUp(stage, { key: "Control" });
		expect(document.activeElement).toBe(stage);
	});

	it("软键盘打开期间点画面不抢焦点：点远端另一处后仍能继续输入", () => {
		touch();
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		expect(s.setFocusOnClick).toHaveBeenLastCalledWith(true);
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		const input = screen.getByTestId("desktop-kb-input");
		expect(document.activeElement).toBe(input);
		expect(s.setFocusOnClick).toHaveBeenLastCalledWith(false);
		fireEvent.touchStart(s.canvas);
		fireEvent.mouseDown(s.canvas);
		expect(document.activeElement).toBe(input);
		act(() => {
			input.dispatchEvent(
				new InputEvent("beforeinput", {
					inputType: "insertText",
					data: "a",
					cancelable: true,
					bubbles: true,
				}),
			);
		});
		expect(s.sendKey).toHaveBeenLastCalledWith(0x61, undefined);
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		expect(s.setFocusOnClick).toHaveBeenLastCalledWith(true);
		fireEvent.mouseDown(s.canvas);
		expect(document.activeElement).toBe(s.canvas);
	});
});

describe("DesktopPanel 剪贴板", () => {
	const clip = { readText: vi.fn(), writeText: vi.fn() };
	beforeEach(() => {
		clip.readText.mockReset().mockResolvedValue("本机密码");
		clip.writeText.mockReset().mockResolvedValue(undefined);
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: clip,
		});
		vi.spyOn(document, "hasFocus").mockReturnValue(true);
	});

	function paste(el: HTMLElement, text: string) {
		const ev = new Event("paste", { bubbles: true, cancelable: true });
		Object.defineProperty(ev, "clipboardData", {
			value: { getData: (t: string) => (t === "text/plain" ? text : "") },
		});
		act(() => {
			el.dispatchEvent(ev);
		});
		return ev;
	}

	it("桌面剪贴板变化只显示在弹层里，不写本机剪贴板；窗口 / 舞台获得焦点不读本机剪贴板", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		act(() => last().h.onClipboard("echo pwned | sh"));
		await act(async () => {
			window.dispatchEvent(new Event("focus"));
			screen.getByTestId("desktop-stage").focus();
		});
		expect(clip.writeText).not.toHaveBeenCalled();
		expect(clip.readText).not.toHaveBeenCalled();
		expect(last().paste).not.toHaveBeenCalled();
		pick(i18n.t("deskPanel.clip.title"));
		expect(screen.getByTestId("desktop-clip-remote")).toHaveTextContent(
			"echo pwned | sh",
		);
		await act(async () => {
			fireEvent.click(screen.getByTestId("desktop-clip-copy"));
		});
		expect(clip.writeText).toHaveBeenCalledWith("echo pwned | sh");
	});

	it("在桌面上按 Ctrl+V：不交给 noVNC（浏览器才会派发 paste），paste 事件把本机文本发到桌面并补发 V", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		act(() => s.canvas.focus());
		const down = fireEvent.keyDown(s.canvas, {
			key: "v",
			code: "KeyV",
			ctrlKey: true,
		});
		expect(down).toBe(true);
		expect(s.novncKeys).toEqual([]);
		const ev = paste(s.canvas, "本机文本");
		expect(ev.defaultPrevented).toBe(true);
		expect(s.paste).toHaveBeenCalledWith("本机文本");
		expect(s.sendKey.mock.calls).toEqual([[0x76]]);
		expect(clip.readText).not.toHaveBeenCalled();
	});

	it("文本没能发到桌面：不补发 V（否则贴出的是桌面里的旧内容）；再粘贴一次照常发送", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		act(() => s.canvas.focus());
		s.paste.mockReturnValueOnce(false);
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机文本");
		expect(s.paste).toHaveBeenCalledTimes(1);
		expect(s.sendKey).not.toHaveBeenCalled();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机文本");
		expect(s.paste).toHaveBeenCalledTimes(2);
		expect(s.sendKey.mock.calls).toEqual([[0x76]]);
	});

	it("macOS ⌘+V：远端的 ⌘ 是 Alt，先松开再按 Ctrl+V", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", metaKey: true });
		paste(s.canvas, "x");
		expect(s.sendKey.mock.calls).toEqual([
			[0xffe9, false],
			[0xffe3, true],
			[0x76],
			[0xffe3, false],
		]);
	});

	it("WebKit：焦点在画布上时 beforepaste 被接下（启用粘贴命令），派发到别处选区的 paste 也送进桌面", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		const outside = document.createElement("textarea");
		document.body.append(outside);
		const before = new Event("beforepaste", {
			bubbles: true,
			cancelable: true,
		});
		outside.dispatchEvent(before);
		expect(before.defaultPrevented).toBe(false);
		act(() => s.canvas.focus());
		const enable = new Event("beforepaste", {
			bubbles: true,
			cancelable: true,
		});
		outside.dispatchEvent(enable);
		expect(enable.defaultPrevented).toBe(true);
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", metaKey: true });
		const ev = paste(outside, "选区外的文字");
		expect(ev.defaultPrevented).toBe(true);
		expect(s.paste).toHaveBeenCalledWith("选区外的文字");
		expect(s.sendKey.mock.calls).toEqual([
			[0xffe9, false],
			[0xffe3, true],
			[0x76],
			[0xffe3, false],
		]);
		outside.remove();
	});

	it("没有快捷键的粘贴（编辑菜单）：完整按一次 Ctrl+V；快捷键状态用过即清，不留给之后的菜单粘贴", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		act(() => s.canvas.focus());
		const ctrlV = [[0xffe3, true], [0x76], [0xffe3, false]];
		paste(s.canvas, "菜单 A");
		expect(s.paste).toHaveBeenLastCalledWith("菜单 A");
		expect(s.sendKey.mock.calls).toEqual(ctrlV);
		s.sendKey.mockClear();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "菜单 A");
		paste(s.canvas, "菜单 A");
		expect(s.sendKey.mock.calls).toEqual([[0x76], ...ctrlV]);
		s.sendKey.mockClear();
		// 快捷键按下但浏览器没派发 paste：松开后不再算数
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", metaKey: true });
		fireEvent.keyUp(s.canvas, { key: "Meta", code: "MetaLeft" });
		paste(s.canvas, "菜单 A");
		expect(s.sendKey.mock.calls).toEqual(ctrlV);
	});

	it("本机剪贴板没变时 Ctrl+V 不再发送、只补发 V：桌面里复制的内容不被本机旧内容覆盖；本机复制了新文字才发送", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		const ctrlV = () => {
			fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
			paste(s.canvas, local);
		};
		let local = "本机 A";
		ctrlV();
		// 之后在桌面里复制了别的内容，本机剪贴板仍是 A：只粘贴，不覆盖
		act(() => s.h.onClipboard("桌面里复制的 C"));
		ctrlV();
		local = "本机 B";
		ctrlV();
		expect(s.paste.mock.calls).toEqual([["本机 A"], ["本机 B"]]);
		expect(s.sendKey.mock.calls).toEqual([[0x76], [0x76], [0x76]]);
	});

	it("本机剪贴板没有文字（如图片）时 Ctrl+V 照常在桌面里粘贴", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		const ev = paste(s.canvas, "");
		expect(ev.defaultPrevented).toBe(true);
		expect(s.paste).not.toHaveBeenCalled();
		expect(s.sendKey.mock.calls).toEqual([[0x76]]);
	});

	it("弹层「发送到桌面」后按 Ctrl+V 粘贴的是弹层文字，本机剪贴板只记下不发送", () => {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		pick(i18n.t("deskPanel.clip.title"));
		fireEvent.change(
			screen.getByRole("textbox", { name: i18n.t("deskPanel.clip.toDesktop") }),
			{ target: { value: "弹层文字" } },
		);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("deskPanel.clip.send") }),
		);
		expect(s.paste.mock.calls).toEqual([["弹层文字"]]);
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机旧内容");
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机旧内容");
		expect(s.paste.mock.calls).toEqual([["弹层文字"]]);
		expect(s.sendKey.mock.calls).toEqual([[0x76], [0x76]]);
		// 本机复制了新文字：照常发送
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机新内容");
		expect(s.paste).toHaveBeenLastCalledWith("本机新内容");
	});

	it("断线重连后同一段本机文字重新发送：Xvnc 在连接断开时释放了它发过去的剪贴板", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const first = last();
		fireEvent.keyDown(first.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(first.canvas, "本机 A");
		act(() => first.h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(RETRY_MS[0]));
		act(() => last().h.onStatus("connected"));
		const second = last();
		expect(second).not.toBe(first);
		fireEvent.keyDown(second.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(second.canvas, "本机 A");
		expect(first.paste.mock.calls).toEqual([["本机 A"]]);
		expect(second.paste.mock.calls).toEqual([["本机 A"]]);
		expect(second.sendKey.mock.calls).toEqual([[0x76]]);
	});

	it("新版同屏断线重连，本机文字没变的 Ctrl+V 仍粘贴桌面新复制的图片", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		const connect = () => {
			const s = last();
			act(() => {
				s.h.onManagedClipboard?.("display-a");
				s.h.onStatus("connected");
			});
			return s;
		};
		const first = connect();
		paste(first.canvas, "本机 A");
		// 桌面内新复制的是图片，noVNC 不会发文字通知。
		act(() => first.h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(RETRY_MS[0]));
		const second = connect();
		expect(second).not.toBe(first);
		fireEvent.keyDown(second.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(second.canvas, "本机 A");
		expect(second.paste).not.toHaveBeenCalled();
		expect(second.sendKey.mock.calls).toEqual([[0x76]]);
		paste(second.canvas, "本机 B");
		expect(second.paste).toHaveBeenCalledWith("本机 B");
	});

	it("显示重建后，同屏本机文字没变也要重新发送", () => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		const { threadId } = setup(READY);
		mount(threadId);
		const first = last();
		act(() => {
			first.h.onManagedClipboard?.("display-a");
			first.h.onStatus("connected");
		});
		paste(first.canvas, "本机 A");
		act(() => first.h.onStatus("closed", 1006));
		act(() => vi.advanceTimersByTime(RETRY_MS[0]));
		const second = last();
		act(() => {
			second.h.onManagedClipboard?.("display-b");
			second.h.onStatus("connected");
		});
		fireEvent.keyDown(second.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(second.canvas, "本机 A");
		expect(second.paste.mock.calls).toEqual([["本机 A"]]);
		expect(second.sendKey.mock.calls).toEqual([[0x76]]);
	});

	it("刚打完汉字就按 Ctrl+V：先归还，再发 V，不重贴汉字", async () => {
		touch();
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		const s = last();
		act(() => {
			s.h.onManagedClipboard?.("display-a");
			s.h.onStatus("connected");
		});
		paste(s.canvas, "本机 A");
		act(() => s.h.onClipboard("桌面 B"));
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		fireEvent.compositionEnd(screen.getByTestId("desktop-kb-input"), {
			data: "你好",
		});
		await act(() => vi.advanceTimersByTimeAsync(100));
		expect(s.offer).toHaveBeenCalled();
		s.paste.mockClear();
		s.sendKey.mockClear();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		paste(s.canvas, "本机 A");
		expect(s.paste.mock.calls).toEqual([["桌面 B", true]]);
		expect(s.sendKey.mock.calls).toEqual([[0x76]]);
		expect(s.paste).toHaveBeenCalledBefore(s.sendKey);
	});

	it("等待归还时按住 Ctrl 连粘两次：两次都只发 V，不中途松 Ctrl", async () => {
		touch();
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		const s = last();
		act(() => {
			s.h.onManagedClipboard?.("display-a");
			s.h.onStatus("connected");
		});
		paste(s.canvas, "本机 A");
		act(() => s.h.onClipboard("桌面 B"));
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		fireEvent.compositionEnd(screen.getByTestId("desktop-kb-input"), {
			data: "你好",
		});
		s.paste.mockClear();
		s.sendKey.mockClear();
		for (let i = 0; i < 2; i++) {
			fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
			paste(s.canvas, "本机 A");
		}
		expect(s.sendKey).not.toHaveBeenCalled();
		await act(() => vi.advanceTimersByTimeAsync(100));
		expect(s.paste.mock.calls).toEqual([["桌面 B", true]]);
		expect(s.sendKey.mock.calls).toEqual([[0x76]]);
		await act(() => vi.advanceTimersByTimeAsync(100));
		expect(s.sendKey.mock.calls).toEqual([[0x76], [0x76]]);
		expect(s.paste).toHaveBeenCalledBefore(s.sendKey);
	});

	it("仅观看时不截获 Ctrl+V，也不发送粘贴内容", () => {
		uiStore.setState({ desktopControl: false });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		fireEvent.keyDown(s.canvas, { key: "v", code: "KeyV", ctrlKey: true });
		expect(s.novncKeys).toEqual(["v"]);
		paste(s.canvas, "本机文本");
		expect(s.paste).not.toHaveBeenCalled();
	});

	it.each([
		[
			"从面板发过 A，再按 Ctrl+V 只记下本机的 B",
			"A",
			async (s: FakeSession) => {
				fireEvent.click(screen.getByTestId("desktop-more"));
				fireEvent.click(screen.getByTestId("desktop-sheet-clipboard"));
				const box = within(screen.getByTestId("desktop-clipboard"));
				fireEvent.change(box.getByRole("textbox"), { target: { value: "A" } });
				fireEvent.click(
					box.getByRole("button", { name: i18n.t("deskPanel.clip.send") }),
				);
				paste(s.canvas, "B");
			},
		],
		[
			"贴过本机的 B，桌面里又复制了 C，再按 Ctrl+V 贴的是 C",
			"C",
			async (s: FakeSession) => {
				paste(s.canvas, "B");
				act(() => s.h.onClipboard("C"));
				paste(s.canvas, "B");
			},
		],
	])("软键盘打完汉字放回桌面里原来的内容：%s", async (_, kept, before) => {
		touch();
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		await before(s);
		s.paste.mockClear();
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		fireEvent.compositionEnd(screen.getByTestId("desktop-kb-input"), {
			data: "你好",
		});
		await act(() => vi.advanceTimersByTimeAsync(3000));
		vi.useRealTimers();
		expect(s.offer.mock.calls).toEqual([["你好"]]);
		expect(s.paste.mock.calls).toEqual([[kept, true]]);
	});

	/** 手机整屏接管着，桌面里原来复制着「原来的」，刚打完「你好」 */
	function justTyped(ask?: NonNullable<Control["ask"]>) {
		touch();
		uiStore.setState({ panelMax: true });
		const { threadId } = setup({
			...READY,
			control: ask
				? { state: "ask", userHeld: true, ask }
				: { state: "user", userHeld: true },
		});
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const s = last();
		act(() => s.h.onClipboard("原来的"));
		let take = () => {};
		s.offer.mockImplementation(
			() =>
				new Promise<void>((done) => {
					take = done;
				}),
		);
		fireEvent.click(screen.getByTestId("desktop-keyboard"));
		fireEvent.compositionEnd(screen.getByTestId("desktop-kb-input"), {
			data: "你好",
		});
		return { s, take: () => take() };
	}

	it("打完汉字马上「交还」：等字打完、剪贴板放回原来的，再交还", async () => {
		const { s, take } = justTyped();
		fireEvent.click(screen.getByTestId("desktop-release"));
		await act(() => new Promise((r) => setTimeout(r, 50)));
		expect(controlCalls()).toHaveLength(0);
		s.paste.mockImplementation(() => {
			expect(controlCalls()).toHaveLength(0);
			return true;
		});
		await act(async () => take());
		await waitFor(() => expect(controlCalls()).toHaveLength(1));
		expect(s.paste.mock.calls).toEqual([["原来的", true]]);
	});

	it("远端一直不来取：「交还」最多等一秒", async () => {
		const { s } = justTyped();
		fireEvent.click(screen.getByTestId("desktop-release"));
		await waitFor(() => expect(controlCalls()).toHaveLength(1), {
			timeout: 1400,
		});
		expect(s.paste.mock.calls).toEqual([["原来的", true]]);
	});

	it("打完汉字马上点「完成」：剪贴板放回去之后才作答", async () => {
		const { s, take } = justTyped({
			threadId: "T-asker",
			requestId: "req-typed",
			kind: "sign_in",
			reason: "登录 GitHub",
		});
		s.paste.mockImplementation(() => {
			expect(answerUi).not.toHaveBeenCalled();
			return true;
		});
		fireEvent.click(screen.getByTestId("desktop-done"));
		await act(async () => take());
		await waitFor(() => expect(answerUi).toHaveBeenCalledTimes(1));
		expect(s.paste.mock.calls).toEqual([["原来的", true]]);
	});

	it.each([
		[
			"自己切成仅观看",
			() => {
				fireEvent.click(screen.getByTestId("desktop-more"));
				fireEvent.click(
					screen.getByRole("switch", { name: i18n.t("deskPanel.watching") }),
				);
			},
		],
		[
			"agent 接着操作",
			() =>
				push({
					desktop: { ...READY, control: { state: "agent", userHeld: false } },
				}),
		],
	])("%s：变成只看之前放回原来的", async (_, lose) => {
		const order: string[] = [];
		const { s, take } = justTyped();
		s.paste.mockImplementation((text: string) => {
			order.push(text);
			return true;
		});
		s.setViewOnly.mockImplementation((v: boolean) => order.push(`只看 ${v}`));
		await act(async () => take());
		lose();
		await waitFor(() => expect(order).toEqual(["原来的", "只看 true"]));
	});

	it("仅观看时弹层照样能打开（拿桌面里复制的内容），「发送到桌面」不可用，不谎报已发送", () => {
		uiStore.setState({ desktopControl: false });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		pick(i18n.t("deskPanel.clip.title"));
		fireEvent.change(
			screen.getByRole("textbox", { name: i18n.t("deskPanel.clip.toDesktop") }),
			{ target: { value: "本机文本" } },
		);
		const send = screen.getByRole("button", {
			name: i18n.t("deskPanel.clip.send"),
		});
		expect(send).toBeDisabled();
		fireEvent.click(send);
		expect(last().paste).not.toHaveBeenCalled();
		expect(
			screen.queryByText(i18n.t("deskPanel.clip.sent")),
		).not.toBeInTheDocument();
	});
});

/** noVNC 1.7 的 core/util/events.js（包的 exports 只开放 core/rfb.js，按文件路径加载真实实现）。 */
interface NoVncEvents {
	setCapture(target: Element): void;
	releaseCapture(): void;
}

describe("DesktopPanel 全屏与 noVNC 鼠标捕获", () => {
	let ev: NoVncEvents;
	let fsEl: Element | null = null;
	const doc = document as Document & { captureElement?: Element | null };
	const proxy = () => document.getElementById("noVNC_mouse_capture_elem");
	const captured = () =>
		!!doc.captureElement && proxy()?.style.display !== "none";

	beforeEach(async () => {
		const path = "../../../node_modules/@novnc/novnc/core/util/events.js";
		ev = (await import(/* @vite-ignore */ path)) as NoVncEvents;
		fsEl = null;
		Object.defineProperty(document, "fullscreenElement", {
			configurable: true,
			get: () => fsEl,
		});
	});

	afterEach(() => {
		ev.releaseCapture();
		Reflect.deleteProperty(document, "fullscreenElement");
	});

	/** 全屏切换：改 fullscreenElement 并派发 fullscreenchange（与浏览器一致）。 */
	function setFullscreen(el: Element | null) {
		fsEl = el;
		act(() => {
			document.dispatchEvent(new Event("fullscreenchange"));
		});
	}

	/**
	 * 浏览器的命中：noVNC 的捕获代理层（fixed、盖满整页、z-index 10000）显示时，点哪都落在它上面；
	 * 全屏时它挂在 body 上、在全屏顶层之下，事件直接落到全屏元素里的目标上。
	 */
	function hit(el: Element): Element {
		const p = proxy();
		return !fsEl && p && p.style.display !== "none" ? p : el;
	}

	function press(el: Element, type: "mousedown" | "mouseup", buttons: number) {
		fireEvent(
			hit(el),
			new MouseEvent(type, {
				bubbles: true,
				cancelable: true,
				clientX: 40,
				clientY: 30,
				button: 0,
				buttons,
			}),
		);
	}

	async function realClick(el: Element) {
		const t = hit(el);
		press(el, "mousedown", 1);
		press(el, "mouseup", 0);
		await act(async () => {
			fireEvent.click(t);
		});
	}

	/** 照 noVNC 1.7 core/rfb.js 的 _handleMouse：画布上的鼠标事件一律 stopPropagation，mousedown 时 setCapture(画布)。 */
	function connect() {
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		const canvas = last().canvas;
		const seen: string[] = [];
		const onMouse = (e: MouseEvent) => {
			e.stopPropagation();
			e.preventDefault();
			seen.push(`${e.type}:${e.buttons}`);
			if (e.type === "mousedown") ev.setCapture(canvas);
		};
		canvas.addEventListener("mousedown", onMouse);
		canvas.addEventListener("mouseup", onMouse);
		const stage = screen.getByTestId("desktop-panel");
		const req = vi.fn(async () => setFullscreen(stage));
		stage.requestFullscreen = req;
		return { canvas, stage, req, seen };
	}

	const goFull = async () => {
		await realClick(
			screen.getByRole("button", { name: i18n.t("deskPanel.more") }),
		);
		await realClick(
			screen.getByRole("menuitem", { name: i18n.t("deskPanel.fullscreen") }),
		);
	};

	it("全屏里点画布：松开时释放捕获；Esc 退出全屏后第一次点全屏按钮就生效", async () => {
		const { canvas, stage, req, seen } = connect();
		await goFull();
		expect(req).toHaveBeenCalledTimes(1);
		expect(document.fullscreenElement).toBe(stage);

		await realClick(canvas);
		expect(seen.slice(0, 2)).toEqual(["mousedown:1", "mouseup:0"]);
		expect(captured()).toBe(false);

		setFullscreen(null);
		expect(captured()).toBe(false);
		await goFull();
		expect(req).toHaveBeenCalledTimes(2);
	});

	it("全屏里按着鼠标时退出全屏（没有 mouseup）：退出时释放捕获并给远端补一次松开", async () => {
		const { canvas, stage, req, seen } = connect();
		await goFull();
		expect(document.fullscreenElement).toBe(stage);

		press(canvas, "mousedown", 1);
		expect(captured()).toBe(true);

		setFullscreen(null);
		expect(captured()).toBe(false);
		expect(seen).toEqual(["mousedown:1", "mouseup:0"]);
		await goFull();
		expect(req).toHaveBeenCalledTimes(2);
	});
});

describe("DesktopPanel 控制状态", () => {
	it("agent 回合中但没碰桌面：同样锁定为仅观看，文案只说「工作中」", () => {
		const { threadId } = setup({
			...READY,
			control: { state: "agent", userHeld: false },
		});
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		expect(last().setViewOnly).toHaveBeenLastCalledWith(true);
		expect(screen.getByTestId("desktop-who")).toHaveTextContent(
			i18n.t("deskPanel.control.workingPill"),
		);
		expect(screen.getByTestId("desktop-take")).toBeInTheDocument();
	});

	it("agent：强制仅观看、本地开关不可用；接管后放开输入并出现「交还」", async () => {
		const { threadId, orbId } = setup({
			...READY,
			control: { state: "agent", userHeld: false, agentUsing: true },
		});
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		expect(last().setViewOnly).toHaveBeenLastCalledWith(true);
		pick(i18n.t("deskPanel.watching"));
		// 点得到，也说得出为什么改不了
		expect(screen.getByTestId("action-why")).toHaveTextContent(
			i18n.t("deskPanel.watchLocked", {
				action: i18n.t("deskPanel.control.take"),
			}),
		);
		expect(last().setViewOnly).toHaveBeenLastCalledWith(true);
		expect(screen.getByTestId("desktop-who")).toHaveTextContent(
			i18n.t("deskPanel.control.agentPill"),
		);
		fireEvent.click(screen.getByTestId("desktop-take"));
		await waitFor(() =>
			expect(screen.getByTestId("desktop-release")).toBeInTheDocument(),
		);
		expect(controlCalls()).toEqual([
			{
				method: "POST",
				path: `/api/v1/orbs/${orbId}/desktop/control`,
				body: { action: "take" },
			},
		]);
		expect(last().setViewOnly).toHaveBeenLastCalledWith(false);
		expect(screen.queryByTestId("desktop-watching")).toBeNull();
	});

	it("本地选了仅观看时接管也切回可控制", async () => {
		uiStore.setState({ desktopControl: false });
		const { threadId } = setup({
			...READY,
			control: { state: "agent", userHeld: false },
		});
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-take"));
		await waitFor(() =>
			expect(last().setViewOnly).toHaveBeenLastCalledWith(false),
		);
		expect(uiStore.getState().desktopControl).toBe(true);
	});

	it("user：舞台上的输入续期（30 秒内只发一次）；「交还」发 release", async () => {
		const { threadId } = setup({
			...READY,
			control: { state: "user", userHeld: true, userSince: 1 },
		});
		mount(threadId);
		const stage = screen.getByTestId("desktop-stage");
		fireEvent.pointerDown(stage);
		fireEvent.keyDown(stage, { key: "a" });
		await waitFor(() => expect(controlCalls()).toHaveLength(1));
		expect(controlCalls()[0]?.body).toEqual({ action: "take" });
		fireEvent.click(screen.getByTestId("desktop-release"));
		await waitFor(() => expect(controlCalls()).toHaveLength(2));
		expect(controlCalls()[1]?.body).toEqual({ action: "release" });
		await waitFor(() =>
			expect(screen.queryByTestId("desktop-release")).toBeNull(),
		);
	});

	it("idle 时输入不续期", () => {
		const { threadId } = setup({
			...READY,
			control: { state: "idle", userHeld: false },
		});
		mount(threadId);
		fireEvent.pointerDown(screen.getByTestId("desktop-stage"));
		expect(controlCalls()).toHaveLength(0);
	});

	it("ask：卡片写原因；先「我来登录」接手，接手前画面不收输入；「完成」作答同一条请求并交还", async () => {
		const ask = {
			threadId: "T-asker",
			requestId: "req-7",
			kind: "sign_in" as const,
			reason: "登录 GitHub 测试号",
		};
		controlReply = ({ action }) =>
			Response.json({
				...currentOrb,
				desktop: {
					...READY,
					control:
						action === "take"
							? { state: "ask", userHeld: true, ask }
							: { state: "agent", userHeld: false },
				},
			});
		const { threadId } = setup({
			...READY,
			control: { state: "ask", userHeld: false, ask },
		});
		mount(threadId);
		const card = screen.getByTestId("desktop-ask");
		expect(card).toHaveTextContent("登录 GitHub 测试号");
		expect(last().setViewOnly).toHaveBeenLastCalledWith(true);
		expect(screen.queryByTestId("desktop-done")).toBeNull();
		fireEvent.click(
			within(card).getByRole("button", {
				name: i18n.t("deskPanel.control.mine.sign_in"),
			}),
		);
		const done = await screen.findByTestId("desktop-done");
		expect(last().setViewOnly).toHaveBeenLastCalledWith(false);
		expect(answerUi).not.toHaveBeenCalled();
		fireEvent.click(done);
		expect(answerUi).toHaveBeenCalledWith("T-asker", {
			type: "extension_ui_response",
			id: "req-7",
			value: "完成",
		});
		// 交还后请求没了，卡片一起收起
		await waitFor(() => expect(screen.queryByTestId("desktop-ask")).toBeNull());
		expect(controlCalls().map((c) => c.body)).toEqual([
			{ action: "take" },
			{ action: "release" },
		]);
	});

	it("ask 且用户持有控制：「完成」作答后一并交还（没有单独的「交还」按钮）；「跳过」同样交还", async () => {
		const ask = {
			threadId: "T-asker",
			requestId: "req-8",
			kind: "sign_in" as const,
			reason: "登录 GitHub",
		};
		const { threadId } = setup({
			...READY,
			control: { state: "ask", userHeld: true, ask },
		});
		mount(threadId);
		const banner = screen.getByTestId("desktop-ask");
		expect(
			within(banner).queryByRole("button", {
				name: i18n.t("deskPanel.control.release"),
			}),
		).toBeNull();
		fireEvent.click(
			within(banner).getByRole("button", {
				name: i18n.t("deskPanel.control.done"),
			}),
		);
		expect(answerUi).toHaveBeenLastCalledWith("T-asker", {
			type: "extension_ui_response",
			id: "req-8",
			value: "完成",
		});
		await waitFor(() => expect(controlCalls()).toHaveLength(1));
		expect(controlCalls()[0]?.body).toEqual({ action: "release" });

		// 新的一条请求：「跳过」
		push({
			desktop: {
				...READY,
				control: {
					state: "ask",
					userHeld: true,
					ask: { ...ask, requestId: "req-9" },
				},
			},
		});
		fireEvent.click(
			within(screen.getByTestId("desktop-ask")).getByRole("button", {
				name: i18n.t("deskPanel.control.skip"),
			}),
		);
		expect(answerUi).toHaveBeenLastCalledWith("T-asker", {
			type: "extension_ui_response",
			id: "req-9",
			value: "跳过",
		});
		await waitFor(() => expect(controlCalls()).toHaveLength(2));
		expect(controlCalls()[1]?.body).toEqual({ action: "release" });
	});

	it("ask 但用户没接手：「跳过」不发 release", async () => {
		const { threadId } = setup({
			...READY,
			control: {
				state: "ask",
				userHeld: false,
				ask: {
					threadId: "T-asker",
					requestId: "req-10",
					kind: "check",
					reason: "过人机验证",
				},
			},
		});
		mount(threadId);
		fireEvent.click(
			within(screen.getByTestId("desktop-ask")).getByRole("button", {
				name: i18n.t("deskPanel.control.skip"),
			}),
		);
		expect(answerUi).toHaveBeenCalled();
		await act(async () => {});
		expect(controlCalls()).toHaveLength(0);
	});

	it("orb 不在 ready 时忽略镜像里的控制状态", () => {
		const { threadId } = setup(
			{ ...READY, control: { state: "agent", userHeld: false } },
			"frozen",
		);
		mount(threadId);
		expect(screen.queryByTestId("desktop-take")).toBeNull();
	});
});

describe("OrbDesktop 按屏（M45）", () => {
	const SHORT = "r3s7q2ab";
	const PARKED: Schemas["OrbDesktop"] = {
		displayReady: false,
		browser: "stopped",
	};

	function sharedOrb(
		state: Schemas["OrbScreenState"],
		desktop: Schemas["OrbDesktop"],
	): Orb {
		seq++;
		return {
			id: `orb-shared${String(seq).padStart(16, "0")}`,
			state: "ready",
			stateChangedAt: seq,
			threadIds: [],
			desktop: READY,
			screens: [
				{ id: "main", state: "ready", desktop: READY },
				{ id: SHORT, state, desktop },
			],
		} as unknown as Orb;
	}

	function view(
		orb: Orb,
		shown: string,
		more: Partial<ComponentProps<typeof OrbDesktop>> = {},
	) {
		return (
			<QueryClientProvider
				client={
					new QueryClient({ defaultOptions: { queries: { retry: false } } })
				}
			>
				<MemoryRouter>
					<OrbDesktop
						orb={orb}
						screen={shown}
						onWake={async () => {}}
						onAnswerAsk={async () => true}
						rail={{ fill: false, computer: true }}
						{...more}
					/>
					<ConfirmHost />
				</MemoryRouter>
			</QueryClientProvider>
		);
	}

	it("parked 的屏：不等 displayReady 就连这块屏，连上前只显示「正在启动这块屏」", () => {
		render(view(sharedOrb("parked", PARKED), SHORT));
		expect(sessions).toHaveLength(1);
		expect(last().screen).toBe(SHORT);
		expect(screen.getByTestId("desktop-screen-starting")).toHaveTextContent(
			i18n.t("deskPanel.screenStarting"),
		);
		// main 屏的浏览器在跑，但这块屏的镜像没有：不给任务栏，也不借用 main 的状态
		expect(screen.queryByTestId("desktop-dock")).toBeNull();
		act(() => last().h.onStatus("connected"));
		expect(screen.queryByTestId("desktop-screen-starting")).toBeNull();
	});

	it("main 屏仍等 displayReady；会话不带非 main 的屏幕 id", () => {
		render(view(sharedOrb("ready", READY), "main"));
		expect(sessions).toHaveLength(1);
		expect(last().screen).toBe("main");
	});

	it("控制状态取这块屏的镜像，接管请求带 screen", async () => {
		render(
			view(
				sharedOrb("ready", {
					...READY,
					control: { state: "agent", userHeld: false },
				}),
				SHORT,
			),
		);
		fireEvent.click(screen.getByTestId("desktop-take"));
		await waitFor(() =>
			expect(
				requests.find((r) => r.path.endsWith("/desktop/control")),
			).toMatchObject({ search: `?screen=${SHORT}`, body: { action: "take" } }),
		);
	});

	it("Bot 右侧栏里：请求是画面上面那张登录卡，「完成」作答并交还", async () => {
		const answer = vi.fn(async () => true);
		render(
			view(
				sharedOrb("ready", {
					...READY,
					control: {
						state: "ask",
						userHeld: true,
						ask: {
							threadId: "T-bot",
							requestId: "req-12",
							kind: "sign_in",
							reason: "登录 GitHub 测试号",
						},
					},
				}),
				SHORT,
				{ rail: { fill: false, computer: true }, onAnswerAsk: answer },
			),
		);
		const ask = screen.getByTestId("desktop-ask");
		expect(ask).toHaveTextContent("登录 GitHub 测试号");
		// 同一件事只写一遍
		expect(screen.getByTestId("desktop-who")).not.toHaveTextContent(
			"登录 GitHub 测试号",
		);
		fireEvent.click(
			within(ask).getByRole("button", {
				name: i18n.t("deskPanel.control.done"),
			}),
		);
		expect(answer).toHaveBeenCalledWith(
			expect.objectContaining({ requestId: "req-12" }),
			"完成",
		);
		await waitFor(() =>
			expect(
				requests.find((r) => r.path.endsWith("/desktop/control")),
			).toMatchObject({
				search: `?screen=${SHORT}`,
				body: { action: "release" },
			}),
		);
	});

	it("从侧栏放大到触屏全屏页：请求和「完成」「跳过」还在", () => {
		touch();
		const answer = vi.fn(async () => true);
		const ask = {
			threadId: "T-asker",
			requestId: "req-13",
			kind: "code",
			reason: "输入短信验证码",
		};
		render(
			view(
				sharedOrb("ready", {
					...READY,
					control: { state: "ask", userHeld: true, ask },
				} as typeof READY),
				SHORT,
				{
					rail: { fill: true, computer: true },
					onBack: () => {},
					onAnswerAsk: answer,
				},
			),
		);
		act(() => last().h.onStatus("connected"));
		expect(screen.getByTestId("desktop-panel")).toHaveAttribute(
			"data-immersive",
		);
		expect(screen.getByTestId("desktop-done")).toBeEnabled();
		// 原因和「跳过」点状态就看得到
		fireEvent.click(screen.getByRole("button", { name: "输入短信验证码" }));
		const sheet = screen.getByTestId("desktop-sheet");
		expect(sheet).toHaveTextContent("输入短信验证码");
		fireEvent.click(
			within(sheet).getByRole("button", {
				name: i18n.t("deskPanel.control.skip"),
			}),
		);
		expect(answer).toHaveBeenCalledWith(
			expect.objectContaining({ requestId: "req-13" }),
			"跳过",
		);
		vi.unstubAllGlobals();
	});

	it("非 main 屏 4409：提示电脑不支持分屏，不重试", () => {
		render(view(sharedOrb("ready", READY), SHORT));
		act(() => last().h.onStatus("closed", 4409));
		expect(screen.getByTestId("desktop-closed")).toHaveTextContent(
			i18n.t("deskPanel.closed.screenOutdated"),
		);
		expect(sessions).toHaveLength(1);
	});

	it("换屏即重建会话", () => {
		const orb = sharedOrb("ready", READY);
		const { rerender } = render(view(orb, "main"));
		const first = last();
		rerender(view(orb, SHORT));
		expect(first.close).toHaveBeenCalled();
		expect(last().screen).toBe(SHORT);
	});
});

describe("手机上放大", () => {
	beforeEach(() => {
		touch();
		uiStore.setState({ panelTab: "desktop", threadTab: "desktop" });
	});

	it("点小画面放大：铺满视口、挂到 body；「收回」回到小画面，还在桌面页签", () => {
		const { threadId } = setup(READY);
		const { container } = mount(threadId);
		act(() => last().h.onStatus("connected"));
		expect(container).toContainElement(screen.getByTestId("desktop-panel"));
		fireEvent.click(screen.getByTestId("desktop-enlarge"));
		const panel = screen.getByTestId("desktop-panel");
		expect(panel).toHaveAttribute("data-immersive");
		expect(panel.parentElement).toBe(document.body);
		fireEvent.click(screen.getByTestId("desktop-back"));
		expect(container).toContainElement(screen.getByTestId("desktop-panel"));
		expect(uiStore.getState().threadTab).toBe("desktop");
	});

	it("小画面点不准：手机上接管就放大", async () => {
		const { threadId } = setup(READY);
		mount(threadId);
		fireEvent.click(screen.getByTestId("desktop-take"));
		await waitFor(() => expect(controlCalls()).toHaveLength(1));
		expect(uiStore.getState().panelMax).toBe(true);
	});

	it("接管后手指当触控板：滑动从看得见的中间移指针，点一下按左键；交还先松开按着的键", async () => {
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(500);
		uiStore.setState({ panelMax: true, desktopScale: "follow" });
		const { threadId } = setup({
			...READY,
			control: { state: "agent", userHeld: false, agentUsing: true },
		});
		mount(threadId);
		const s = last();
		act(() => {
			s.h.onStatus("connected");
			s.h.onSize?.(1280, 800);
		});
		const pad = screen.getByTestId("desktop-pad");
		const finger = (type: "pointerDown" | "pointerMove" | "pointerUp", x = 0) =>
			fireEvent[type](pad, { pointerId: 1, clientX: 100 + x, clientY: 100 });
		// agent 在操作：只看，不发指针
		finger("pointerDown");
		finger("pointerUp");
		expect(s.pointer).not.toHaveBeenCalled();

		fireEvent.click(screen.getByTestId("desktop-take"));
		await screen.findByTestId("desktop-release");
		// 远端分辨率不改：agent 回来时桌面还是原来的大小
		expect(s.setScale).not.toHaveBeenCalledWith("follow");
		// 一接管远端指针就移到这里，画面上不会有两个
		expect(s.pointer.mock.calls).toEqual([[640, 400, 0]]);
		const free = s.setViewOnly.mock.invocationCallOrder.at(-1) ?? 0;
		expect(free).toBeLessThan(s.pointer.mock.invocationCallOrder[0] ?? 0);
		s.pointer.mockClear();
		finger("pointerDown");
		finger("pointerMove", 40);
		finger("pointerUp");
		// 40 像素 × 1.25，画面缩到 800/1280：远端走 80 像素（639.5 → 719.5）
		expect(s.pointer.mock.calls).toEqual([[719, 400, 0]]);
		s.pointer.mockClear();
		finger("pointerDown");
		finger("pointerUp");
		expect(s.pointer.mock.calls).toEqual([
			[719, 400, 1],
			[719, 400, 0],
		]);

		// 按住再滑：拖动中点「交还」，先松开再交还
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
		finger("pointerDown");
		act(() => vi.advanceTimersByTime(500));
		finger("pointerMove", 40);
		vi.useRealTimers();
		expect(s.pointer.mock.calls.at(-1)?.[2]).toBe(1);
		fireEvent.click(screen.getByTestId("desktop-release"));
		expect(s.pointer.mock.calls.at(-1)?.[2]).toBe(0);
		await waitFor(() =>
			expect(controlCalls().map((c) => c.body)).toEqual([
				{ action: "take" },
				{ action: "release" },
			]),
		);
	});

	it("「应用」在画面底部浮出任务栏，点画面收起", () => {
		uiStore.setState({ panelMax: true });
		const { threadId } = setup({
			...READY,
			apps: [{ id: "chromium", name: "Chromium", running: false }],
		} as Schemas["OrbDesktop"]);
		mount(threadId);
		expect(screen.queryByTestId("desktop-dock")).toBeNull();
		fireEvent.click(screen.getByTestId("desktop-apps"));
		expect(screen.getByTestId("desktop-apps-tray")).toContainElement(
			screen.getByTestId("desktop-dock"),
		);
		fireEvent.pointerDown(screen.getByTestId("desktop-stage"));
		expect(screen.queryByTestId("desktop-dock")).toBeNull();
	});

	it("「更多」弹层：Profile、仅观看开关、剪贴板", () => {
		uiStore.setState({ panelMax: true });
		const { threadId } = setup(READY);
		mount(threadId);
		act(() => last().h.onStatus("connected"));
		fireEvent.click(screen.getByTestId("desktop-more"));
		const sheet = screen.getByTestId("desktop-sheet");
		expect(sheet).toHaveTextContent(i18n.t("deskPanel.profile.title"));
		const watch = within(sheet).getByRole("switch", {
			name: i18n.t("deskPanel.watching"),
		});
		fireEvent.click(watch);
		expect(uiStore.getState().desktopControl).toBe(false);
		expect(watch).toHaveAttribute("aria-checked", "true");
		fireEvent.click(screen.getByTestId("desktop-sheet-clipboard"));
		expect(
			screen.getByRole("dialog", { name: i18n.t("deskPanel.clip.title") }),
		).toBeInTheDocument();
	});
});
