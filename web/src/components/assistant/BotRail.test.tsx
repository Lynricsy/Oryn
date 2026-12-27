/**
 * Bot 对话的右侧栏：状态那一句写等你的件数；并排时输入框上那张卡不重复；对在做事项的建议挂到那一行；电脑、文件库、备忘
 * 一行一个入口；动态从主线转录派生，点一条回到主线那个回合；点开的线程是侧栏里的一层，返回后还在原处。数据走 mock 后端。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetTurnTitleBackfill } from "../../api/turn-titles-queries";
import {
	buildM9Transcripts,
	threads as fixtureThreads,
	M9_IDS,
	M46_IDS,
} from "../../mock/fixtures";
import { M49_PATROL_IDS } from "../../mock/patrol";
import { MockServer } from "../../mock/server";
import { M49_ITEM_IDS } from "../../mock/workitems";
import { getThreadStore, indexStore } from "../../state/stores";
import { isRecord } from "../../tool-render/util";
import { revealInProcess } from "../transcript/process-view";
import { BotRail } from "./BotRail";
import type { ComputerView } from "./computer-view";

vi.mock("../transcript/process-view", () => ({
	revealInProcess: vi.fn(() => Promise.resolve(true)),
}));

let server: MockServer;
let requests: string[] = [];

beforeEach(() => {
	server = new MockServer();
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			requests.push(`${req.method} ${new URL(req.url, "http://x").pathname}`);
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
	resetTurnTitleBackfill();
	vi.unstubAllGlobals();
	vi.mocked(revealInProcess).mockClear();
	indexStore.getState().setAll([], 0);
	getThreadStore(M9_IDS.main).setState({ entries: [], windowStart: 0 });
});

function mount(
	botId: string,
	threadId: string,
	{
		beside = true,
		main = true,
		onChat = () => {},
		onComputer = () => {},
	}: {
		beside?: boolean;
		main?: boolean;
		onChat?: () => void;
		onComputer?: (view: ComputerView | null) => void;
	} = {},
) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<BotRail
					botId={botId}
					threadId={threadId}
					main={main}
					available
					compact={!beside}
					beside={beside}
					shown
					computer={null}
					onComputer={onComputer}
					onChat={onChat}
					onMessage={() => {}}
				/>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const DOCKED = ["confirm", "gate", "ask"];

describe("BotRail", () => {
	it("台面：没设过头像的全局助手是会动的白狐；自己设过的用自己的", async () => {
		const view = mount("bot_primary", M9_IDS.main);
		const stage = await screen.findByTestId("character-stage");
		expect(stage).toBeInTheDocument();
		view.unmount();

		await server.handleFetch(
			new Request("http://localhost/api/v1/settings/assistant-identity", {
				method: "PUT",
				headers: { "content-type": "application/json" },
				body: JSON.stringify({ avatarIcon: "🦉" }),
			}),
		);
		mount("bot_primary", M9_IDS.main);
		expect((await screen.findAllByText("🦉")).length).toBeGreaterThan(0);
		expect(screen.queryByTestId("character-stage")).toBeNull();
	});

	it("状态写等你的总件数；并排时输入框上的卡不重复列，窄屏全列", async () => {
		const { waiting } = server.attention.snapshot("bot_primary");
		const docked = waiting.filter(
			(w) => w.threadId === M9_IDS.main && DOCKED.includes(w.kind),
		);
		expect(docked.length).toBeGreaterThan(0);
		const shown = async () => {
			fireEvent.click(await screen.findByTestId("rail-needs-more"));
			return document.querySelectorAll("li[data-attention-card]").length;
		};
		const wide = mount("bot_primary", M9_IDS.main);
		await waitFor(() =>
			expect(screen.getByTestId("bot-side-status")).toHaveTextContent(
				`${waiting.length} 件等你`,
			),
		);
		const besideCount = await shown();
		wide.unmount();
		mount("bot_primary", M9_IDS.main, { beside: false });
		expect((await shown()) - besideCount).toBe(docked.length);
	});

	it("建议：对在做事项的挂在那一行上，其余单独列并能开始；不要了就关掉", async () => {
		mount("bot_primary", M9_IDS.main);
		const loose = await screen.findByTestId("bot-side-suggestions");
		const ci = loose.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.primaryCiFailed}"]`,
		) as HTMLElement;
		expect(within(ci).getByRole("button", { name: "开始" })).toBeVisible();
		expect(
			loose.querySelector(
				`[data-suggestion="${M49_PATROL_IDS.primaryItemStale}"]`,
			),
		).toBeNull();
		const row = document.querySelector(
			`[data-work-item="${M49_ITEM_IDS.nightly}"]`,
		) as HTMLElement;
		expect(row).toHaveTextContent("4 天没动静");
		fireEvent.click(
			row.querySelector("[data-work-item-suggestion]") as HTMLElement,
		);
		const dialog = await screen.findByRole("dialog", {
			name: "事项 #9 超过 3 天没动静",
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "不要了" }));
		await waitFor(() =>
			expect(
				server.patrol.suggestions.find(
					(s) => s.id === M49_PATROL_IDS.primaryItemStale,
				)?.status,
			).toBe("dismissed"),
		);
	});

	it("什么都没有的 Bot：一句空状态，电脑行只读状态、不唤醒，点开它自己的电脑", async () => {
		const onComputer = vi.fn();
		mount(M46_IDS.writer, "T-writer-main", { onComputer });
		const computer = await screen.findByTestId("bot-side-computer");
		await waitFor(() =>
			expect(computer).toHaveAttribute("data-line", "unused"),
		);
		fireEvent.click(computer);
		expect(onComputer).toHaveBeenCalledWith({ screen: null, big: false });
		expect(await screen.findByTestId("bot-side-empty")).toBeVisible();
		expect(screen.queryByTestId("bot-side-needs")).toBeNull();
		expect(screen.queryByTestId("bot-side-items")).toBeNull();
		expect(requests.some((r) => r.startsWith("POST"))).toBe(false);
	});

	it("和别的 Bot 共用的电脑写明「共享」", async () => {
		mount("bot_primary", M9_IDS.main);
		const computer = await screen.findByTestId("bot-side-computer");
		await waitFor(() => expect(computer).toHaveTextContent("共享"));
	});

	it("备忘没保存就关掉，再打开草稿还在", async () => {
		mount("bot_primary", M9_IDS.main);
		fireEvent.click(await screen.findByTestId("rail-notes"));
		const box = await screen.findByRole("textbox", { name: "备忘" });
		expect(box).toHaveValue(server.assistant.notes.text);
		fireEvent.change(box, { target: { value: "还没保存" } });
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		fireEvent.click(screen.getByTestId("rail-notes"));
		expect(await screen.findByRole("textbox", { name: "备忘" })).toHaveValue(
			"还没保存",
		);
	});

	it("动态：按天分组，没说话的自动回合淡色；点一条先回到对话再定位那个回合", async () => {
		const entries = buildM9Transcripts()[M9_IDS.main] ?? [];
		getThreadStore(M9_IDS.main).setState({ entries, windowStart: 0 });
		const onChat = vi.fn();
		mount("bot_primary", M9_IDS.main, { beside: false, onChat });
		fireEvent.click(await screen.findByRole("tab", { name: "动态" }));
		const timeline = await screen.findByTestId("bot-side-timeline");
		expect(
			timeline.querySelectorAll("[data-timeline-day]").length,
		).toBeGreaterThanOrEqual(2);
		const entry = (text: string) =>
			within(timeline).getByText(text).closest("button") as HTMLElement;
		// 控制面生成过标题的回合：标题与结果用模型写的
		await waitFor(() =>
			expect(entry("设明早看发布说明的提醒")).toHaveTextContent(
				"已约好明早 9:30 提醒「看发布说明」",
			),
		);
		expect(entry("复查夜间测试结果")).toHaveAttribute("data-tone", "quiet");
		// 还有没标题的回合：请求一次补生成
		await waitFor(() =>
			expect(requests).toContain(
				`POST /api/v1/threads/${M9_IDS.main}/turn-titles/backfill`,
			),
		);
		const owner = entries.find(
			(e) =>
				isRecord(e.payload) &&
				isRecord(e.payload.message) &&
				e.payload.message.content === "发布说明草稿写好了吗？",
		);
		fireEvent.click(entry("查发布说明草稿进度"));
		expect(onChat).toHaveBeenCalledTimes(1);
		expect(revealInProcess).toHaveBeenCalledWith(M9_IDS.main, {
			entryId: owner?.entryId,
			seq: owner?.seq,
		});
	});

	it("事项在等一张卡、同时有线程在跑：图标写等你，点它去那张卡，不进线程", async () => {
		mount("bot_primary", M9_IDS.main);
		const row = await waitFor(() => {
			const el = document.querySelector<HTMLElement>(
				`[data-work-item="${M49_ITEM_IDS.release}"]`,
			);
			if (!el) throw new Error("事项还没到");
			return el;
		});
		fireEvent.click(within(row).getByRole("button", { name: "在等你" }));
		expect(screen.queryByTestId("worker-layer")).toBeNull();
		expect(
			(document.activeElement as HTMLElement).dataset.attentionCard,
		).toBeTruthy();
	});

	it("点开派出的线程盖住侧栏，返回后焦点回到刚才那一行", async () => {
		mount("bot_primary", M9_IDS.main);
		const items = await screen.findByTestId("bot-side-items");
		// 事项到了以后，有事项的线程并进事项行，剩下的才单独成行
		await waitFor(() =>
			expect(items.querySelector("[data-work-item]")).toBeTruthy(),
		);
		const row = document.querySelector("button[data-worker]") as HTMLElement;
		row.focus();
		fireEvent.click(row);
		const layer = await screen.findByTestId("worker-layer");
		fireEvent.click(within(layer).getByTestId("rail-back"));
		await waitFor(() =>
			expect(screen.queryByTestId("worker-layer")).toBeNull(),
		);
		expect(row).toHaveFocus();
	});
});
