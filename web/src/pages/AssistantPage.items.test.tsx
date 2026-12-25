/**
 * 主线页的事项（M49）：`/items/:n` 解析出所属 Bot，原地换成它的主线 `?item=N` 并打开事项对话框；主线页里的 `?item=` 直接打开；
 * 窄屏「现场」里点事项同样打开对话框。`ThreadScreen` 换成桩，数据走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { threads as fixtureThreads, M44_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { M49_ITEM_IDS } from "../mock/workitems";
import { indexStore } from "../state/stores";
import { AssistantPage } from "./AssistantPage";
import type * as ThreadPageModule from "./ThreadPage";
import { WorkItemPage } from "./WorkItemPage";

vi.mock("./ThreadPage", async (orig) => ({
	...(await orig<typeof ThreadPageModule>()),
	ThreadScreen: ({
		threadId,
		header,
	}: {
		threadId: string;
		header?: (l: ThreadPageModule.ScreenHeaderLayout) => React.ReactNode;
	}) => (
		<div data-testid="screen" data-thread={threadId}>
			{header?.({
				sidebarToggle: false,
				veil: 64,
				chromeLeft: false,
				chromeRight: false,
			})}
		</div>
	),
}));

let server: MockServer;
let width = 0;

beforeEach(() => {
	server = new MockServer();
	width = window.innerWidth;
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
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
	window.innerWidth = width;
	indexStore.getState().setAll([], 0);
});

function Where() {
	const l = useLocation();
	return <span data-testid="where">{`${l.pathname}${l.search}`}</span>;
}

function mount(path: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route path="/assistant/b/:botId" element={<AssistantPage />} />
					<Route path="/items/:n" element={<WorkItemPage />} />
				</Routes>
				<Where />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("AssistantPage：事项（M49）", () => {
	it("/items/:n 跳到所属 Bot 的主线并打开事项对话框", async () => {
		mount(`/items/${M49_ITEM_IDS.rag}`);
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				`/assistant/b/${M44_IDS.researcher}?item=${M49_ITEM_IDS.rag}`,
			),
		);
		expect(
			await screen.findByRole("dialog", { name: /#11 RAG 评测方法综述/ }),
		).toBeInTheDocument();
	});

	it("编号不存在：说明找不到，不跳转", async () => {
		mount("/items/999");
		expect(
			await screen.findByText("找不到这个事项，可能已经删除"),
		).toBeInTheDocument();
		expect(screen.getByTestId("where")).toHaveTextContent("/items/999");
	});

	it("窄屏「现场」里点事项打开对话框", async () => {
		window.innerWidth = 390;
		mount("/assistant/b/bot_primary");
		fireEvent.click(await screen.findByTestId("bot-side-toggle"));
		const side = await screen.findByTestId("bot-side");
		const row = await waitFor(() => {
			const el = side.querySelector(
				`[data-work-item="${M49_ITEM_IDS.release}"]`,
			);
			expect(el).toBeTruthy();
			return el as HTMLElement;
		});
		fireEvent.click(within(row).getAllByRole("link")[0] as HTMLElement);
		expect(
			await screen.findByRole("dialog", { name: /#12 发布 v2.3/ }),
		).toBeInTheDocument();
	});
});
