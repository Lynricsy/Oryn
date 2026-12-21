/**
 * 回顾卡（M54）：导语没到时有占位；三段按内容出现，「做成了」超过 3 条折叠；「还在路上」的非 running 状态写成文字；
 * 「今天建议」带建议卡的可开始 / 不要了，状态随之变化；没有 `ask` 的只展示；折叠行里只留一行提要。数据走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	threads as fixtureThreads,
	M9_IDS,
	M54_RECAP,
	m54RecapContent,
} from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { indexStore } from "../../state/stores";
import type { ToolResultLike } from "../../tool-render/types";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { RecapCard } from "./RecapCard";

let server: MockServer;
let posts: string[] = [];

beforeEach(() => {
	server = new MockServer();
	posts = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			if (req.method === "POST")
				posts.push(new URL(req.url, "http://x").pathname);
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
});

const ctx: TranscriptContextValue = {
	threadId: M9_IDS.main,
	toolResults: new Map(),
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
};

function wrap(node: ReactNode) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<TranscriptContext.Provider value={ctx}>
					{node}
				</TranscriptContext.Provider>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const RESULT: ToolResultLike = {
	content: [],
	details: {
		ok: true,
		runId: M54_RECAP.runId,
		window: {
			start: M54_RECAP.windowStart,
			end: M54_RECAP.windowEnd,
			tz: M54_RECAP.tz,
		},
		content: m54RecapContent(),
	},
};

describe("RecapCard", () => {
	it("参数还在流、导语没到：读屏读到「正在写回顾」，三段都不出现", () => {
		wrap(<RecapCard name="post_recap" args={{}} toolCallId="c1" streaming />);
		expect(screen.getByRole("status")).toHaveTextContent("正在写回顾…");
		expect(screen.queryByRole("heading", { level: 4 })).toBeNull();
	});

	it("结果到了：各段、折叠、状态文字；开始一条建议后它显示已开始", async () => {
		wrap(
			<RecapCard
				name="post_recap"
				args={M54_RECAP.content as unknown as Record<string, unknown>}
				result={RESULT}
				toolCallId="c1"
			/>,
		);
		const card = screen.getByTestId("recap-card");
		expect(
			within(card)
				.getAllByRole("heading", { level: 4 })
				.map((h) => h.textContent),
		).toEqual(["做成了4", "还在路上3", "其他 Bot 的线程2", "今天建议"]);
		// 主人的项目紧跟导语、没有段标题，排在所有段之前
		const projects = within(card).getByRole("region", { name: "你的项目" });
		expect(within(projects).getAllByRole("listitem")).toHaveLength(2);
		// 项目徽标取项目列表里的图标；对不上的项目用名字首字
		await waitFor(() =>
			expect(
				projects.querySelector('[data-recap-project="Oryn"] .avatar'),
			).toHaveTextContent("\u{F14DE}"),
		);
		expect(
			projects.querySelector('[data-recap-project="oryn-demo/webapp"] .avatar'),
		).toHaveTextContent("O");
		expect(within(projects).queryByRole("heading")).toBeNull();
		expect(
			projects.compareDocumentPosition(
				within(card).getAllByRole("heading", { level: 4 })[0] as HTMLElement,
			) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		const others = within(card)
			.getByRole("heading", { name: "其他 Bot 的线程2" })
			.closest("section") as HTMLElement;
		expect(within(others).getByText("做完了")).toBeInTheDocument();
		const done = within(card).getAllByRole("list")[1] as HTMLElement;
		expect(within(done).getAllByRole("listitem")).toHaveLength(3);
		fireEvent.click(within(card).getByTestId("recap-done-more"));
		expect(within(done).getAllByRole("listitem")).toHaveLength(4);
		expect(within(card).getByText("在等你")).toBeInTheDocument();
		expect(within(card).getByText("出错了")).toBeInTheDocument();
		// 没有 ask 的第 3 条只展示
		const start = await within(card).findByRole("button", {
			name: "开始：合并 webapp#142",
		});
		expect(
			within(card).queryByRole("button", { name: "开始：回答折叠计数的问题" }),
		).toBeNull();
		// 建议的状态取到之前按钮不可点
		await waitFor(() => expect(start).toBeEnabled());
		fireEvent.click(start);
		await waitFor(() =>
			expect(posts).toContain(
				`/api/v1/bots/bot_primary/suggestions/${M54_RECAP.suggestionIds[0]}/start`,
			),
		);
		await waitFor(() =>
			expect(
				card.querySelector(
					`[data-recap-next="${M54_RECAP.suggestionIds[0]}"] [data-recap-next-state]`,
				),
			).toHaveTextContent("已开始"),
		);
		// 另一条仍可开始
		expect(
			within(card).getByRole("button", {
				name: "开始：查清 #141 迁移测试超时的原因",
			}),
		).toBeEnabled();
	});
});
