/**
 * 底栏（M9.6）：四项顺序与选中态、点击导航到记住的路径、滑动底板、点已选中项不动；助手项固定「Bots」+ sparkle；助手未读点与断线状态点。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { Thread } from "../../api/client";
import { connectionStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { SectionTabBar } from "./SectionTabBar";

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

function mount(path = "/t/T-1") {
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
								<SectionTabBar tone="inset" />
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
	window.innerWidth = 1280;
	uiStore.setState({ sidebarOpen: false, sectionPaths: {} });
	connectionStore.setState({ status: "open" });
	indexStore.getState().setAll([], 1);
});

afterEach(() => {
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
