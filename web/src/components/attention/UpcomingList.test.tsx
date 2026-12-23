/**
 * 「接下来」列表（M48）：组间顺序固定（定时 → 在等的事件 → 研究话题）、触发按事件生成文案并带上次运行与次数、
 * botId 过滤、Bot 名字开关；点定时打开定时对话框、点研究话题打开跟进列表，点触发到项目设置的 GitHub 页。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AttentionUpcoming } from "../../lib/attention";
import { MockServer } from "../../mock/server";
import { shellDialogStore } from "../../state/shell-dialog";
import { ShellDialogs } from "../layout/ShellDialogs";
import { UpcomingList } from "./UpcomingList";

const NOW = new Date(2026, 11, 5, 8, 0).getTime();

const ITEMS: AttentionUpcoming[] = [
	{
		kind: "topic",
		botId: "bot_primary",
		id: "rt_1",
		name: "Bun 1.3 发布",
		nextRunAt: NOW + 2 * 86_400_000,
	},
	{
		kind: "trigger",
		botId: "bot_r",
		id: "ght_1",
		name: "新 PR 先看依赖",
		event: "pull_request_opened",
		projectId: "prj_1",
		repo: "acme/web",
		lastRunAt: NOW - 3 * 3600_000,
		runCount: 4,
	},
	{
		kind: "trigger",
		botId: "bot_r",
		id: "ght_2",
		name: "打标签的 issue",
		event: "issue_labeled",
		label: "bug",
		projectId: "prj_1",
		runCount: 0,
	},
	{
		kind: "schedule",
		botId: "bot_primary",
		id: "sch_1",
		name: "早上看 CI",
		nextRunAt: new Date(2026, 11, 6, 9, 0).getTime(),
	},
];

function mount(ui: React.ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				{ui}
				<ShellDialogs />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	shellDialogStore.setState({ dialog: null });
});

const kinds = () =>
	[...document.querySelectorAll<HTMLElement>("[data-upcoming]")].map(
		(e) => e.dataset.upcoming,
	);

describe("UpcomingList", () => {
	it("定时 → 在等的事件 → 研究话题；触发写成「等 repo 有新 PR」并带上次运行与次数", () => {
		mount(<UpcomingList items={ITEMS} now={NOW} />);
		expect(kinds()).toEqual(["schedule", "trigger", "trigger", "topic"]);
		const [sched, pr, label] = document.querySelectorAll("[data-upcoming]");
		expect(sched).toHaveTextContent("早上看 CI");
		expect(sched).toHaveTextContent("明天 9:00");
		expect(pr).toHaveTextContent("等 acme/web 有新 PR");
		expect(pr).toHaveTextContent("新 PR 先看依赖 · 上次 3小时前 · 共 4 次");
		expect(pr).toHaveAttribute("href", "/projects/prj_1/settings/github");
		// 项目不是 GitHub 仓库时退回项目名（这里取不到就写「这个项目」）
		expect(label).toHaveTextContent("等 这个项目 的 issue 打上「bug」");
		expect(label).toHaveTextContent("还没运行过");
	});

	it("botId 只列这个 Bot 的；空了不渲染", () => {
		const { unmount } = mount(
			<UpcomingList items={ITEMS} now={NOW} botId="bot_r" />,
		);
		expect(kinds()).toEqual(["trigger", "trigger"]);
		unmount();
		const { container } = mount(
			<UpcomingList items={ITEMS} now={NOW} botId="bot_x" />,
		);
		expect(container).toBeEmptyDOMElement();
	});

	it("showBot 在行里写 Bot 名字；点研究话题打开跟进列表", async () => {
		mount(<UpcomingList items={ITEMS} now={NOW} showBot />);
		await waitFor(() =>
			expect(
				document.querySelector('[data-upcoming="schedule"]'),
			).toHaveTextContent("全局助手"),
		);
		fireEvent.click(
			document.querySelector('[data-upcoming="topic"]') as HTMLElement,
		);
		expect(await screen.findByRole("dialog")).toHaveTextContent("跟进");
	});

	it("点定时打开定时对话框", async () => {
		mount(<UpcomingList items={ITEMS} now={NOW} />);
		fireEvent.click(
			document.querySelector('[data-upcoming="schedule"]') as HTMLElement,
		);
		expect(await screen.findByRole("dialog")).toBeVisible();
	});
});
