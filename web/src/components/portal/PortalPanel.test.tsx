/**
 * Portal 面板：iframe 的地址与沙箱属性、URL 胶囊、工具条历史（后退 / 前进 / 刷新）、链接菜单、
 * 复制与新窗口、外部改端口时历史重置，以及没有模板 / orb 时的空态。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Schemas, Thread } from "../../api/client";
import i18n from "../../i18n";
import { getThreadStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import PortalPanel, { PORTAL_SANDBOX } from "./PortalPanel";

const TEMPLATE = "https://t-3f9a1c0b7e2d-p{port}.orb.example.com/";
const HOST = "https://t-3f9a1c0b7e2d-p5173.orb.example.com";
let seq = 0;

function web(links?: Schemas["OrbPortalLink"][]): Schemas["OrbPortal"] {
	return {
		port: 5173,
		service: "web",
		links: links ?? [
			{ title: "web", path: "/" },
			{ title: "Docs", path: "/docs" },
		],
	};
}

/** 建一个线程 + orb（每个用例独立的 id），返回线程 id。 */
function setup(
	portals: Schemas["OrbPortal"][],
	opts: { template?: string | null; state?: Orb["state"] } = {},
): { threadId: string; orbId: string } {
	seq++;
	const threadId = `T-portal-${seq}`;
	const orbId = `orb-portal${String(seq).padStart(17, "0")}`;
	const template = opts.template === undefined ? TEMPLATE : opts.template;
	const orb = {
		id: orbId,
		state: opts.state ?? "ready",
		stateChangedAt: 1,
		threadIds: [threadId],
		portals,
	} as Orb;
	getThreadStore(threadId)
		.getState()
		.patchLocal({
			thread: {
				id: threadId,
				orbId,
				...(template ? { portalUrlTemplate: template } : {}),
			} as Thread,
			orb,
		});
	indexStore.getState().upsertOrb(orb);
	return { threadId, orbId };
}

function mount(threadId: string) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<PortalPanel threadId={threadId} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const frame = () => screen.getByTestId("portal-frame");
const src = () => frame().getAttribute("src");
const nextOf = (path: string) =>
	`${HOST}/__oryn/login?next=${encodeURIComponent(path)}`;
const button = (name: string) => screen.getByRole("button", { name });

beforeEach(() => {
	uiStore.setState({ portalPort: {} });
});

afterEach(() => {
	vi.restoreAllMocks();
});

/** 「更多」里的一项；测试环境没有宽度，后退也收在里面 */
function moreItem(key: "portal.back" | "portal.forward" | "portal.copyUrl") {
	const name = i18n.t(key);
	if (!screen.queryByRole("menuitem", { name }))
		fireEvent.click(button(i18n.t("portal.more")));
	return screen.getByRole("menuitem", { name });
}

describe("PortalPanel", () => {
	it("iframe 经 /__oryn/login 打开首个链接；沙箱不含 allow-top-navigation；悬停服务看主机名，地址栏是路径", () => {
		const { threadId } = setup([web()]);
		mount(threadId);
		expect(src()).toBe(nextOf("/"));
		const sandbox = frame().getAttribute("sandbox") ?? "";
		expect(sandbox).toBe(PORTAL_SANDBOX);
		expect(sandbox.split(" ")).toEqual(
			expect.arrayContaining([
				"allow-scripts",
				"allow-same-origin",
				"allow-forms",
				"allow-popups",
			]),
		);
		expect(sandbox).not.toContain("allow-top-navigation");
		expect(frame()).toHaveAttribute("referrerpolicy", "no-referrer");
		// 不委派剪贴板读取：权限按顶层源（Oryn 主域名）记，授权一次后任何 portal 应用都能静默读剪贴板
		expect(frame()).toHaveAttribute("allow", "clipboard-write; fullscreen");
		expect(frame().getAttribute("allow")).not.toContain("clipboard-read");
		expect(frame()).toHaveAttribute("title", "Portal：web");
		expect(screen.getByTestId("portal-service")).toHaveAttribute(
			"title",
			expect.stringContaining("t-3f9a1c0b7e2d-p5173.orb.example.com"),
		);
		expect(screen.getByRole("textbox", { name: "路径" })).toHaveValue("/");
		// 未公开：锁
		expect(screen.getByTestId("portal-private")).toBeInTheDocument();
		expect(screen.queryByTestId("portal-public")).toBeNull();
	});

	it("工具条历史：回车入栈，后退 / 前进在栈内移动，刷新以同一地址重建 iframe", () => {
		const { threadId } = setup([web()]);
		mount(threadId);
		expect(moreItem("portal.back")).toBeDisabled();
		expect(moreItem("portal.forward")).toBeDisabled();

		const input = screen.getByRole("textbox", { name: "路径" });
		fireEvent.change(input, { target: { value: "about?tab=2" } });
		fireEvent.submit(input);
		expect(src()).toBe(nextOf("/about?tab=2"));
		expect(input).toHaveValue("/about?tab=2");
		expect(moreItem("portal.back")).toBeEnabled();

		fireEvent.click(moreItem("portal.back"));
		expect(src()).toBe(nextOf("/"));
		expect(moreItem("portal.forward")).toBeEnabled();
		fireEvent.click(moreItem("portal.forward"));
		expect(src()).toBe(nextOf("/about?tab=2"));

		// 后退后再导航：前进分支被截断
		fireEvent.click(moreItem("portal.back"));
		fireEvent.change(input, { target: { value: "/x" } });
		fireEvent.submit(input);
		expect(moreItem("portal.forward")).toBeDisabled();
		fireEvent.click(moreItem("portal.back"));
		expect(src()).toBe(nextOf("/"));

		const before = frame();
		fireEvent.click(button(i18n.t("portal.reload")));
		expect(frame()).not.toBe(before);
		expect(src()).toBe(nextOf("/"));
	});

	it("编辑路径后 Esc 或失焦还原，不导航", () => {
		const { threadId } = setup([web()]);
		mount(threadId);
		const input = screen.getByRole("textbox", { name: "路径" });
		fireEvent.change(input, { target: { value: "/draft" } });
		fireEvent.keyDown(input, { key: "Escape" });
		expect(input).toHaveValue("/");
		fireEvent.change(input, { target: { value: "/draft" } });
		fireEvent.blur(input);
		expect(input).toHaveValue("/");
		expect(src()).toBe(nextOf("/"));
	});

	it("链接菜单：同端口切路径；另一个端口的链接切换端口并记入 portalPort", () => {
		const { threadId } = setup([
			web(),
			{
				port: 8080,
				service: "api",
				links: [{ title: "Swagger", path: "/swagger", folder: "API" }],
			},
		]);
		mount(threadId);
		fireEvent.click(button(i18n.t("portal.links", { name: "web" })));
		fireEvent.click(screen.getByRole("menuitemradio", { name: /Docs/ }));
		expect(src()).toBe(nextOf("/docs"));
		expect(frame()).toHaveAttribute("title", "Portal：Docs");

		// folder 是子菜单
		fireEvent.click(button(i18n.t("portal.links", { name: "web" })));
		fireEvent.click(screen.getByRole("menuitem", { name: /API/ }));
		fireEvent.click(screen.getByRole("menuitemradio", { name: /Swagger/ }));
		expect(src()).toBe(
			"https://t-3f9a1c0b7e2d-p8080.orb.example.com/__oryn/login?next=%2Fswagger",
		);
		expect(uiStore.getState().portalPort[threadId]).toBe(8080);
		expect(screen.getByTestId("portal-service")).toHaveAttribute(
			"title",
			expect.stringContaining("t-3f9a1c0b7e2d-p8080.orb.example.com"),
		);

		// 后退跨端口：端口跟着回去
		fireEvent.click(moreItem("portal.back"));
		expect(src()).toBe(nextOf("/docs"));
		expect(uiStore.getState().portalPort[threadId]).toBe(5173);
	});

	it("只有一个链接时不显示链接菜单", () => {
		const { threadId } = setup([web([{ title: "web", path: "/" }])]);
		mount(threadId);
		expect(
			screen.queryByRole("button", {
				name: i18n.t("portal.links", { name: "web" }),
			}),
		).toBeNull();
	});

	it("外部改端口（信息面板的「打开」）：历史从该 portal 的首个链接重新开始", () => {
		const { threadId } = setup([
			web(),
			{ port: 8080, service: "api", links: [{ title: "api", path: "/v1" }] },
		]);
		mount(threadId);
		const input = screen.getByRole("textbox", { name: "路径" });
		fireEvent.change(input, { target: { value: "/a" } });
		fireEvent.submit(input);
		act(() => uiStore.getState().setPortalPort(threadId, 8080));
		expect(src()).toBe(
			"https://t-3f9a1c0b7e2d-p8080.orb.example.com/__oryn/login?next=%2Fv1",
		);
		expect(moreItem("portal.back")).toBeDisabled();
	});

	it("复制不带 /__oryn/login 的公开地址；新窗口打开 iframe 同一地址", async () => {
		const writeText = vi.fn(async () => {});
		Object.defineProperty(navigator, "clipboard", {
			configurable: true,
			value: { writeText },
		});
		const open = vi.spyOn(window, "open").mockImplementation(() => null);
		const { threadId } = setup([web()]);
		mount(threadId);
		const input = screen.getByRole("textbox", { name: "路径" });
		fireEvent.change(input, { target: { value: "/docs" } });
		fireEvent.submit(input);
		const copy = moreItem("portal.copyUrl");
		await act(async () => {
			fireEvent.click(copy);
		});
		expect(writeText).toHaveBeenCalledWith(`${HOST}/docs`);
		fireEvent.click(button(i18n.t("portal.open")));
		expect(open).toHaveBeenCalledWith(nextOf("/docs"), "_blank", "noopener");
	});

	const withService = (
		status: Schemas["OrbServiceStatus"],
		state: Orb["state"] = "ready",
	) => {
		const { threadId, orbId } = setup([web()], { state });
		const orb = indexStore.getState().orbs[orbId];
		if (!orb) throw new Error("no orb");
		const set = (next: Schemas["OrbServiceStatus"]) =>
			indexStore.getState().upsertOrb({
				...orb,
				services: [
					{
						name: "web",
						source: "file",
						command: "vite",
						status: next,
						restarts: 0,
						exitCode: 1,
						links: [],
					},
				],
			});
		set(status);
		mount(threadId);
		return { orbId, set };
	};

	it("服务失败：不加载网页，说出退出码；重启后等它起来再加载", async () => {
		const post = vi.fn(async (_: Request) => Response.json({ name: "web" }));
		vi.stubGlobal("fetch", post);
		const { orbId, set } = withService("failed");
		expect(screen.queryByTestId("portal-frame")).toBeNull();
		expect(screen.getByTestId("portal-down")).toHaveTextContent("退出码 1");
		await act(async () => {
			fireEvent.click(button(i18n.t("panel.restart")));
		});
		expect(post.mock.calls[0]?.[0].url).toContain(
			`/api/v1/orbs/${orbId}/services/web/restart`,
		);
		act(() => set("starting"));
		expect(screen.getByTestId("portal-down")).toHaveTextContent("web 正在启动");
		act(() => set("running"));
		expect(frame()).toBeInTheDocument();
	});

	it("探测没过的服务照常加载；orb 没在运行时不看服务状态，由请求唤醒它", () => {
		withService("unhealthy");
		expect(frame()).toBeInTheDocument();
		cleanup();
		withService("stopped", "frozen");
		expect(frame()).toBeInTheDocument();
	});

	it("orb 没启动起来：不加载网页，给原因和「重试」；停着的 box 只给去 Boxes 页的入口", async () => {
		const failed = setup([web()], { state: "failed" });
		mount(failed.threadId);
		expect(screen.queryByTestId("portal-frame")).toBeNull();
		expect(
			within(screen.getByTestId("info-start-failed")).getByRole("button", {
				name: i18n.t("env.retry"),
			}),
		).toBeInTheDocument();
		cleanup();
		const off = setup([web()], { state: "stopped" });
		const orb = indexStore.getState().orbs[off.orbId] as Orb;
		indexStore.getState().upsertOrb({ ...orb, box: true });
		mount(off.threadId);
		expect(screen.queryByTestId("portal-frame")).toBeNull();
		expect(await screen.findByTestId("box-start-link")).toHaveAttribute(
			"href",
			"/boxes",
		);
	});

	it("公开中写到几点；已过期按未公开显示", () => {
		const now = Date.now();
		const { threadId } = setup([
			{ ...web(), public: { expiresAt: now + 2 * 3_600_000 + 60_000 } },
		]);
		mount(threadId);
		expect(screen.getByTestId("portal-public")).toHaveAccessibleName(
			/公开到 .*\d/,
		);
		const expired = setup([{ ...web(), public: { expiresAt: now - 1 } }]);
		mount(expired.threadId);
		expect(screen.getByTestId("portal-private")).toBeInTheDocument();
	});

	it("控制面没配 portal_domain（无模板）与 orb 已删除时显示空态", () => {
		const off = setup([web()], { template: null });
		const { unmount } = mount(off.threadId);
		expect(
			screen.getByText(i18n.t("portal.disabledTitle")),
		).toBeInTheDocument();
		expect(screen.queryByTestId("portal-frame")).toBeNull();
		unmount();
		const gone = setup([web()], { state: "deleted" });
		mount(gone.threadId);
		expect(screen.getByText(i18n.t("portal.orbGone"))).toBeInTheDocument();
	});
});
