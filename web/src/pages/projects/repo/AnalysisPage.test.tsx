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
const HOUR = 3_600_000;
type Data = Schemas["ProjectRepoAnalysis"];
type Delivery = Schemas["ProjectRepoDelivery"];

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
let delivery: Delivery[];
let asked: string[];
beforeEach(() => {
	window.innerWidth = 1280;
	data = busy();
	delivery = [];
	asked = [];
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
			if (new URL(req.url).pathname.endsWith("/repo/delivery")) {
				asked.push(new URL(req.url).search);
				return Response.json(
					delivery.length > 1 ? delivery.shift() : delivery[0],
				);
			}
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

/** 每次合入都来自一个 PR：改 1 小时、等检查 1 小时、等合入 2 小时。 */
function withPulls(): Delivery {
	const all = busy();
	data = {
		...all,
		commits: all.commits.map((c, i) => ({
			...c,
			subject: `${c.subject} (#${i + 1})`,
		})),
	};
	return {
		pending: false,
		updating: false,
		runs: 40,
		pulls: data.commits.map((c, i) => ({
			number: i + 1,
			firstCommitAt: c.committedAt - 4 * HOUR,
			lastCommitAt: c.committedAt - 3 * HOUR,
			checkedAt: c.committedAt - 2 * HOUR,
			mergedAt: c.committedAt,
		})),
		checks: (["e2e", "test", "lint"] as const).map((name, i) => ({
			name,
			runs: 40,
			failed: [5, 0, 0][i] ?? 0,
			flaky: [3, 0, 0][i] ?? 0,
			fastSeconds: 60,
			typicalSeconds: [120, 900, 30][i] ?? 0,
			slowSeconds: 1000,
			failedPulls: i ? [] : [2],
		})),
	};
}

it("一个 PR 要多久、时间花在哪；检查按失败或耗时排，点开是失败过的那几次", async () => {
	delivery = [withPulls()];
	mount("?g=flow");
	const lead = await screen.findByTestId("analysis-lead");
	expect(lead).toHaveTextContent("4 小时");
	expect(lead).toHaveTextContent(/改25%等检查25%等合入50%/);
	const checks = screen.getByTestId("analysis-checks");
	expect(within(checks).getAllByRole("listitem")).toHaveLength(1);
	fireEvent.click(within(checks).getByRole("button", { name: "最慢" }));
	expect(
		within(checks)
			.getAllByRole("listitem")
			.map((li) => /^(e2e|[a-z]+)/.exec(li.textContent ?? "")?.[0]),
	).toEqual(["test", "e2e", "lint"]);
	fireEvent.click(within(checks).getByRole("button", { name: "常失败" }));
	fireEvent.click(within(checks).getByRole("button", { name: /^e2e/ }));
	const dialog = await screen.findByRole("dialog");
	expect(dialog).toHaveTextContent("40 次里失败 5 次");
	expect(dialog).toHaveTextContent("第 1 次");
});

it("没取到时写原因，重试会马上再取；取过的照样显示", async () => {
	const good = withPulls();
	const issue = { reason: "rate_limited" } as const;
	delivery = [{ ...good, pulls: [], checks: [], runs: 0, issue }, good];
	mount("?g=flow");
	expect(await screen.findByText("GitHub 限流了")).toBeInTheDocument();
	fireEvent.click(screen.getByRole("button", { name: "重试" }));
	expect(await screen.findByTestId("analysis-lead")).toBeInTheDocument();
	expect(asked).toEqual(["", "?retry=true"]);
	cleanup();
	delivery = [{ ...good, issue }];
	mount("?g=flow");
	expect(await screen.findByTestId("analysis-lead")).toBeInTheDocument();
	expect(
		screen.getByText(/限流了，现在显示的是之前取到的/),
	).toBeInTheDocument();
});

it("后台还在取时先显示已有的，取完自己换上", async () => {
	const good = withPulls();
	delivery = [{ ...good, checks: [], pending: true, updating: true }, good];
	mount("?g=flow");
	expect(await screen.findByTestId("analysis-lead")).toBeInTheDocument();
	expect(screen.getByTestId("analysis-flow-pending")).toBeInTheDocument();
	expect(
		await screen.findByTestId("analysis-checks", {}, { timeout: 4000 }),
	).toBeInTheDocument();
	expect(screen.queryByTestId("analysis-flow-pending")).toBeNull();
});

it("地址里的目录或那天已经不在时当作没选", async () => {
	mount("?at=old/dir&row=nope&day=2001-01-01");
	const heat = await screen.findByTestId("analysis-heat");
	expect(heat.querySelectorAll("[data-area]").length).toBeGreaterThan(0);
	expect(screen.getByTestId("analysis-merges")).toHaveTextContent("最大的几次");
});

it("PR 的点用一个 Tab 位，方向键沿时间走", async () => {
	const width = vi
		.spyOn(HTMLElement.prototype, "clientWidth", "get")
		.mockReturnValue(600);
	delivery = [withPulls()];
	mount("?g=flow");
	const lead = await screen.findByTestId("analysis-lead");
	const stops = () =>
		[...lead.querySelectorAll<HTMLElement>("[data-stop]")].filter(
			(e) => e.tabIndex === 0,
		);
	const last = stops()[0] as HTMLElement;
	expect(stops()).toHaveLength(1);
	expect(last).toHaveAccessibleName(/^#1，/);
	last.focus();
	fireEvent.keyDown(last, { key: "ArrowLeft" });
	expect(document.activeElement).toHaveAccessibleName(/^#2，/);
	expect(stops()).toEqual([document.activeElement]);
	width.mockRestore();
});

it("谁在做：人多时先列一部分，展开后提交作者也在", async () => {
	const all = busy();
	data = {
		...all,
		commits: all.commits.map((c, i) =>
			i % 10 ? { ...c, role: { role: `r${i % 10}`, agent: true } } : c,
		),
	};
	mount("?g=who");
	const people = await screen.findByTestId("analysis-people");
	expect(within(people).queryByTitle("Bob")).toBeNull();
	fireEvent.click(
		within(people).getByRole("button", { name: /^还有 \d+ 个$/ }),
	);
	expect(within(people).getAllByText("Bob").length).toBeGreaterThan(0);
	expect(within(people).queryByRole("button", { name: /^还有/ })).toBeNull();
});
