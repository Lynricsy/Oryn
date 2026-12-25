/**
 * 设置 → Bots → 某个 Bot（M49）：巡视卡紧跟电脑卡（开关写默认值、恢复默认、上次 / 下次、范围、现在看一眼、近期建议）；
 * 工作日志（分页、总数、删除前确认、主 Bot 一行说明链到助手记忆）；备忘历史（查看、谁覆盖的、恢复）。走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { confirmStore, settleConfirm } from "../../lib/confirm";
import { M44_IDS, M46_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import BotsSettings from "./BotsSettings";

let server: MockServer;

beforeEach(() => {
	server = new MockServer();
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
	settleConfirm(false);
});

function mount(botId: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[`/settings/bots/${botId}`]}>
				<Routes>
					<Route path="/settings/bots/:botId" element={<BotsSettings />} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

describe("BotPatrolCard", () => {
	it("专职 Bot：紧跟电脑卡，默认开；范围、上次 / 下次与近期建议", async () => {
		mount(M44_IDS.researcher);
		const card = await screen.findByTestId("bot-patrol");
		const computer = await screen.findByTestId("bot-computer");
		const reach = await screen.findByTestId("bot-reach");
		expect(
			computer.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(
			card.compareDocumentPosition(reach) & Node.DOCUMENT_POSITION_FOLLOWING,
		).toBeTruthy();
		expect(screen.getByTestId("bot-patrol-default")).toHaveTextContent(
			"默认：开（专职 Bot）",
		);
		expect(
			within(screen.getByTestId("bot-patrol")).getByRole("switch"),
		).toBeChecked();
		expect(screen.getByTestId("bot-patrol-scope")).toHaveTextContent(
			/能看到：\d+ 个派出的线程、\d+ 个定时、1 个事项/,
		);
		expect(screen.getByTestId("bot-patrol-times")).toHaveTextContent(
			/上次 .* · 下次 /,
		);
		const recent = screen.getByTestId("bot-patrol-recent");
		expect(within(recent).getAllByText("待处理")).toHaveLength(4);
		expect(within(recent).getByText("已开始")).toBeInTheDocument();
		expect(within(recent).getByText("不要了")).toBeInTheDocument();
		expect(within(recent).getByText("已过期")).toBeInTheDocument();
		expect(screen.getByText(/不调模型、不花钱/)).toBeInTheDocument();
	});

	it("关掉：开着的建议一并过期、现在看一眼不可点；恢复默认回到开", async () => {
		mount(M44_IDS.researcher);
		await screen.findByTestId("bot-patrol");
		fireEvent.click(
			within(screen.getByTestId("bot-patrol")).getByRole("switch"),
		);
		await waitFor(() =>
			expect(screen.getByTestId("bot-patrol-default")).toHaveTextContent(
				"你改过",
			),
		);
		expect(
			within(screen.getByTestId("bot-patrol")).getByRole("switch"),
		).not.toBeChecked();
		expect(screen.getByText("现在看一眼").closest("button")).toBeDisabled();
		expect(
			server.patrol.suggestions.filter(
				(s) => s.botId === M44_IDS.researcher && s.status === "open",
			),
		).toHaveLength(0);
		fireEvent.click(
			within(screen.getByTestId("bot-patrol")).getByText("恢复默认"),
		);
		await waitFor(() =>
			expect(
				within(screen.getByTestId("bot-patrol")).getByRole("switch"),
			).toBeChecked(),
		);
		fireEvent.click(screen.getByText("现在看一眼"));
		await screen.findByText(/看过了/);
	});

	it("主动提建议：失焦提交 0–20 的整数，越界不发请求并还原；恢复默认发 null", async () => {
		const bodies: unknown[] = [];
		const inner = globalThis.fetch;
		vi.stubGlobal(
			"fetch",
			async (input: RequestInfo | URL, init?: RequestInit) => {
				const req = input instanceof Request ? input : new Request(input, init);
				if (req.method === "PUT" && req.url.endsWith("/patrol/suggest-limit"))
					bodies.push(await req.clone().json());
				return inner(req);
			},
		);
		mount(M44_IDS.researcher);
		const input = await screen.findByTestId("bot-suggest-daily");
		const row = () =>
			screen.getByTestId("bot-suggest-daily").closest("li") as HTMLElement;
		expect(input).toHaveValue(3);
		expect(within(row()).queryByText("恢复默认")).toBeNull();

		fireEvent.change(input, { target: { value: "5" } });
		fireEvent.blur(input);
		await waitFor(() => expect(bodies).toEqual([{ daily: 5 }]));
		await waitFor(() =>
			expect(screen.getByTestId("bot-suggest-daily")).toHaveValue(5),
		);

		const now = screen.getByTestId("bot-suggest-daily");
		fireEvent.change(now, { target: { value: "99" } });
		fireEvent.blur(now);
		expect(now).toHaveValue(5);
		expect(bodies).toHaveLength(1);

		fireEvent.click(within(row()).getByRole("button", { name: "恢复默认" }));
		await waitFor(() =>
			expect(bodies).toEqual([{ daily: 5 }, { daily: null }]),
		);
		await waitFor(() =>
			expect(screen.getByTestId("bot-suggest-daily")).toHaveValue(3),
		);
	});

	it("主 Bot 默认关；写手没有范围时说明不会跑", async () => {
		const { unmount } = mount(M44_IDS.primary);
		await screen.findByTestId("bot-patrol");
		expect(screen.getByTestId("bot-patrol-default")).toHaveTextContent(
			"默认：关（主 Bot）",
		);
		expect(screen.getByTestId("bot-patrol-scope")).toHaveTextContent(
			"巡视关着",
		);
		unmount();
		mount(M46_IDS.writer);
		await screen.findByTestId("bot-patrol");
		expect(screen.getByTestId("bot-patrol-scope")).toHaveTextContent(
			"没有范围",
		);
	});
});

describe("BotJournalCard", () => {
	it("分页、总数；删除前确认并写明不可恢复", async () => {
		mount(M44_IDS.researcher);
		const card = await screen.findByTestId("bot-journal");
		await waitFor(() =>
			expect(screen.getByTestId("bot-journal-total")).toHaveTextContent(
				"共 23 条",
			),
		);
		expect(card.parentElement?.querySelectorAll("[data-journal]")).toHaveLength(
			10,
		);
		fireEvent.click(screen.getByText("下一页"));
		await screen.findByText("第 11–20 条");

		const first = card.parentElement?.querySelector(
			"[data-journal]",
		) as HTMLElement;
		fireEvent.click(within(first).getByRole("button", { name: /删除/ }));
		await waitFor(() => expect(confirmStore.getState().pending).not.toBeNull());
		expect(confirmStore.getState().pending?.body).toContain("不能恢复");
		expect(confirmStore.getState().pending?.danger).toBe(true);
		settleConfirm(true);
		await waitFor(() =>
			expect(screen.getByTestId("bot-journal-total")).toHaveTextContent(
				"共 22 条",
			),
		);
	});

	it("主 Bot：一行说明并链到助手记忆", async () => {
		mount(M44_IDS.primary);
		const line = await screen.findByTestId("bot-journal-primary");
		expect(within(line).getByRole("link")).toHaveAttribute(
			"href",
			"/settings/assistant-memory",
		);
	});
});

describe("NotesHistory", () => {
	it("查看旧版（谁覆盖的）、恢复后备忘换回且当前文本也留一版", async () => {
		mount(M44_IDS.researcher);
		const notes = await screen.findByTestId("bot-notes");
		await waitFor(() =>
			expect(within(notes).getByRole("textbox")).toHaveValue(
				"- 主人更关心评测方法，不太关心新架构\n- 早报 8 点发，周末不发",
			),
		);
		fireEvent.click(screen.getByTestId("notes-history"));
		const dialog = await screen.findByTestId("notes-history-dialog");
		await within(dialog).findByText("被你改写");
		expect(within(dialog).getByText("被 Bot 改写")).toBeInTheDocument();
		expect(within(dialog).getByText("导入时改写")).toBeInTheDocument();
		fireEvent.click(within(dialog).getByText("被 Bot 改写"));
		expect(screen.getByTestId("notes-history-text")).toHaveTextContent(
			"定价对比只看托管版",
		);
		fireEvent.click(screen.getByText("恢复这一版"));
		await waitFor(() =>
			expect(within(notes).getByRole("textbox")).toHaveValue(
				"- 主人更关心评测方法，不太关心新架构\n- 早报 8 点发，周末也发\n- 定价对比只看托管版",
			),
		);
		fireEvent.click(screen.getByTestId("notes-history"));
		const again = await screen.findByTestId("notes-history-dialog");
		await within(again).findByText("恢复旧版时改写");
	});
});
