/**
 * Bot 主线右栏（M48 S5，按 Muse 的侧栏重做）：页头的「N 件等你」「N 个在跑」胶囊（为 0 不显示；在跑点开侧栏的「它派出的」）、
 * 电脑按钮（只读、不唤醒、链到电脑页）与「…」菜单（备忘从这里打开）；「需要你」一行一条，并排时主线自己输入坞里的卡不重复；
 * 对在做事项的建议并进那一行；空区块不渲染、全空时一行空状态；时间线从主线转录派生，按天分组，点一条跳到主线。
 * 数据走 mock 后端。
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
import { botCards } from "../../lib/attention";
import type * as botWorkers from "../../lib/bot-workers";
import { revealBotWorkers } from "../../lib/bot-workers";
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
import type * as reveal from "../transcript/reveal";
import { revealWhenReady } from "../transcript/reveal";
import { BotSide } from "./BotSide";

vi.mock("../../lib/bot-workers", async (orig) => ({
	...(await orig<typeof botWorkers>()),
	revealBotWorkers: vi.fn(),
}));

vi.mock("../transcript/reveal", async (orig) => ({
	...(await orig<typeof reveal>()),
	revealWhenReady: vi.fn(() => Promise.resolve(true)),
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
	vi.mocked(revealBotWorkers).mockClear();
	vi.mocked(revealWhenReady).mockClear();
	indexStore.getState().setAll([], 0);
	getThreadStore(M9_IDS.main).setState({ entries: [], windowStart: 0 });
});

function mount(
	botId: string,
	threadId: string,
	column = true,
	onShowChat?: () => void,
) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<div data-testid="bot-side">
					<BotSide
						botId={botId}
						threadId={threadId}
						column={column}
						onShowChat={onShowChat}
					/>
				</div>
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const needs = () => screen.findByTestId("bot-side-needs");

describe("BotSide", () => {
	it("页头胶囊与「需要你」：卡片一行一条（输入坞里的不重复），派出的线程与「在跑」都点开侧栏", async () => {
		const snap = server.attention.snapshot("bot_primary");
		const cards = botCards(snap.waiting);
		const workers = snap.waiting.length - cards.length;
		const running = snap.running.bot_primary ?? 0;
		// 夹具：主 Bot 有卡、有等你的 worker、有在跑的 worker
		expect(cards.length).toBeGreaterThan(0);
		expect(workers).toBeGreaterThan(0);
		expect(running).toBeGreaterThan(0);
		mount("bot_primary", M9_IDS.main);
		expect(
			await screen.findByTestId("bot-side-waiting-count"),
		).toHaveTextContent(`${snap.waiting.length} 件等你`);
		expect(screen.getByTestId("bot-side-running")).toHaveTextContent(
			`${running} 个在跑`,
		);
		const docked = cards.filter(
			(w) =>
				w.threadId === M9_IDS.main &&
				(w.kind === "confirm" || w.kind === "gate" || w.kind === "ask"),
		);
		expect(docked.length).toBeGreaterThan(0);
		const section = await needs();
		await waitFor(() =>
			expect(section.querySelectorAll("li[data-attention-card]")).toHaveLength(
				cards.length - docked.length,
			),
		);
		expect(within(section).getByTestId("bot-side-in-dock")).toHaveTextContent(
			`另有 ${docked.length} 件在左边主线的输入框里`,
		);
		fireEvent.click(screen.getByTestId("bot-side-running"));
		expect(revealBotWorkers).toHaveBeenCalledWith("bot_primary");
		fireEvent.click(screen.getByTestId("bot-side-workers-waiting"));
		expect(revealBotWorkers).toHaveBeenCalledTimes(2);
		expect(screen.getByTestId("bot-side-workers-waiting")).toHaveTextContent(
			`另有 ${workers} 个派出的线程在等你`,
		);
	});

	it("能就地作答的卡：点行展开成紧凑卡；窄屏（不并排）主线自己的卡也成行", async () => {
		const cards = botCards(server.attention.snapshot("bot_primary").waiting);
		mount("bot_primary", M9_IDS.main, false);
		const section = await needs();
		await waitFor(() =>
			expect(section.querySelectorAll("li[data-attention-card]")).toHaveLength(
				cards.length,
			),
		);
		expect(screen.queryByTestId("bot-side-in-dock")).toBeNull();
		const row = section.querySelector(
			'li[data-attention-kind="confirm"]',
		) as HTMLElement;
		expect(row.querySelector("article")).toBeNull();
		fireEvent.click(within(row).getAllByRole("button")[0] as HTMLElement);
		expect(row.querySelector("article[data-attention-card]")).toBeTruthy();
	});

	it("建议：对在做事项的那条并进事项行（不再单独成行），其余在「需要你」里带「开始」", async () => {
		mount("bot_primary", M9_IDS.main);
		const section = await needs();
		await waitFor(() =>
			expect(
				section.querySelector(
					`[data-suggestion="${M49_PATROL_IDS.primaryCiFailed}"]`,
				),
			).toBeTruthy(),
		);
		const ci = section.querySelector(
			`[data-suggestion="${M49_PATROL_IDS.primaryCiFailed}"]`,
		) as HTMLElement;
		expect(within(ci).getByRole("button", { name: "开始" })).toBeVisible();
		const row = await waitFor(() => {
			const el = document.querySelector(
				`[data-work-item="${M49_ITEM_IDS.nightly}"]`,
			);
			if (!el?.querySelector("[data-work-item-suggestion]"))
				throw new Error("事项行上还没有建议");
			return el as HTMLElement;
		});
		expect(
			section.querySelector(
				`[data-suggestion="${M49_PATROL_IDS.primaryItemStale}"]`,
			),
		).toBeNull();
		expect(row).toHaveTextContent("4 天没动静");
		fireEvent.click(
			row.querySelector("[data-work-item-suggestion]") as HTMLElement,
		);
		const dialog = await screen.findByRole("dialog", {
			name: "事项 #9 超过 3 天没动静",
		});
		expect(dialog).toHaveTextContent("看看现在卡在哪");
		fireEvent.click(within(dialog).getByRole("button", { name: "不要了" }));
		await waitFor(() =>
			expect(
				server.patrol.suggestions.find(
					(s) => s.id === M49_PATROL_IDS.primaryItemStale,
				)?.status,
			).toBe("dismissed"),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	});

	it("电脑按钮：只读状态（不唤醒），链到这个 Bot 的电脑页；空区块都不渲染，全空时一行空状态", async () => {
		mount(M46_IDS.writer, "T-writer-main");
		const computer = await screen.findByTestId("bot-side-computer");
		await waitFor(() =>
			expect(computer).toHaveAttribute("data-line", "unused"),
		);
		expect(computer).toHaveAccessibleName("它的电脑：不用电脑");
		expect(computer).toHaveAttribute(
			"href",
			`/assistant/b/${encodeURIComponent(M46_IDS.writer)}/computer`,
		);
		expect(await screen.findByTestId("bot-side-empty")).toBeVisible();
		for (const id of [
			"bot-side-needs",
			"bot-side-schedule",
			"bot-side-items",
			"bot-side-timeline",
			"bot-side-waiting-count",
			"bot-side-running",
		])
			expect(screen.queryByTestId(id)).toBeNull();
		expect(requests.some((r) => r.startsWith("POST"))).toBe(false);
	});

	it("共享电脑写明「共享」", async () => {
		mount("bot_primary", M9_IDS.main);
		const computer = await screen.findByTestId("bot-side-computer");
		await waitFor(() => expect(computer).toHaveAttribute("data-line"));
		expect(computer.getAttribute("aria-label")).toContain("共享");
		expect(computer).toHaveAttribute("href", "/assistant/computer");
		expect(requests.some((r) => r.startsWith("POST"))).toBe(false);
	});

	it("备忘从「…」菜单打开：没保存的草稿关掉再开还在", async () => {
		mount("bot_primary", M9_IDS.main);
		fireEvent.click(await screen.findByRole("button", { name: "现场操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "备忘" }));
		const dialog = await screen.findByRole("dialog", { name: "备忘" });
		const box = await within(dialog).findByRole("textbox", { name: "备忘" });
		expect(box).toHaveValue(server.assistant.notes.text);
		fireEvent.change(box, { target: { value: "还没保存" } });
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		fireEvent.click(screen.getByRole("button", { name: "现场操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: "备忘" }));
		expect(await screen.findByRole("textbox", { name: "备忘" })).toHaveValue(
			"还没保存",
		);
	});

	it("时间线：主线转录按天分组；点一条先露出聊天再定位到主线里那个回合", async () => {
		const entries = buildM9Transcripts()[M9_IDS.main] ?? [];
		getThreadStore(M9_IDS.main).setState({ entries, windowStart: 0 });
		const onShowChat = vi.fn();
		mount("bot_primary", M9_IDS.main, false, onShowChat);
		const timeline = await screen.findByTestId("bot-side-timeline");
		// 夹具跨了三天：至少分成两组；收起的组都展开
		await waitFor(() =>
			expect(
				timeline.querySelectorAll("[data-timeline-day]").length,
			).toBeGreaterThanOrEqual(2),
		);
		for (const b of within(timeline).getAllByRole("button", {
			expanded: false,
		}))
			fireEvent.click(b);
		const entry = (text: string) =>
			within(timeline).getByText(text).closest("button") as HTMLElement;
		// 控制面生成过标题的回合：标题与结果用模型写的
		await waitFor(() =>
			expect(entry("设明早看发布说明的提醒")).toHaveTextContent(
				"已约好明早 9:30 提醒「看发布说明」",
			),
		);
		// 自动回合没说话：模型结果照样淡色
		expect(entry("复查夜间测试结果")).toHaveAttribute("data-tone", "quiet");
		// 没有标题的回合（线程回报）回落到派生文字
		expect(within(timeline).getByText(/在等你/)).toBeVisible();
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
		expect(onShowChat).toHaveBeenCalledTimes(1);
		expect(revealWhenReady).toHaveBeenCalledWith(M9_IDS.main, {
			entryId: owner?.entryId,
			seq: owner?.seq,
		});
	});
});
