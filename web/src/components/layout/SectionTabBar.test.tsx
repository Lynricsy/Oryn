/**
 * 底栏（M9.6）：四项顺序与选中态、点击导航到记住的路径、滑动底板、桌面宽度下点已选中项不动、手机下沉侧栏里
 * 点已选中项收起侧栏而点别的分区不收起；助手项固定「Bots」+ sparkle；助手未读点与断线状态点；
 * iOS 原生底栏（`tone="glass"`）：整份 spec、原生看得见时隐藏网页胶囊（接管但被盖住时胶囊顶上）、原生点击回传、卸载撤栏。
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
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { host, type NativeTabBarSpec } from "../../lib/host";
import type * as NativeTabBarModule from "../../lib/native-tab-bar";
import { connectionStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { SectionTabBar } from "./SectionTabBar";

const nb = vi.hoisted(() => ({
	engaged: false,
	shown: false,
	bar: {
		setSpec: vi.fn(),
	},
}));

// 换掉控制器实例与钩子，buildTabBarSpec 等其余导出用真的
vi.mock("../../lib/native-tab-bar", async (importOriginal) => ({
	...(await importOriginal<typeof NativeTabBarModule>()),
	hasNativeTabBar: true,
	nativeTabBar: nb.bar,
	useNativeTabBarEngaged: () => nb.engaged,
	useNativeTabBarShown: () => nb.shown,
}));

function th(id: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title: id,
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		...p,
	};
}

function Where() {
	const loc = useLocation();
	return <span data-testid="where">{loc.pathname + loc.search}</span>;
}

function mount(path = "/t/T-1", tone: "glass" | "inset" = "inset") {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="*"
						element={
							<>
								<SectionTabBar tone={tone} />
								<Where />
							</>
						}
					/>
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const tab = (key: string) =>
	document.querySelector(`[data-tab="${key}"]`) as HTMLElement;
const current = () =>
	Array.from(document.querySelectorAll("[data-tab][aria-current=true]")).map(
		(b) => b.getAttribute("data-tab"),
	);
const where = () => screen.getByTestId("where").textContent;
const plate = () => screen.getByTestId("section-tabbar-plate");

beforeEach(() => {
	nb.engaged = false;
	nb.shown = false;
	for (const f of Object.values(nb.bar)) f.mockClear();
	window.innerWidth = 1280;
	uiStore.setState({ sidebarOpen: false, sectionPaths: {} });
	connectionStore.setState({ status: "open" });
	indexStore.getState().setAll([], 1);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
	window.innerWidth = 1024;
});

describe("SectionTabBar", () => {
	it("四项依次是 线程 / Bots / 项目 / 更多，在主导航里；选中项随路由", () => {
		mount("/t/T-1");
		const nav = screen.getByRole("navigation", { name: "主导航" });
		expect(
			within(nav)
				.getAllByRole("button")
				.map((b) => b.textContent),
		).toEqual(["线程", "Bots", "项目", "更多"]);
		expect(current()).toEqual(["threads"]);
		expect(tab("more").title).toBe("更多（Ctrl+4）");
	});

	it("「线程」上的小点：看不到收件箱那一行的分区、且有事等你时才有", () => {
		mount("/projects/p1");
		const dot = () => within(tab("threads")).queryByTestId("tabbar-waiting");
		expect(dot()).toBeNull();
		act(() =>
			indexStore.getState().setAll([th("T-w", { state: "awaiting_input" })], 2),
		);
		expect(dot()).not.toBeNull();
		fireEvent.click(tab("threads"));
		expect(dot()).toBeNull();
	});

	it("点击导航到该分区记住的路径，选中项与底板随之移动", () => {
		uiStore.setState({
			sectionPaths: {
				more: "/settings/secrets",
				projects: "/projects/p1",
			},
		});
		mount("/t/T-1");
		expect(plate().style.translate).toBe("0%");
		// 与分区轨道同步：200ms、--ease
		expect(plate().className).toContain("transition-[translate]");
		expect(plate().className).toContain("duration-200");
		expect(plate().className).toContain("ease-[var(--ease)]");
		fireEvent.click(tab("more"));
		expect(where()).toBe("/settings/secrets");
		expect(current()).toEqual(["more"]);
		expect(plate().style.translate).toBe("300%");
		fireEvent.click(tab("projects"));
		expect(where()).toBe("/projects/p1");
		expect(plate().style.translate).toBe("200%");
		fireEvent.click(tab("assistant"));
		expect(where()).toBe("/assistant");
		expect(plate().style.translate).toBe("100%");
	});

	it("桌面宽度下点已选中项不动", () => {
		uiStore.setState({ sectionPaths: { more: "/settings/about" } });
		mount("/settings/secrets");
		fireEvent.click(tab("more"));
		expect(where()).toBe("/settings/secrets");
		expect(uiStore.getState().sidebarOpen).toBe(false);
	});

	it("390 宽且侧栏打开：点别的分区不收起，点已选中项收起侧栏", () => {
		window.innerWidth = 390;
		uiStore.setState({ sidebarOpen: true });
		mount("/t/T-1");
		fireEvent.click(tab("assistant"));
		expect(where()).toBe("/assistant");
		expect(uiStore.getState().sidebarOpen).toBe(true);
		fireEvent.click(tab("assistant"));
		expect(where()).toBe("/assistant");
		expect(uiStore.getState().sidebarOpen).toBe(false);
	});

	it("medium 宽度的推入列里点已选中项不收起侧栏", () => {
		window.innerWidth = 700;
		uiStore.setState({ sidebarOpen: true });
		mount("/t/T-1");
		fireEvent.click(tab("threads"));
		expect(uiStore.getState().sidebarOpen).toBe(true);
	});

	it("助手项固定是「Bots」+ sparkle 图标，不放头像", () => {
		mount();
		const item = tab("assistant");
		expect(item).toHaveTextContent("Bots");
		expect(item.querySelector("[data-avatar-of]")).toBeNull();
		expect(item.querySelector("svg")).not.toBeNull();
	});

	it("任一未归档助手对话未读时助手项带未读点", () => {
		mount();
		expect(screen.queryByTestId("tabbar-unread")).toBeNull();
		act(() =>
			indexStore
				.getState()
				.upsertThread(th("T-a", { kind: "assistant", unread: true })),
		);
		expect(screen.getByTestId("tabbar-unread")).toBeVisible();
		act(() =>
			indexStore
				.getState()
				.upsertThread(
					th("T-a", { kind: "assistant", unread: true, archivedAt: 2 }),
				),
		);
		expect(screen.queryByTestId("tabbar-unread")).toBeNull();
		// 工作线程未读不算
		act(() => indexStore.getState().upsertThread(th("T-w", { unread: true })));
		expect(screen.queryByTestId("tabbar-unread")).toBeNull();
	});

	it("连接不是 open 时「更多」带状态点", () => {
		mount();
		expect(screen.queryByTestId("tabbar-conn")).toBeNull();
		act(() => connectionStore.setState({ status: "reconnecting" }));
		expect(within(tab("more")).getByTestId("tabbar-conn")).toBeVisible();
		act(() => connectionStore.setState({ status: "open" }));
		expect(screen.queryByTestId("tabbar-conn")).toBeNull();
	});

	it("底栏不能拖动窗口（没有 data-window-drag）", () => {
		mount();
		const bar = screen.getByTestId("section-tabbar");
		expect(bar.closest("[data-window-drag]")).toBeNull();
		expect(bar.querySelector("[data-window-drag]")).toBeNull();
	});
});

describe("iOS 原生底栏（tone=glass）", () => {
	let onTab: ((id: string) => void) | null = null;
	const lastSpec = () =>
		nb.bar.setSpec.mock.calls.at(-1)?.[0] as NativeTabBarSpec;
	const slot = () =>
		document.querySelector("[data-tabbar-slot]") as HTMLElement;

	beforeEach(() => {
		// jsdom 不做布局：胶囊量到 {12, 758, 296, 52}
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
			left: 12,
			top: 758,
			width: 296,
			height: 52,
		} as DOMRect);
		onTab = null;
		vi.spyOn(host, "onTabBar").mockImplementation((cb) => {
			onTab = cb;
			return () => {
				onTab = null;
			};
		});
	});
	afterEach(() => {
		vi.restoreAllMocks();
		delete document.documentElement.dataset.theme;
	});

	it("量到非零矩形后 setSpec：四项、矩形、选中随路由；没有角标的项不带 badge", () => {
		mount("/t/T-1", "glass");
		const s = lastSpec();
		expect(s.items.map((i) => [i.id, i.label])).toEqual([
			["threads", "线程"],
			["assistant", "Bots"],
			["projects", "项目"],
			["more", "更多"],
		]);
		expect(s.items.every((i) => !("badge" in i))).toBe(true);
		expect(s.items[1]?.icon).toEqual({ symbol: "sparkles" });
		expect(s.selected).toBe("threads");
		expect(s.frame).toEqual({ x: 12, y: 758, width: 296, height: 52 });
		expect(s.dark).toBe(false);
		fireEvent.click(tab("projects"));
		expect(lastSpec().selected).toBe("projects");
	});

	it("底部安全区晚到、没有任何通知：原生底栏自己让到手势条上面", () => {
		vi.useFakeTimers();
		try {
			mount("/t/T-1", "glass");
			expect(lastSpec().frame.y).toBe(758);
			vi.mocked(HTMLElement.prototype.getBoundingClientRect).mockReturnValue({
				left: 12,
				top: 732,
				width: 296,
				height: 52,
			} as DOMRect);
			act(() => vi.advanceTimersByTime(500));
			expect(lastSpec().frame.y).toBe(732);
		} finally {
			vi.useRealTimers();
		}
	});

	it("助手未读 → accent 角标；断线 → warn，未授权 → err", () => {
		mount("/t/T-1", "glass");
		act(() =>
			indexStore
				.getState()
				.upsertThread(th("T-a", { kind: "assistant", unread: true })),
		);
		expect(lastSpec().items[1]?.badge).toBe("accent");
		act(() => connectionStore.setState({ status: "reconnecting" }));
		expect(lastSpec().items[3]?.badge).toBe("warn");
		act(() => connectionStore.setState({ status: "unauthorized" }));
		expect(lastSpec().items[3]?.badge).toBe("err");
		act(() => connectionStore.setState({ status: "open" }));
		expect(lastSpec().items[3]).not.toHaveProperty("badge");
	});

	it("深浅跟随 <html data-theme>", async () => {
		mount("/t/T-1", "glass");
		expect(lastSpec().dark).toBe(false);
		document.documentElement.dataset.theme = "dark";
		await waitFor(() => expect(lastSpec().dark).toBe(true));
	});

	it("原生看得见时网页胶囊 opacity-0、不带 glass、对读屏与 Tab 隐藏；仍可命中", () => {
		nb.engaged = true;
		nb.shown = true;
		mount("/t/T-1", "glass");
		expect(slot().className).toContain("opacity-0");
		expect(slot().className).not.toContain("glass");
		expect(slot().className).toContain("pointer-events-auto");
		expect(slot()).toHaveAttribute("aria-hidden", "true");
		expect(tab("threads").tabIndex).toBe(-1);
	});

	it("接管但被菜单、弹层盖住（原生让位）：网页胶囊照常顶上", () => {
		nb.engaged = true;
		nb.shown = false;
		mount("/t/T-1", "glass");
		expect(slot().className).toContain("glass");
		expect(slot().className).not.toContain("opacity-0");
		expect(slot()).not.toHaveAttribute("aria-hidden");
		expect(tab("threads")).not.toHaveAttribute("tabindex");
	});

	it("原生没接管时胶囊照常", () => {
		mount("/t/T-1", "glass");
		expect(slot().className).toContain("glass");
		expect(slot()).not.toHaveAttribute("aria-hidden");
		expect(tab("threads")).not.toHaveAttribute("tabindex");
	});

	it("原生点击回传：切分区；390 宽侧栏打开时点已选中项收起侧栏；未知 id 忽略", () => {
		window.innerWidth = 390;
		uiStore.setState({ sidebarOpen: true });
		mount("/t/T-1", "glass");
		act(() => onTab?.("bogus"));
		expect(where()).toBe("/t/T-1");
		act(() => onTab?.("assistant"));
		expect(where()).toBe("/assistant");
		expect(uiStore.getState().sidebarOpen).toBe(true);
		act(() => onTab?.("assistant"));
		expect(uiStore.getState().sidebarOpen).toBe(false);
	});

	it("卸载时撤掉原生栏并退订点击", () => {
		const { unmount } = mount("/t/T-1", "glass");
		expect(onTab).not.toBeNull();
		unmount();
		expect(nb.bar.setSpec).toHaveBeenLastCalledWith(null);
		expect(onTab).toBeNull();
	});

	it("tone=inset 从不调用 setSpec、不订阅原生点击，原生看得见时也不隐藏胶囊", () => {
		nb.engaged = true;
		nb.shown = true;
		const { unmount } = mount("/t/T-1", "inset");
		expect(slot().className).toContain("glass");
		unmount();
		expect(nb.bar.setSpec).not.toHaveBeenCalled();
		expect(host.onTabBar).not.toHaveBeenCalled();
	});
});
