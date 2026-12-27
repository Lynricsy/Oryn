/**
 * 窗口按钮逐页检查（无系统标题栏的桌面 App）：从路由表枚举全部页面，各种状态（读到数据、一直在加载、读取失败、地址不存在）下
 * 都要有且只有一组按钮，最上面有可拖动的标题行、两端给按钮留了位置；macOS 只留红绿灯的位置、不画按钮。
 * 新增页面自动纳入：页头漏放 `ChromeLead` / `ChromeTail` 会在这里失败。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import {
	createRoutesFromChildren,
	MemoryRouter,
	Navigate,
	type RouteObject,
} from "react-router";
import {
	afterAll,
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { APP_ROUTES, App } from "./App";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { WindowControls } from "./components/layout/WindowControls";
import { type ChromeControls, setWindowChrome } from "./lib/window-chrome";
import { installMock } from "./mock";
import {
	ARTIFACT_IDS,
	M9_IDS,
	M44_IDS,
	M46_IDS,
	MAIN_THREAD,
	threads,
} from "./mock/fixtures";
import { indexStore } from "./state/stores";
import { uiStore } from "./state/ui";

/** 路由参数的样例值；新页面用到新参数时在这里补一个。 */
const PARAMS: Record<string, string> = {
	threadId: MAIN_THREAD,
	subagentId: "Docs",
	spaceId: M9_IDS.space,
	botId: M44_IDS.researcher,
	roomId: M46_IDS.launch,
	projectId: "prj_01JCZ0000000000000000ORYN",
	sha: "abc123",
	tab: "usage",
	n: "12",
	artifactId: ARTIFACT_IDS.web,
	boxId: "box_01JDBX0000000000WORKBENCH",
	slug: "5a0c1e7f3b9d42a8c6e1f0b2d4a69c3e",
	"*": "",
};

interface Page {
	pattern: string;
	path: string;
	type: unknown;
}

/** 路由表里的全部页面；重定向没有自己的画面，不算。 */
function pages(): Page[] {
	const out: Page[] = [];
	const walk = (routes: RouteObject[], base: string) => {
		for (const r of routes) {
			const pattern = `${base}/${r.path ?? ""}`.replace(/\/+/g, "/");
			if (r.children) walk(r.children, pattern);
			else {
				const el = r.element as ReactElement;
				const type = el.type as { name?: string };
				if (type === Navigate || type.name === "LegacySettings") continue;
				out.push({ pattern, path: fill(pattern, PARAMS), type });
			}
		}
	};
	walk(createRoutesFromChildren(APP_ROUTES), "/");
	return out;
}

function fill(pattern: string, params: Record<string, string>): string {
	return pattern
		.split("/")
		.map((seg) => {
			if (seg !== "*" && !seg.startsWith(":")) return seg;
			const value = params[seg.replace(/^:/, "")];
			if (value === undefined)
				throw new Error(`${pattern}：给 PARAMS 补上 ${seg} 的样例值`);
			return value;
		})
		.join("/");
}

const PAGES = pages();
/** 同一个页面组件只留第一条路由：加载、失败、找不到由组件决定，不必每个设置分区各跑一遍。 */
const KINDS = PAGES.filter(
	(p, i) => PAGES.findIndex((q) => q.type === p.type) === i,
);
const MISSING = Object.fromEntries(
	Object.keys(PARAMS).map((k) => [k, k === "n" ? "999999" : "nope"]),
);

type Mode = "ok" | "loading" | "failed";
let mode: Mode = "ok";
const realFetch = globalThis.fetch;
const RealSocket = globalThis.WebSocket;

beforeAll(() => {
	installMock();
	const answer = globalThis.fetch;
	globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
		const url = new URL(
			input instanceof Request ? input.url : String(input),
			"http://x",
		);
		// 登录状态照常读到：没有它就到不了页面
		if (mode === "ok" || url.pathname === "/api/v1/me")
			return answer(input, init);
		if (mode === "loading") return new Promise<Response>(() => undefined);
		return Response.json(
			{ code: "internal", message: "boom" },
			{ status: 500 },
		);
	}) as typeof fetch;
});
afterAll(() => {
	globalThis.fetch = realFetch;
	globalThis.WebSocket = RealSocket;
});

const width = window.innerWidth;
beforeEach(() => {
	vi.spyOn(console, "error").mockImplementation(() => undefined);
	window.innerWidth = 1280;
	uiStore.setState({
		sidebarCollapsed: false,
		sidebarOpen: false,
		botSideOpen: false,
	});
	indexStore.getState().setAll(
		threads.filter((t) => !t.archivedAt),
		1,
	);
	mode = "ok";
});
afterEach(() => {
	act(() => setWindowChrome(null));
	window.innerWidth = width;
	vi.restoreAllMocks();
});

function shell(controls: ChromeControls) {
	const flags = { maximized: false, fullscreen: false, focused: true };
	act(() =>
		setWindowChrome({
			chrome: {
				platform: controls === "native-left" ? "macos" : "linux",
				controls,
				buttons:
					controls === "native-left" ? [] : ["close", "minimize", "maximize"],
				inset: { top: 48, left: controls === "native-left" ? 84 : 0, right: 0 },
				radius: 0,
				fullscreenLights: false,
			},
			getFlags: () => flags,
			subscribe: () => () => undefined,
			act: () => undefined,
		}),
	);
}

const shown = (selector: string) =>
	Array.from(document.querySelectorAll<HTMLElement>(selector)).filter(
		// 收起的侧栏仍挂着（移出屏幕），它的标题行不能替页面作答
		(el) => !el.closest("[hidden], [data-sidebar=collapsed]"),
	);

/** 页面区里的标题行：两端的让位都要在可拖动的一行里；补的标题行只在页面没有页头时出现，否则会盖住页头的按钮。 */
function check(controls: ChromeControls) {
	const native = controls === "native-left";
	expect(shown("[data-window-controls]")).toHaveLength(native ? 0 : 1);
	const gap =
		controls === "custom-right" ? "[data-chrome-tail]" : "[data-chrome-lead]";
	const gaps = shown(gap);
	expect(gaps.length, `${controls} 没有给按钮让位`).toBeGreaterThan(0);
	for (const g of gaps)
		expect(g.closest('[data-window-drag=""]')).not.toBeNull();
	if (shown("main [data-chrome-row=bar]").length > 0)
		expect(
			shown("main header"),
			"页头没有放 ChromeLead，补的标题行会盖住它",
		).toHaveLength(0);
}

async function visit(path: string, until: Mode) {
	mode = until;
	shell("custom-right");
	render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter initialEntries={[path]}>
				<App />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	// 懒加载的占位也要有按钮
	check("custom-right");
	await waitFor(() =>
		expect(document.querySelector("[data-page-loading]")).toBeNull(),
	);
	await act(async () => {
		await new Promise((r) => setTimeout(r, 120));
	});
	await waitFor(() => check("custom-right"));
	expect(document.body.textContent).not.toContain("界面出错了");
	// 左侧按钮：侧栏展开时归侧栏的标题行，收起后归页面
	shell("custom-left");
	check("custom-left");
	act(() => uiStore.setState({ sidebarCollapsed: true }));
	check("custom-left");
	shell("native-left");
	check("native-left");
}

describe("每个页面都有窗口按钮和可拖动的标题行", () => {
	it.each(PAGES)("$pattern", ({ path }) => visit(path, "ok"));
	it.each(KINDS)("$pattern 一直在加载", ({ path }) => visit(path, "loading"));
	it.each(KINDS)("$pattern 读取失败", ({ path }) => visit(path, "failed"));
	it.each(KINDS.filter((p) => /[:*]/.test(p.pattern)))(
		"$pattern 不存在",
		({ pattern }) => visit(fill(pattern, MISSING), "ok"),
	);
});

it.each([
	`/assistant/b/${M44_IDS.researcher}`,
	`/assistant/rooms/${M46_IDS.launch}`,
	`/assistant/b/${M44_IDS.researcher}?computer=full`,
])("右侧栏开着时标题行也能拖动：%s", async (path) => {
	uiStore.setState({ botSideOpen: true });
	await visit(path, "ok");
});

function Boom(): never {
	throw new Error("boom");
}

it("页面整个出错时窗口按钮还在", () => {
	shell("custom-right");
	render(
		<>
			<ErrorBoundary>
				<Boom />
			</ErrorBoundary>
			<WindowControls />
		</>,
	);
	expect(document.body.textContent).toContain("界面出错了");
	check("custom-right");
});
