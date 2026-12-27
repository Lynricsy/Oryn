/** 分析页：看哪一组写在地址里、没内容的组不出现、第一次在后台算时有进度、点格子列出那几次合入、派线程只是预填。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import { projects } from "../../../mock/fixtures";
import { MockServer } from "../../../mock/server";
import { uiStore } from "../../../state/ui";
import { Where } from "../projects-test-kit";
import { AnalysisPage } from "./AnalysisPage";

const ORYN = projects[0]?.id ?? "";
const DAY = 86_400_000;
type Data = Schemas["ProjectRepoAnalysis"];

/** 三周里每天两次合入：一次加功能、一次修，动两块代码。 */
function busy(): Data {
	const files = Array.from({ length: 24 }, (_, i) => ({
		path: `${["web", "api", "cmd"][i % 3]}/m${i % 6}/f${i}.ts`,
		lines: 100 + i,
	}));
	const commits = Array.from({ length: 60 }, (_, i) => ({
		sha: String(i).padStart(40, "a"),
		subject: `${i % 2 ? "feat" : "fix"}: 第 ${i} 次`,
		authorName: i % 3 ? "Ann" : "Bob",
		authorEmail: i % 3 ? "ann@example.com" : "bob@example.com",
		committedAt: Date.now() - i * 0.5 * DAY,
		changes: files.flatMap((_, f) => ((f + i) % 2 ? [f, 5, 1] : [])),
	}));
	return {
		ref: "main",
		commit: "c",
		total: 60,
		done: 60,
		pending: false,
		truncated: false,
		files,
		commits,
	};
}

let data: Data;
beforeEach(() => {
	window.innerWidth = 1280;
	data = busy();
	const server = new MockServer();
	vi.stubGlobal(
		"ResizeObserver",
		class {
			observe() {}
			disconnect() {}
		},
	);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			if (new URL(req.url).pathname.endsWith("/repo/analysis"))
				return Response.json(data);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
	window.innerWidth = 1024;
});

function mount(query = "") {
	return render(
		<QueryClientProvider
			client={
				new QueryClient({ defaultOptions: { queries: { retry: false } } })
			}
		>
			<MemoryRouter initialEntries={[`/projects/${ORYN}/analysis${query}`]}>
				<Routes>
					<Route
						path="/projects/:projectId/analysis"
						element={<AnalysisPage />}
					/>
					<Route path="*" element={null} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

it("一次只看一组，换组写进地址，带着地址打开还是那一组", async () => {
	mount();
	await screen.findByTestId("analysis-heat");
	expect(screen.getByTestId("analysis-merges")).toBeInTheDocument();
	expect(screen.queryByTestId("analysis-fixes")).toBeNull();
	fireEvent.click(screen.getByRole("button", { name: "容易出问题" }));
	expect(screen.getByTestId("where")).toHaveTextContent("g=risk");
	expect(screen.getByTestId("analysis-fixes")).toBeInTheDocument();
	expect(screen.queryByTestId("analysis-merges")).toBeNull();
	// 格子图只在第一组
	expect(screen.queryByTestId("analysis-heat")).toBeNull();
	cleanup();
	mount("?g=who");
	expect(await screen.findByTestId("analysis-people")).toBeInTheDocument();
	expect(screen.getByRole("button", { name: "谁在做" })).toHaveAttribute(
		"aria-pressed",
		"true",
	);
});

it("点一格列出那天那一块的合入，刷新后还在", async () => {
	mount();
	const heat = await screen.findByTestId("analysis-heat");
	const cell = heat.querySelector<HTMLElement>(
		'[data-cell][data-level]:not([data-level="0"])',
	);
	fireEvent.click(cell as HTMLElement);
	const list = screen.getByTestId("analysis-merges");
	const n = Number(/，(\d+) 次/.exec(cell?.ariaLabel ?? "")?.[1]);
	expect(n).toBeGreaterThan(0);
	expect(within(list).getAllByTestId("analysis-merge")).toHaveLength(n);
	expect(screen.getByTestId("where")).toHaveTextContent(/row=.+&day=/);
});

it("派线程只把内容填进首页，不会自己发出", async () => {
	mount("?g=risk");
	const fixes = await screen.findByTestId("analysis-fixes");
	fireEvent.click(within(fixes).getAllByRole("button")[2] as HTMLElement);
	fireEvent.click(await screen.findByRole("button", { name: "派线程看看" }));
	expect(screen.getByTestId("where")).toHaveTextContent(/^\/$/);
	const seed = uiStore.getState().takeHomeSeed();
	expect(seed?.projectId).toBe(ORYN);
	expect(seed?.text).toContain("次是修复");
	expect(seed?.text).toContain("第 ");
});

it("第一次在后台算时写着进度", async () => {
	data = { ...busy(), files: [], commits: [], pending: true, done: 20 };
	mount();
	expect(await screen.findByTestId("analysis-computing")).toHaveTextContent(
		"20 / 60",
	);
});

it("只有几次合入的仓库不给分组切换；一行改动都没有时说一句", async () => {
	const all = busy();
	data = {
		...all,
		commits: all.commits.slice(0, 2),
		files: all.files.slice(0, 3),
	};
	data.commits = data.commits.map((c) => ({ ...c, changes: [0, 3, 0] }));
	mount();
	expect(await screen.findByTestId("analysis-merges")).toBeInTheDocument();
	expect(screen.queryByRole("button", { name: "在怎么变" })).toBeNull();
	cleanup();
	data = { ...data, commits: data.commits.map((c) => ({ ...c, changes: [] })) };
	mount();
	expect(await screen.findByText("还没有能分析的改动")).toBeInTheDocument();
});

it("地址里的目录或那天已经不在时当作没选", async () => {
	mount("?at=old/dir&row=nope&day=2001-01-01");
	const heat = await screen.findByTestId("analysis-heat");
	expect(heat.querySelectorAll("[data-area]").length).toBeGreaterThan(0);
	expect(screen.getByTestId("analysis-merges")).toHaveTextContent("最大的几次");
});
