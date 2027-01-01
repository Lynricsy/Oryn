/**
 * 手机整页侧栏的底栏：点分区只翻侧栏；iOS 原生底栏的整份 spec、原生看得见时网页底栏让位（接管但被盖住时顶上）、
 * 原生点击回传、卸载撤栏；横过来时不交给原生。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../../api/client";
import { host, type NativeTabBarSpec } from "../../../lib/host";
import type * as NativeTabBarModule from "../../../lib/native-tab-bar";
import { connectionStore, indexStore } from "../../../state/stores";
import { uiStore } from "../../../state/ui";
import { PhoneNav } from "./PhoneSidebar";

const nb = vi.hoisted(() => ({ shown: false, bar: { setSpec: vi.fn() } }));

// 换掉控制器实例与钩子，buildTabBarSpec 等其余导出用真的
vi.mock("../../../lib/native-tab-bar", async (importOriginal) => ({
	...(await importOriginal<typeof NativeTabBarModule>()),
	hasNativeTabBar: true,
	nativeTabBar: nb.bar,
	useNativeTabBarShown: () => nb.shown,
}));

function Where() {
	return <span data-testid="where">{useLocation().pathname}</span>;
}
const mount = (land = false) =>
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MemoryRouter initialEntries={["/t/T-1"]}>
				<PhoneNav land={land} />
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
const tab = (key: string) =>
	document.querySelector(`[data-tab="${key}"]`) as HTMLElement;
const slot = () => document.querySelector("[data-tabbar-slot]") as HTMLElement;
const where = () => screen.getByTestId("where").textContent;
const lastSpec = () =>
	nb.bar.setSpec.mock.calls.at(-1)?.[0] as NativeTabBarSpec;
const rect = (top: number) =>
	({ left: 28, top, width: 334, height: 62 }) as DOMRect;

describe("手机底栏", () => {
	let onTab: ((id: string) => void) | null = null;

	beforeEach(() => {
		nb.shown = false;
		nb.bar.setSpec.mockClear();
		window.innerWidth = 390;
		uiStore.setState({
			sidebarOpen: true,
			sectionPaths: {},
			phoneSection: null,
		});
		connectionStore.setState({ status: "open" });
		indexStore.getState().setAll([], 1);
		// jsdom 不做布局
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
			rect(748),
		);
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
		indexStore.getState().setAll([], 0);
		uiStore.setState({ sidebarOpen: false, phoneSection: null });
		window.innerWidth = 1024;
		delete document.documentElement.dataset.theme;
	});

	it("交给原生的一份：四项、矩形、选中跟着翻到的分区；没有角标的项不带 badge", () => {
		mount();
		const s = lastSpec();
		expect(s.items.map((i) => [i.id, i.label])).toEqual([
			["threads", "线程"],
			["assistant", "Bots"],
			["projects", "项目"],
			["more", "更多"],
		]);
		expect(s.items.every((i) => !("badge" in i))).toBe(true);
		expect(s.selected).toBe("threads");
		expect(s.frame).toEqual({ x: 28, y: 748, width: 334, height: 62 });
		expect(s.dark).toBe(false);
		fireEvent.click(tab("projects"));
		expect(lastSpec().selected).toBe("projects");
		expect(where()).toBe("/t/T-1");
	});

	it("底部安全区晚到、没有任何通知：原生底栏自己让到手势条上面", () => {
		vi.useFakeTimers();
		try {
			mount();
			expect(lastSpec().frame.y).toBe(748);
			vi.mocked(HTMLElement.prototype.getBoundingClientRect).mockReturnValue(
				rect(722),
			);
			act(() => vi.advanceTimersByTime(500));
			expect(lastSpec().frame.y).toBe(722);
		} finally {
			vi.useRealTimers();
		}
	});

	it("助手未读 → accent 角标；断线 → warn，未授权 → err", () => {
		mount();
		act(() =>
			indexStore.getState().upsertThread({
				id: "T-a",
				title: "T-a",
				titleSource: "auto",
				state: "idle",
				stateChangedAt: 1,
				pinned: false,
				labels: [],
				unread: true,
				createdAt: 1,
				updatedAt: 1,
				kind: "assistant",
			} satisfies Thread),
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
		mount();
		expect(lastSpec().dark).toBe(false);
		document.documentElement.dataset.theme = "dark";
		await waitFor(() => expect(lastSpec().dark).toBe(true));
	});

	it("原生看得见时网页底栏让位、对读屏与 Tab 隐藏；被盖住或没接管时照常", () => {
		nb.shown = true;
		const first = mount();
		expect(slot().dataset.native).toBe("");
		expect(slot()).toHaveAttribute("aria-hidden", "true");
		expect(tab("threads").tabIndex).toBe(-1);
		first.unmount();
		nb.shown = false;
		mount();
		expect(slot().dataset.native).toBeUndefined();
		expect(slot()).not.toHaveAttribute("aria-hidden");
		expect(tab("threads")).not.toHaveAttribute("tabindex");
	});

	it("原生点击回传：只翻侧栏，底下那页不动、侧栏不收；未知 id 忽略", () => {
		mount();
		act(() => onTab?.("bogus"));
		expect(uiStore.getState().phoneSection).toBeNull();
		act(() => onTab?.("assistant"));
		act(() => onTab?.("assistant"));
		expect(uiStore.getState().phoneSection).toBe("assistant");
		expect(lastSpec().selected).toBe("assistant");
		expect(where()).toBe("/t/T-1");
		expect(uiStore.getState().sidebarOpen).toBe(true);
	});

	it("卸载时撤掉原生栏并退订点击", () => {
		const { unmount } = mount();
		expect(onTab).not.toBeNull();
		unmount();
		expect(nb.bar.setSpec).toHaveBeenLastCalledWith(null);
		expect(onTab).toBeNull();
	});

	it("横过来时不交给原生；点分区跟着换页", () => {
		const { unmount } = mount(true);
		fireEvent.click(tab("projects"));
		expect(where()).toBe("/projects");
		unmount();
		expect(nb.bar.setSpec).not.toHaveBeenCalled();
		expect(host.onTabBar).not.toHaveBeenCalled();
	});
});
