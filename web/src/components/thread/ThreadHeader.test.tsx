/**
 * 页头标题前的图标：窄页头（手机）下项目段整段隐藏，标题前仍要有图标——
 * 有标题卡图标用它，没有时退到项目徽标，两者都没有就不放。
 * jsdom 不算容器查询，这里只核对渲染了哪种图标、是否带窄屏才显示的类。
 * 信息面板开关只在 expanded 三栏里有（窄屏面板是同级标签，双段视口右段常驻）。
 * iOS 原生菜单：useThreadActions 的菜单项都能序列化成原生菜单项（一项不丢、图标都有对照）。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
	waitFor,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import { nativeItems } from "../../lib/native-header";
import { getThreadStore } from "../../state/stores";
import { toastsStore } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import {
	groupThreadMenu,
	ThreadHeader,
	useThreadActions,
} from "./ThreadHeader";

const PROJECT = { id: "P-hdr", name: "oryn", icon: "" };

function renderHeader(id: string, thread: Partial<Thread>, infoBeside = false) {
	getThreadStore(id)
		.getState()
		.patchLocal({ thread: { id, ...thread } as Thread });
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
	client.setQueryData(qk.projects, { projects: [PROJECT] });
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<ThreadHeader threadId={id} sidebarToggle infoBeside={infoBeside} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return screen.getByRole("button", { name: /重连|无图标|补全/ });
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
});
afterEach(() => {
	vi.unstubAllGlobals();
});

describe("ThreadHeader 标题图标", () => {
	it("有标题卡图标时，标题前渲染它（不受窄页头隐藏）", () => {
		const title = renderHeader("T-hdr1", {
			title: "🐳 DOCKER: 重连失败",
			projectId: PROJECT.id,
		});
		const glyph = title.querySelector("[data-title-glyph]");
		expect(glyph).toHaveAttribute("data-title-glyph", "card");
		expect(glyph).toHaveAttribute("aria-hidden", "true");
		expect(glyph).toHaveTextContent("🐳");
		expect(glyph?.className).not.toMatch(/(^|\s)hidden(\s|$)/);
		// 图标不进无障碍名，标题按钮名只是标题文字
		expect(title).toHaveAccessibleName("重连失败");
	});

	it("没有标题卡图标时，窄页头在标题前退到项目徽标", () => {
		const title = renderHeader("T-hdr2", {
			title: "补全 CLI 脚本",
			projectId: PROJECT.id,
		});
		const glyph = title.querySelector("[data-title-glyph]");
		expect(glyph).toHaveAttribute("data-title-glyph", "project");
		// 宽页头已有项目段，这里只在窄页头显示
		expect(glyph?.className).toContain("@md/header:hidden");
		expect(glyph).toHaveTextContent("O");
	});

	it("既无标题卡图标也无项目时不放图标", () => {
		const title = renderHeader("T-hdr3", { title: "无图标的线程" });
		expect(title.querySelector("[data-title-glyph]")).toBeNull();
	});
});

describe("ThreadHeader orb 状态胶囊", () => {
	const FAILED_SETUP = { ok: false, phase: "setup" };

	function renderWithOrb(id: string, orb: Partial<Orb>) {
		getThreadStore(id)
			.getState()
			.patchLocal({
				orb: {
					id: `orb-${id}`,
					stateChangedAt: "2026-01-01T00:00:00Z",
					...orb,
				} as Orb,
			});
		renderHeader(id, { title: "无图标的线程", orbId: `orb-${id}` });
		return screen.getByRole("button", { name: /^orb 状态：/ });
	}

	it("orb 就绪而最近 setup 失败时，胶囊报环境失败", () => {
		const chip = renderWithOrb("T-orb1", {
			state: "ready",
			lastSetup: FAILED_SETUP as Orb["lastSetup"],
		});
		expect(chip).toHaveAccessibleName("orb 状态：环境初始化失败");
	});

	it.each([
		["frozen", "已冻结"],
		["stopped", "已停机"],
		["waking", "唤醒中"],
		["resuming", "恢复中"],
		["failed", "失败"],
	] as const)("orb %s 时历史 setup 失败不覆盖生命周期状态", (state, label) => {
		const chip = renderWithOrb(`T-orb-${state}`, {
			state,
			lastSetup: FAILED_SETUP as Orb["lastSetup"],
		});
		expect(chip).toHaveAccessibleName(`orb 状态：${label}`);
	});

	it("旁边正显示信息面板时不再显示胶囊（状态已在面板里）", () => {
		const id = "T-orb-beside";
		getThreadStore(id)
			.getState()
			.patchLocal({
				orb: {
					id: `orb-${id}`,
					state: "ready",
					stateChangedAt: 0,
				} as Orb,
			});
		renderHeader(id, { title: "无图标的线程", orbId: `orb-${id}` }, true);
		expect(screen.queryByRole("button", { name: /^orb 状态：/ })).toBeNull();
	});
});

describe("ThreadHeader 公开徽标", () => {
	it("有未撤销的公开链接时显示「已公开」，点击打开分享对话框", () => {
		uiStore.getState().close();
		renderHeader("T-hdr-pub", { title: "重连", publicShares: 2 });
		const badge = screen.getByRole("button", {
			name: i18n.t("share.header.badge"),
		});
		expect(badge).toHaveAttribute(
			"title",
			i18n.t("share.header.badgeTitle", { n: 2 }),
		);
		fireEvent.click(badge);
		expect(uiStore.getState().dialog).toEqual({ kind: "share" });
	});

	it("没有公开链接时不显示", () => {
		renderHeader("T-hdr-nopub", { title: "重连" });
		expect(
			screen.queryByRole("button", { name: i18n.t("share.header.badge") }),
		).toBeNull();
	});
});

describe("ThreadHeader PR 徽标", () => {
	it("主仓库与关联仓库各有一个 #7：两个徽标都在，关联仓库的带仓库名", () => {
		const pull = (repo: string) => ({
			repo,
			number: 7,
			title: "x",
			state: "open" as const,
			draft: false,
			url: `https://github.com/${repo}/pull/7`,
			listening: true,
		});
		renderHeader("T-hdr-pr", {
			title: "重连",
			projectId: PROJECT.id,
			pulls: [pull("oryn-demo/webapp"), pull("Lynricsy/oryn-core")],
			linkedRepos: [
				{
					projectId: "P-core",
					projectName: "oryn-core",
					mountName: "oryn-core",
					repo: "Lynricsy/oryn-core",
					state: "ready",
				},
			],
		});
		const chips = screen.getAllByTestId("pr-chip");
		expect(chips).toHaveLength(2);
		expect(chips[0]).toHaveAccessibleName(/^PR #7 · /);
		expect(chips[1]).toHaveAccessibleName(/^PR oryn-core#7 · /);
		expect(chips[1]).toHaveTextContent("oryn-core#7");
	});
});

describe("ThreadHeader 右侧栏的打开按钮", () => {
	const initialWidth = window.innerWidth;
	beforeEach(() => uiStore.getState().setPanel(false));
	afterEach(() => {
		window.innerWidth = initialWidth;
		delete window.viewport;
	});
	const toggle = () =>
		screen.queryByRole("button", { name: i18n.t("rail.open") });

	it("expanded 下收着时显示；点开后这里没有第二个按钮（收起在栏里）", () => {
		window.innerWidth = 1280;
		renderHeader("T-hdr-panel1", { title: "重连" });
		fireEvent.click(toggle() as HTMLElement);
		expect(uiStore.getState().panelOpen).toBe(true);
		expect(toggle()).toBeNull();
	});

	it("compact / medium 下不显示", () => {
		window.innerWidth = 390;
		renderHeader("T-hdr-panel2", { title: "重连" });
		expect(toggle()).toBeNull();
	});

	it("宽屏双段视口下不显示", () => {
		window.innerWidth = 1030;
		window.viewport = {
			segments: [
				{ x: 0, y: 0, top: 0, width: 500, height: 800 } as DOMRectReadOnly,
				{ x: 530, y: 0, top: 0, width: 500, height: 800 } as DOMRectReadOnly,
			],
		};
		renderHeader("T-hdr-panel3", { title: "重连" });
		expect(toggle()).toBeNull();
	});
});

describe("ThreadHeader More Actions", () => {
	it("相近的收进子菜单：分享里能分清公开链接与发送到其他 App；「其他」里的成本跳到按本线程筛选的统计页", () => {
		const id = "T-hdr-cost";
		getThreadStore(id)
			.getState()
			.patchLocal({ thread: { id, title: "重连" } as Thread });
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		client.setQueryData(qk.projects, { projects: [PROJECT] });
		render(
			<QueryClientProvider client={client}>
				<MemoryRouter initialEntries={[`/t/${id}`]}>
					<Routes>
						<Route
							path="/t/:id"
							element={<ThreadHeader threadId={id} sidebarToggle />}
						/>
						<Route path="*" element={<Where />} />
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
		const names = () =>
			screen.getAllByRole("menuitem").map((m) => m.textContent);
		expect(names().slice(0, 4)).toEqual(["改名", "置顶", "稍后提醒", "定时…"]);
		fireEvent.click(screen.getByRole("menuitem", { name: "分享" }));
		expect(names()).toEqual([
			"复制链接",
			"公开链接…",
			"发送到其他 App…",
			"在 App 中打开",
		]);
		fireEvent.click(screen.getByRole("button", { name: "分享" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "其他" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "成本与用量" }));
		expect(screen.getByTestId("where")).toHaveTextContent(
			`/stats/usage?thread=${id}&range=all`,
		);
	});
});

describe("useThreadActions 与 iOS 原生菜单", () => {
	it("nativeItems 不丢项（label 不是字符串的颜色子项走 native.label），也没有图标落到兜底的 circle", () => {
		const id = "T-hdr-native";
		getThreadStore(id)
			.getState()
			.patchLocal({ thread: { id, title: "原生菜单" } as Thread });
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		const { result } = renderHook(() => useThreadActions(id), {
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={client}>
					<MemoryRouter>{children}</MemoryRouter>
				</QueryClientProvider>
			),
		});
		const { items } = result.current;
		// 宽页头的分组菜单一项不漏
		const grouped = groupThreadMenu(items, i18n.t).flatMap((i) =>
			["sharing", "other"].includes(i.key) ? (i.children ?? []) : [i],
		);
		expect(grouped.map((i) => i.key).sort()).toEqual(
			items.map((i) => i.key).sort(),
		);
		const native = nativeItems(items);
		expect(native.map((i) => i.id)).toEqual(items.map((i) => i.key));
		for (const [i, src] of items.entries())
			expect(native[i]?.children?.length ?? 0).toBe(src.children?.length ?? 0);
		expect(
			native
				.flatMap((i) => [i, ...(i.children ?? [])])
				.filter((i) => i.icon?.symbol === "circle")
				.map((i) => i.id),
		).toEqual([]);
		const color = native.find((i) => i.id === "color");
		expect(color?.children?.find((c) => c.id === "color/red")).toMatchObject({
			label: i18n.t("color.red"),
			icon: { dot: expect.stringMatching(/^#[0-9a-f]{6}$/) },
		});
		expect(native.find((i) => i.id === "link")?.copy).toBe(
			`${location.origin}/t/${id}`,
		);
	});

	it.each([
		["还在这一页：回到首页", false],
		["等的时候去了别处：不带走，只说一声", true],
	])("删除线程，%s", async (_name, left) => {
		const id = `T-hdr-del-${left}`;
		const client = new QueryClient();
		let gone: ((r: Response) => void) | undefined;
		vi.stubGlobal("fetch", async (r: Request) =>
			r.method === "DELETE"
				? new Promise<Response>((resolve) => {
						gone = resolve;
					})
				: Response.json({}),
		);
		toastsStore.setState({ toasts: [] });
		window.history.pushState(null, "", `/t/${id}`);
		const { result } = renderHook(() => useThreadActions(id), {
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={client}>
					<MemoryRouter initialEntries={[`/t/${id}`]}>
						{children}
						<Where />
					</MemoryRouter>
				</QueryClientProvider>
			),
		});
		void result.current.items.find((i) => i.key === "delete")?.onSelect?.();
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		await act(async () => settleConfirm(true));
		await waitFor(() => expect(gone).toBeDefined());
		if (left) window.history.pushState(null, "", "/t/other");
		await act(async () => gone?.(new Response(null, { status: 204 })));
		if (left) {
			await waitFor(() =>
				expect(toastsStore.getState().toasts.at(-1)?.text).toMatch(/^已删除/),
			);
			expect(screen.getByTestId("where")).toHaveTextContent(`/t/${id}`);
		} else {
			await waitFor(() =>
				expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/),
			);
			expect(toastsStore.getState().toasts).toEqual([]);
		}
	});
	it("「从记忆里忘掉」先确认后果，确认后才忘掉，没删完时如实说", async () => {
		const id = "T-hdr-forget";
		const posts: string[] = [];
		vi.stubGlobal("fetch", async (r: Request) => {
			posts.push(`${r.method} ${new URL(r.url).pathname}`);
			return Response.json({ deleted: 1, pending: 2 });
		});
		const client = new QueryClient();
		const { result } = renderHook(() => useThreadActions(id), {
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={client}>
					<MemoryRouter>{children}</MemoryRouter>
				</QueryClientProvider>
			),
		});
		const pick = () =>
			act(async () =>
				result.current.items
					.find((i) => i.key === "forgetMemory")
					?.onSelect?.(),
			);
		void pick();
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		expect(confirmStore.getState().pending?.body).toBe(
			i18n.t("memoryPage.browse.forgetBody"),
		);
		await act(async () => settleConfirm(false));
		expect(posts).toEqual([]);
		void pick();
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		await act(async () => settleConfirm(true));
		await waitFor(() =>
			expect(toastsStore.getState().toasts.at(-1)?.text).toContain(
				i18n.t("memoryPage.browse.forgetPending", { n: 2 }),
			),
		);
		expect(posts).toEqual([`POST /api/v1/memory/threads/${id}/forget`]);
	});
});

function Where() {
	const l = useLocation();
	return <span data-testid="where">{`${l.pathname}${l.search}`}</span>;
}
