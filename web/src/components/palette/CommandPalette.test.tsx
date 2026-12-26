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
import { artifactQk } from "../../api/artifact-queries";
import type { Schemas, Thread } from "../../api/client";
import { actionById, resetKeymap, setBinding } from "../../lib/actions";
import { host } from "../../lib/host";
import { indexStore } from "../../state/stores";
import { themeStore } from "../../state/theme";
import { useAppActions } from "../layout/useAppActions";
import { revealWhenReady } from "../transcript/reveal";
import { CommandPalette } from "./CommandPalette";
import { openPalette, paletteStore } from "./palette-state";

vi.mock("../transcript/reveal", () => ({ revealWhenReady: vi.fn() }));

function th(id: string, title: string, p: Partial<Thread> = {}): Thread {
	return {
		id,
		title,
		titleSource: "user",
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

const HIT: Schemas["SearchHit"] = {
	threadId: "T-old",
	threadTitle: "旧线程",
	threadKind: "work",
	archived: true,
	entryId: "e1",
	seq: 7,
	role: "assistant",
	ts: 1,
	snippet: "…把网关部署到生产环境…",
	highlights: [{ start: 2, end: 4 }],
	copies: 3,
};

function art(
	id: string,
	title: string,
	p: Partial<Schemas["Artifact"]> = {},
): Schemas["Artifact"] {
	return {
		id,
		origin: "agent",
		kind: "web",
		title,
		version: 1,
		size: 10,
		pages: 1,
		createdAt: 1,
		updatedAt: 1,
		...p,
	};
}

const ARTIFACTS: Schemas["Artifact"][] = [
	art("art_A", "季度报告", {
		kind: "document",
		projectId: "P-1",
		version: 3,
		updatedAt: 40,
	}),
	art("art_B", "路线图", { kind: "slides", updatedAt: 5, openedAt: 50 }),
	art("art_C", "落地页", { updatedAt: 30 }),
	art("art_D", "旧草图", { kind: "canvas", updatedAt: 2 }),
	art("art_E", "季度报告草稿", { updatedAt: 60, deletedAt: 70 }),
];

function Where() {
	useAppActions();
	const { pathname, search, hash } = useLocation();
	return <span data-testid="where">{pathname + search + hash}</span>;
}

function mount(at = "/start") {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
	qc.setQueryData(["projects"], {
		projects: [{ id: "P-1", name: "增长", updatedAt: 1 }],
	});
	qc.setQueryData(artifactQk.list({}), { artifacts: ARTIFACTS });
	act(() => openPalette());
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[at]}>
				<Routes>
					<Route path="*" element={<Where />} />
				</Routes>
				<CommandPalette />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const where = () => screen.getByTestId("where").textContent;
const input = () => screen.getByRole("combobox");
const options = () => screen.getAllByRole("option");
const type = (q: string) => fireEvent.change(input(), { target: { value: q } });

beforeEach(() => {
	indexStore
		.getState()
		.setAll(
			[
				th("T-1", "部署网关", { lastMessageAt: 30 }),
				th("T-2", "修复 Café 登录", { lastMessageAt: 20, labels: ["auth"] }),
				th("T-3", "整理文档", { lastMessageAt: 10 }),
			],
			1,
		);
	vi.stubGlobal("fetch", async (req: Request) => {
		const url = new URL(req.url);
		if (url.pathname === "/api/v1/search")
			return Response.json({ hits: [HIT], indexing: false });
		return Response.json({ spaces: [] });
	});
});

afterEach(() => {
	vi.unstubAllGlobals();
	paletteStore.setState({ open: false, opener: null });
	vi.mocked(revealWhenReady).mockClear();
});

describe("CommandPalette", () => {
	it("空查询列出最近线程；方向键移动、Enter 打开", () => {
		mount();
		expect(options()[0]).toHaveTextContent("部署网关");
		fireEvent.keyDown(input(), { key: "ArrowDown" });
		expect(options()[1]).toHaveAttribute("aria-selected", "true");
		expect(input()).toHaveAttribute("aria-activedescendant", options()[1]?.id);
		fireEvent.keyDown(input(), { key: "Enter" });
		expect(where()).toBe("/t/T-2");
		expect(paletteStore.getState().open).toBe(false);
	});

	it("操作显示改后的键位，切换外观不关面板；不在对话中不出现线程动作", () => {
		const theme = actionById("theme");
		const initial = themeStore.getState().mode;
		setBinding(theme, [{ key: "j", code: "KeyJ", mod: true }]);
		try {
			mount();
			expect(screen.queryByRole("option", { name: /中止当前运行/ })).toBeNull();
			type("theme");
			const row = screen.getByRole("option", { name: /切换外观/ });
			expect(row).toHaveTextContent("Ctrl+J");
			fireEvent.click(row);
			expect(themeStore.getState().mode).not.toBe(initial);
			expect(paletteStore.getState().open).toBe(true);
		} finally {
			act(() => {
				resetKeymap();
				themeStore.getState().setMode(initial);
			});
		}
	});

	it("输入法组字期间的 Enter 与方向键不处理", () => {
		mount();
		fireEvent.keyDown(input(), { key: "ArrowDown", isComposing: true });
		fireEvent.keyDown(input(), { key: "Enter", isComposing: true });
		fireEvent.keyDown(input(), { key: "Enter", keyCode: 229 });
		expect(options()[0]).toHaveAttribute("aria-selected", "true");
		expect(where()).toBe("/start");
		expect(paletteStore.getState().open).toBe(true);
	});

	it("多词 AND、折叠变音符，高亮落在原文上", () => {
		mount();
		type("cafe AUTH");
		const threads = screen.getByRole("group", { name: "线程" });
		expect(threads).toHaveTextContent("修复 Café 登录");
		expect(threads).not.toHaveTextContent("部署网关");
		const marks = threads.querySelectorAll("mark");
		expect([...marks].map((m) => m.textContent)).toEqual(["Café", "auth"]);
	});

	it("对话内容命中：打开线程并定位到那条消息；标出已归档与 fork 数", async () => {
		mount();
		type("网关");
		await screen.findByText("另有 2 个 fork");
		const group = screen.getByRole("group", { name: "对话内容" });
		expect(group).toHaveTextContent("已归档");
		expect(group).toHaveTextContent("另有 2 个 fork");
		expect(group.querySelector("mark")?.textContent).toBe("网关");
		const hit = [...group.querySelectorAll("[role=option]")][0] as HTMLElement;
		fireEvent.click(hit);
		expect(where()).toBe("/t/T-old");
		expect(revealWhenReady).toHaveBeenCalledWith("T-old", {
			entryId: "e1",
			seq: 7,
		});
	});

	it("Space 对话里的命中直接去 Space 页：不经 /t/<id> 转一次重建已经开着的对话", async () => {
		act(() =>
			indexStore
				.getState()
				.setAll([th("T-old", "协调", { kind: "space", spaceId: "S-1" })], 2),
		);
		mount();
		type("网关");
		await screen.findByText("另有 2 个 fork");
		const group = screen.getByRole("group", { name: "对话内容" });
		fireEvent.click(group.querySelectorAll("[role=option]")[0] as HTMLElement);
		expect(where()).toBe("/space/S-1");
		expect(revealWhenReady).toHaveBeenCalledWith("T-old", {
			entryId: "e1",
			seq: 7,
		});
	});

	it.each([
		["/assistant/b/bot_primary", "/assistant/b/bot_primary"],
		["/assistant/T-old", "/assistant/T-old"],
	])("停在主 Bot 主线的 %s 上：命中不换到另一个地址", async (here, want) => {
		act(() =>
			indexStore
				.getState()
				.setAll([th("T-old", "", { kind: "assistant", main: true })], 2),
		);
		mount(here);
		type("网关");
		await screen.findByText("另有 2 个 fork");
		const group = screen.getByRole("group", { name: "对话内容" });
		fireEvent.click(group.querySelectorAll("[role=option]")[0] as HTMLElement);
		expect(where()).toBe(want);
	});

	describe("换了关键词，旧词的内容命中不能再执行（审查 WU1-04）", () => {
		// 只有「生产」有内容命中；别的词的请求一直在途
		function stubSearch() {
			const calls: string[] = [];
			vi.stubGlobal("fetch", async (req: Request) => {
				const url = new URL(req.url);
				if (url.pathname === "/api/v1/search") {
					const q = url.searchParams.get("q") ?? "";
					calls.push(q);
					if (q === "生产")
						return Response.json({ hits: [HIT], indexing: false });
					return new Promise<Response>(() => undefined);
				}
				return Response.json({ spaces: [] });
			});
			return calls;
		}

		it("防抖期内按 Enter：不打开旧命中", async () => {
			stubSearch();
			mount();
			type("生产");
			await screen.findByText("另有 2 个 fork");
			type("zzqv");
			fireEvent.keyDown(input(), { key: "Enter" });
			expect(where()).toBe("/start");
			expect(revealWhenReady).not.toHaveBeenCalled();
		});

		it("新词的请求在途时：旧命中不再列出，按 Enter 不打开", async () => {
			const calls = stubSearch();
			mount();
			type("生产");
			await screen.findByText("另有 2 个 fork");
			type("zzqv");
			// 等过防抖，新词的请求已发出、尚未返回
			await act(async () => {
				await new Promise((r) => setTimeout(r, 350));
			});
			expect(calls).toContain("zzqv");
			expect(
				screen.getByRole("group", { name: "对话内容" }),
			).not.toHaveTextContent("旧线程");
			fireEvent.keyDown(input(), { key: "Enter" });
			expect(where()).toBe("/start");
			expect(revealWhenReady).not.toHaveBeenCalled();
		});
	});

	describe("对话内容搜索最终失败时显示错误（审查 WU1-06）", () => {
		// 「生产」有内容命中；别的词按协议超时：503 search_timeout
		function stubSearch503() {
			const searched: string[] = [];
			vi.stubGlobal("fetch", async (req: Request) => {
				const url = new URL(req.url);
				if (url.pathname === "/api/v1/search") {
					const q = url.searchParams.get("q") ?? "";
					searched.push(q);
					if (q === "生产")
						return Response.json({ hits: [HIT], indexing: false });
					return Response.json(
						{ error: { code: "search_timeout", message: "search timed out" } },
						{ status: 503, headers: { "Retry-After": "1" } },
					);
				}
				return Response.json({ spaces: [] });
			});
			return searched;
		}
		const failed = async () => {
			const group = await screen.findByRole("group", { name: "对话内容" });
			const alert = await within(group).findByRole("alert");
			expect(alert).toHaveTextContent("没能读取这部分内容");
			return within(alert).getByRole("button", { name: "重试" });
		};

		it("首次查询即失败、没有本地匹配：显示错误，不显示「没有匹配的结果」", async () => {
			const searched = stubSearch503();
			mount();
			type("zzqv");
			await waitFor(() => expect(searched).toContain("zzqv"));
			expect(await failed()).toBeInTheDocument();
			expect(screen.queryByText("没有匹配的结果")).toBeNull();
		});

		it("上一个词成功后，新词失败：显示错误", async () => {
			const searched = stubSearch503();
			mount();
			type("生产");
			await screen.findByText("另有 2 个 fork");
			type("zzqv");
			await waitFor(() => expect(searched).toContain("zzqv"));
			expect(await failed()).toBeInTheDocument();
			expect(screen.queryByText("旧线程")).toBeNull();
		});

		it("有本地标题命中时，内容搜索失败也要提示", async () => {
			const searched = stubSearch503();
			mount();
			type("网关");
			await waitFor(() => expect(searched).toContain("网关"));
			expect(screen.getByRole("group", { name: "线程" })).toBeInTheDocument();
			expect(await failed()).toBeInTheDocument();
		});
	});

	describe("短词搜索续接 nextCursor（审查 ST1-03）", () => {
		// 服务端：短词每页只检查一个候选窗口，命中可以为空仍给 nextCursor；从游标续接才看到更早的消息
		const hit = (id: string, snippet: string): Schemas["SearchHit"] => ({
			threadId: id,
			threadTitle: `线程 ${id}`,
			threadKind: "work",
			archived: false,
			entryId: `e-${id}`,
			seq: 1,
			role: "assistant",
			ts: 1,
			snippet,
			highlights: [{ start: 1, end: 3 }],
			copies: 1,
		});
		function stubWindows(firstPage: Schemas["SearchHit"][]) {
			const cursors: (string | null)[] = [];
			vi.stubGlobal("fetch", async (req: Request) => {
				const url = new URL(req.url);
				if (url.pathname === "/api/v1/search") {
					const cursor = url.searchParams.get("cursor");
					cursors.push(cursor);
					if (!cursor)
						return Response.json({
							hits: firstPage,
							nextCursor: "1000.42",
							indexing: false,
						});
					return Response.json({
						hits: [hit("T-old", "…部署到生产…")],
						indexing: false,
					});
				}
				return Response.json({ spaces: [] });
			});
			return cursors;
		}
		const more = () =>
			screen.findByRole("option", { name: "显示更多对话内容" });

		it("首个候选窗口为空：内容组仍给出「显示更多」，点它从游标续接到更早的命中", async () => {
			const cursors = stubWindows([]);
			mount();
			type("部署");
			fireEvent.click(await more());
			expect(await screen.findByText("线程 T-old")).toBeInTheDocument();
			expect(cursors).toEqual([null, "1000.42"]);
			// 已到最早：不再给「显示更多」
			expect(
				screen.queryByRole("option", { name: "显示更多对话内容" }),
			).toBeNull();
		});

		it("首窗口命中稀疏：展开后从游标续接，已显示的命中保留", async () => {
			const cursors = stubWindows([hit("T-new", "…部署脚本…")]);
			mount();
			type("部署");
			expect(await screen.findByText("线程 T-new")).toBeInTheDocument();
			fireEvent.click(await more());
			expect(await screen.findByText("线程 T-old")).toBeInTheDocument();
			expect(screen.getByText("线程 T-new")).toBeInTheDocument();
			expect(cursors).toEqual([null, "1000.42"]);
		});
	});

	it("Esc 先退出展开的分组，再关闭面板", () => {
		indexStore.getState().setAll(
			Array.from({ length: 5 }, (_, i) =>
				th(`T-${i}`, `网关 ${i}`, { lastMessageAt: i }),
			),
			1,
		);
		mount();
		type("网关");
		const more = screen.getByRole("option", { name: "显示全部 5 项" });
		fireEvent.click(more);
		expect(
			screen
				.getByRole("group", { name: "线程" })
				.querySelectorAll("[role=option]"),
		).toHaveLength(5);
		fireEvent.keyDown(input(), { key: "Escape" });
		expect(screen.getByRole("option", { name: "显示全部 5 项" })).toBeTruthy();
		fireEvent.keyDown(input(), { key: "Escape" });
		expect(paletteStore.getState().open).toBe(false);
	});

	it("Artifacts 组：标题片段命中并高亮，选中打开 /artifacts/<id>；回收站里的不出现", () => {
		indexStore.getState().setAll([th("T-9", "季度复盘")], 1);
		mount();
		type("季度");
		const groups = screen
			.getAllByRole("group")
			.map((g) => g.getAttribute("aria-label"));
		expect(groups.indexOf("Artifacts")).toBe(groups.indexOf("线程") + 1);
		const group = screen.getByRole("group", { name: "Artifacts" });
		const rows = group.querySelectorAll("[role=option]");
		expect(rows).toHaveLength(1);
		expect(rows[0]).toHaveTextContent("季度报告");
		expect(rows[0]).toHaveTextContent("增长 · 文档 · v3");
		expect(group).not.toHaveTextContent("季度报告草稿");
		expect(
			[...group.querySelectorAll("mark")].map((m) => m.textContent),
		).toEqual(["季度"]);
		fireEvent.click(rows[0] as HTMLElement);
		expect(where()).toBe("/artifacts/art_A");
		expect(paletteStore.getState().open).toBe(false);
	});

	it("类型名与项目名也能匹配，高亮只在标题上", () => {
		mount();
		type("幻灯片");
		let group = screen.getByRole("group", { name: "Artifacts" });
		expect(group.querySelectorAll("[role=option]")).toHaveLength(1);
		expect(group).toHaveTextContent("路线图");
		expect(group.querySelector("mark")).toBeNull();
		type("增长");
		group = screen.getByRole("group", { name: "Artifacts" });
		expect(group.querySelectorAll("[role=option]")).toHaveLength(1);
		expect(group).toHaveTextContent("季度报告");
	});

	it("空查询：最近线程之后是最近打开的至多 3 个 artifact，操作里有「打开 Artifacts」", () => {
		mount();
		const groups = screen
			.getAllByRole("group")
			.map((g) => g.getAttribute("aria-label"));
		expect(groups).toEqual(["最近线程", "最近的 Artifacts", "操作"]);
		const recent = screen.getByRole("group", { name: "最近的 Artifacts" });
		expect(
			[...recent.querySelectorAll("[role=option]")].map(
				(o) => o.querySelector(".text-fg")?.textContent,
			),
		).toEqual(["路线图", "季度报告", "落地页"]);
		fireEvent.click(screen.getByRole("option", { name: "打开 Artifacts" }));
		expect(where()).toBe("/artifacts");
	});

	it("设置组按分区名与关键词匹配：「预算」命中「花费提醒」，选中打开新分区地址", () => {
		mount();
		type("预算");
		const group = screen.getByRole("group", { name: "设置" });
		const rows = group.querySelectorAll("[role=option]");
		expect([...rows].map((r) => r.textContent)).toEqual([
			"预算花费提醒",
			"花费提醒",
		]);
		fireEvent.click(rows[1] as HTMLElement);
		expect(where()).toBe("/settings/spending");
		expect(paletteStore.getState().open).toBe(false);
	});

	it.each([
		["系统提示词", "/settings/bots/defaults#assistant-prompt"],
		["后台研究", "/settings/bots/bot_primary#research"],
		["快捷键", "/settings/input?tab=shortcuts#shortcuts"],
		["审查记录", "/settings/assistant-gate?tab=log#gate-reviews"],
		["通知", "/settings/notifications"],
	])("设置组：搜「%s」第一条就是那一项", (query, to) => {
		mount();
		type(query);
		const group = screen.getByRole("group", { name: "设置" });
		fireEvent.click(group.querySelector("[role=option]") as HTMLElement);
		expect(where()).toBe(to);
	});

	it("设置组：「桌面应用」只在桌面壳里出现", () => {
		const h = host as { desktop: unknown };
		const real = h.desktop;
		const view = mount();
		type("桌面");
		expect(screen.queryByRole("option", { name: "桌面应用" })).toBeNull();
		view.unmount();
		h.desktop = {};
		try {
			mount();
			type("桌面");
			fireEvent.click(screen.getByRole("option", { name: "桌面应用" }));
			expect(where()).toBe("/settings/desktop");
		} finally {
			h.desktop = real;
		}
	});
});
