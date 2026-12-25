/** 界面状态：改动标签的未看签名（首次记录即为基线，之后的新签名才算未看；在看改动标签时记为已看）、侧栏收起、窄屏同级标签、分区记忆（M9.6）。 */
import { renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SECTION_PATHS_KEY } from "../lib/sections";
import {
	COLLAPSED_CARDS_KEY,
	DESKTOP_CONTROL_KEY,
	DESKTOP_SCALE_KEY,
	hasUnseenChanges,
	PANEL_WIDTH_KEY,
	SIDEBAR_COLLAPSED_KEY,
	uiStore,
	useSidebarToggleShown,
} from "./ui";

const T = "T-ui-changes";
const sig = () => uiStore.getState().changesSig[T];

beforeEach(() => uiStore.setState({ changesSig: {} }));

describe("changesSig", () => {
	it("首次记录作为基线，不提示", () => {
		uiStore.getState().noteChanges(T, "a", false);
		expect(sig()).toEqual({ current: "a", seen: "a" });
		expect(hasUnseenChanges(sig())).toBe(false);
	});

	it("之后的新签名提示，标记已看后清除", () => {
		uiStore.getState().noteChanges(T, "a", false);
		uiStore.getState().noteChanges(T, "b", false);
		expect(hasUnseenChanges(sig())).toBe(true);
		uiStore.getState().markChangesSeen(T);
		expect(sig()).toEqual({ current: "b", seen: "b" });
		expect(hasUnseenChanges(sig())).toBe(false);
	});

	it("seen=true 的记录直接记为已看；改动清空（空签名）不提示", () => {
		uiStore.getState().noteChanges(T, "a", false);
		uiStore.getState().noteChanges(T, "b", true);
		expect(hasUnseenChanges(sig())).toBe(false);
		uiStore.getState().noteChanges(T, "", false);
		expect(sig()).toEqual({ current: "", seen: "b" });
		expect(hasUnseenChanges(sig())).toBe(false);
	});

	it("签名不变时不产生新状态", () => {
		uiStore.getState().noteChanges(T, "a", false);
		const before = uiStore.getState().changesSig;
		uiStore.getState().noteChanges(T, "a", false);
		uiStore.getState().markChangesSeen(T);
		expect(uiStore.getState().changesSig).toBe(before);
	});
});

describe("侧栏收起", () => {
	beforeEach(() => {
		localStorage.clear();
		uiStore.setState({ sidebarCollapsed: false, sidebarOpen: false });
	});

	it("expanded 宽度下 toggleSidebar 切换收起并写入 localStorage", () => {
		window.innerWidth = 1280;
		uiStore.getState().toggleSidebar();
		expect(uiStore.getState().sidebarCollapsed).toBe(true);
		expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe("1");
		uiStore.getState().toggleSidebar();
		expect(uiStore.getState().sidebarCollapsed).toBe(false);
		expect(localStorage.getItem(SIDEBAR_COLLAPSED_KEY)).toBe("0");
	});

	it("compact / medium 宽度下 toggleSidebar 只开关抽屉 / 推入列，不动收起状态", () => {
		window.innerWidth = 390;
		uiStore.getState().toggleSidebar();
		expect(uiStore.getState()).toMatchObject({
			sidebarOpen: true,
			sidebarCollapsed: false,
		});
		window.innerWidth = 1024;
	});

	it("重新加载模块（刷新页面）时同步读回收起状态", async () => {
		localStorage.setItem(SIDEBAR_COLLAPSED_KEY, "1");
		vi.resetModules();
		const fresh = await import("./ui");
		expect(fresh.uiStore.getState().sidebarCollapsed).toBe(true);
	});
});

function rect(x: number, y: number, width: number, height: number) {
	return { x, y, left: x, top: y, width, height } as DOMRectReadOnly;
}

describe("双段视口下的侧栏", () => {
	const initialWidth = window.innerWidth;
	beforeEach(() => {
		localStorage.clear();
		uiStore.setState({ sidebarCollapsed: false, sidebarOpen: false });
		window.innerWidth = 1030;
		window.viewport = {
			segments: [rect(0, 0, 500, 800), rect(530, 0, 500, 800)],
		};
	});
	afterEach(() => {
		window.innerWidth = initialWidth;
		delete window.viewport;
	});

	it("宽屏双段时 toggleSidebar 开关抽屉，不动收起状态", () => {
		uiStore.getState().toggleSidebar();
		expect(uiStore.getState()).toMatchObject({
			sidebarOpen: true,
			sidebarCollapsed: false,
		});
	});

	it("宽屏双段时侧栏开关总是显示；单段 expanded 只在收起后显示", () => {
		expect(renderHook(() => useSidebarToggleShown()).result.current).toBe(true);
		delete window.viewport;
		expect(renderHook(() => useSidebarToggleShown()).result.current).toBe(
			false,
		);
	});
});

describe("窄屏同级标签", () => {
	const initialWidth = window.innerWidth;
	beforeEach(() => {
		uiStore.setState({
			threadTab: "agent",
			panelTab: "info",
			panelOpen: false,
			panelMax: false,
		});
	});
	afterEach(() => {
		window.innerWidth = initialWidth;
	});

	it("setThreadTab 切到面板标签时同时切 panelTab；切回 agent 不动 panelTab", () => {
		uiStore.getState().setThreadTab("terminal");
		expect(uiStore.getState()).toMatchObject({
			threadTab: "terminal",
			panelTab: "terminal",
		});
		uiStore.getState().setThreadTab("agent");
		expect(uiStore.getState()).toMatchObject({
			threadTab: "agent",
			panelTab: "terminal",
		});
	});

	it("在看面板标签时 setPanelTab 同步同级标签；在 agent 上不切走", () => {
		uiStore.getState().setPanelTab("files");
		expect(uiStore.getState().threadTab).toBe("agent");
		uiStore.getState().setThreadTab("changes");
		uiStore.getState().setPanelTab("info");
		expect(uiStore.getState().threadTab).toBe("info");
	});

	it("手机从对话直达终端时不先露出上一个面板，打开文件时直接显示选中的路径", () => {
		window.innerWidth = 390;
		const views: string[] = [];
		const off = uiStore.subscribe((s) => {
			if (s.threadTab !== "agent")
				views.push(
					s.threadTab === "files" ? (s.fileSel.t?.path ?? "") : s.threadTab,
				);
		});
		try {
			uiStore.getState().openPanel("terminal");
			uiStore.getState().openFile("t", "src/index.ts");
			expect(views).toEqual(["terminal", "src/index.ts"]);
		} finally {
			off();
			uiStore.setState({ fileSel: {} });
		}
	});

	it("窄屏下打开面板（终端、orb 胶囊等入口）切到面板当前标签；expanded 下只开面板列", () => {
		window.innerWidth = 390;
		uiStore.getState().setPanelTab("terminal");
		uiStore.getState().setPanel(true);
		expect(uiStore.getState()).toMatchObject({
			panelOpen: true,
			threadTab: "terminal",
		});

		uiStore.setState({ threadTab: "agent", panelOpen: false });
		window.innerWidth = 1280;
		uiStore.getState().setPanel(true);
		expect(uiStore.getState()).toMatchObject({
			panelOpen: true,
			threadTab: "agent",
		});
	});
});

describe("分区记忆（M9.6）", () => {
	beforeEach(() => {
		sessionStorage.clear();
		uiStore.setState({ sectionPaths: {} });
	});
	afterEach(() => {
		vi.restoreAllMocks();
	});

	it("noteSectionPath 写 sessionStorage，刷新（重新加载模块）后读回", async () => {
		uiStore.getState().noteSectionPath("more", "/settings/secrets");
		uiStore.getState().noteSectionPath("threads", "/t/T-1?tab=files");
		expect(uiStore.getState().sectionPaths).toEqual({
			more: "/settings/secrets",
			threads: "/t/T-1?tab=files",
		});
		expect(JSON.parse(sessionStorage.getItem(SECTION_PATHS_KEY) ?? "")).toEqual(
			{ more: "/settings/secrets", threads: "/t/T-1?tab=files" },
		);
		vi.resetModules();
		// 动态导入：resetModules 之后重新求值模块，模拟刷新页面
		const fresh = await import("./ui");
		expect(fresh.uiStore.getState().sectionPaths).toEqual({
			more: "/settings/secrets",
			threads: "/t/T-1?tab=files",
		});
	});

	it("同值不重写（存储与 store 状态都不变）", () => {
		uiStore.getState().noteSectionPath("projects", "/projects/p1");
		const before = uiStore.getState().sectionPaths;
		const setItem = vi.spyOn(Storage.prototype, "setItem");
		uiStore.getState().noteSectionPath("projects", "/projects/p1");
		expect(setItem).not.toHaveBeenCalled();
		expect(uiStore.getState().sectionPaths).toBe(before);
	});

	it("存储抛错不崩，内存里照样记下", () => {
		vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
			throw new DOMException("quota", "QuotaExceededError");
		});
		expect(() =>
			uiStore.getState().noteSectionPath("assistant", "/assistant/T-a"),
		).not.toThrow();
		expect(uiStore.getState().sectionPaths.assistant).toBe("/assistant/T-a");
	});

	it("M9 的「侧栏视图」状态已删除（分区只由路由决定）", () => {
		expect(
			Object.keys(uiStore.getState()).filter((k) => /sidebar_?view/i.test(k)),
		).toEqual([]);
	});
});

describe("重置界面布局", () => {
	it("resetLayout 把侧栏收起、面板宽度、卡片折叠、Desktop 缩放恢复默认并删掉存储；不动 Desktop 控制偏好", () => {
		localStorage.clear();
		window.innerWidth = 1280;
		const s = uiStore.getState();
		s.setSidebarCollapsed(true);
		s.setPanelWidth(700);
		s.toggleCard("usage");
		s.setDesktopScale("fit");
		s.setDesktopControl(false);
		expect(localStorage.getItem(PANEL_WIDTH_KEY)).toBe("700");

		uiStore.getState().resetLayout();
		const after = uiStore.getState();
		expect(after.sidebarCollapsed).toBe(false);
		expect(after.panelWidth).toBe(420);
		expect(after.collapsedCards).toEqual({});
		expect(after.desktopScale).toBeNull();
		expect(after.desktopControl).toBe(false);
		for (const key of [
			SIDEBAR_COLLAPSED_KEY,
			PANEL_WIDTH_KEY,
			COLLAPSED_CARDS_KEY,
			DESKTOP_SCALE_KEY,
		])
			expect(localStorage.getItem(key)).toBeNull();
		expect(localStorage.getItem(DESKTOP_CONTROL_KEY)).toBe("0");
	});
});

describe("右栏默认展开", () => {
	let width = 0;
	beforeEach(() => {
		width = window.innerWidth;
		vi.resetModules();
	});
	afterEach(() => {
		window.innerWidth = width;
	});

	it("expanded 但不够宽（三折叠中折叠约 866）：面板与现场列默认收起；对话留得出 640 时默认展开", async () => {
		window.innerWidth = 866;
		// 初值在模块加载时按视口宽算：静态导入只能拿到 jsdom 默认宽的那份 store，这里按宽度重新加载模块
		const narrow = (await import("./ui")).uiStore.getState();
		expect(narrow.panelOpen).toBe(false);
		expect(narrow.botSideOpen).toBe(false);
		vi.resetModules();
		window.innerWidth = 1366;
		expect((await import("./ui")).uiStore.getState().panelOpen).toBe(false);
		vi.resetModules();
		window.innerWidth = 1440;
		const wide = (await import("./ui")).uiStore.getState();
		expect(wide.panelOpen).toBe(true);
		expect(wide.botSideOpen).toBe(true);
	});

	it("关掉右栏、换过标签后刷新都保持；重置布局后回到默认", async () => {
		localStorage.clear();
		const load = async () => {
			vi.resetModules();
			return (await import("./ui")).uiStore;
		};
		window.innerWidth = 1440;
		(await load()).getState().openPanel("files");
		expect((await load()).getState()).toMatchObject({
			panelOpen: true,
			panelTab: "files",
		});
		(await load()).getState().setPanel(false);
		const closed = await load();
		expect(closed.getState()).toMatchObject({
			panelOpen: false,
			panelTab: "files",
		});
		closed.getState().resetLayout();
		expect((await load()).getState()).toMatchObject({
			panelOpen: true,
			panelTab: "info",
		});
	});

	it("别的线程没有这个标签时退回信息，不改记住的标签", async () => {
		localStorage.clear();
		window.innerWidth = 1440;
		vi.resetModules();
		const ui = (await import("./ui")).uiStore;
		ui.getState().openPanel("desktop");
		ui.getState().dropPanelTab();
		expect(ui.getState().panelTab).toBe("info");
		vi.resetModules();
		expect((await import("./ui")).uiStore.getState().panelTab).toBe("desktop");
	});

	it("手机上切标签不改桌面布局记住的选择", async () => {
		localStorage.clear();
		window.innerWidth = 390;
		const ui = (await import("./ui")).uiStore.getState();
		ui.setThreadTab("files");
		ui.setPanel(true);
		vi.resetModules();
		window.innerWidth = 1280;
		expect((await import("./ui")).uiStore.getState()).toMatchObject({
			panelOpen: false,
			panelTab: "info",
		});
	});
});
