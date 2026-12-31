/**
 * 子 agent 行的实时读数（T41）：从收到 Core 的帧，到信息面板与 task 卡片画出当前工具、时长与上下文占用条。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import i18n from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { modelCatalogQuery } from "../../api/model-catalog-queries";
import { noteServerDate, resetServerClock } from "../../lib/server-clock";
import { makeOrb } from "../../mock/fixtures";
import { realtime } from "../../realtime/socket";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import {
	applyFrame,
	applySnapshot,
	type OmpFrame,
} from "../../state/thread-reducer";
import { InfoPanel } from "../thread/InfoPanel";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { ToolCard } from "./MessageView";

const TID = "T-0193a1b2-0000-7000-8000-000000000041";
const NOW = Date.parse("2026-12-22T08:00:00Z");
const CALL = "call-1";

type Json = Record<string, unknown>;

const progress = (id: string, p: Json = {}, payload: Json = {}): OmpFrame => ({
	type: "subagent_progress",
	payload: {
		index: 0,
		agent: "scout",
		parentToolCallId: CALL,
		...payload,
		progress: { id, index: 0, agent: "scout", status: "running", ...p },
	},
});

const lifecycle = (id: string, status: string): OmpFrame => ({
	type: "subagent_lifecycle",
	payload: { id, index: 0, agent: "scout", status, parentToolCallId: CALL },
});

function deliver(...frames: OmpFrame[]) {
	const store = getThreadStore(TID).getState();
	act(() =>
		store.patchLocal({
			subagents: frames.reduce(applyFrame, store).subagents,
		}),
	);
}

const tick = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const elapsed = () =>
	screen.queryAllByTestId("subagent-elapsed").map((e) => e.textContent);

let snapshots: Json[] = [];

function mount(node = <InfoPanel threadId={TID} />) {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	client.setQueryData(modelCatalogQuery().queryKey, {
		models: [
			{ kind: "chat", provider: "p", id: "known", contextWindow: 200_000 },
		],
	} as never);
	return render(
		<QueryClientProvider client={client}>{node}</QueryClientProvider>,
	);
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	resetThreadStores();
	resetServerClock();
	snapshots = [];
	vi.useFakeTimers({ now: NOW });
	vi.stubGlobal(
		"fetch",
		vi.fn(async () => Response.json({ code: "not_found" }, { status: 404 })),
	);
	vi.spyOn(realtime, "cmd").mockImplementation(
		async (_id, frame) =>
			(frame.type === "get_subagents" ? { subagents: snapshots } : {}) as never,
	);
});

afterEach(() => {
	resetServerClock();
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("信息面板的子 agent 行", () => {
	it("时长以 Core 给的 durationMs 为准，每秒走动；后来的帧早到晚到几百毫秒时读数不回跳", async () => {
		mount();
		deliver(progress("A", { durationMs: 65_000 }));
		expect(elapsed()).toEqual(["1:05"]);
		await tick(3000);
		expect(elapsed()).toEqual(["1:08"]);
		deliver(progress("A", { durationMs: 67_400 }));
		expect(elapsed()).toEqual(["1:08"]);
	});

	it("本机时钟中途被改（倒退一小时）：不出现负数，下一帧即更正", async () => {
		mount();
		deliver(progress("A", { durationMs: 65_000 }));
		vi.setSystemTime(NOW - 3_600_000);
		await tick(1000);
		expect(elapsed()).toEqual(["1:05"]);
		deliver(progress("A", { durationMs: 66_000 }));
		await tick(1000);
		expect(elapsed()).toEqual(["1:07"]);
	});

	it("没有时长（旧数据）：运行中不显示时长，不从 0 开始数", async () => {
		mount();
		deliver(progress("A", { currentTool: "read" }));
		await tick(5000);
		expect(elapsed()).toEqual([]);
		expect(screen.getByTestId("subagent-now")).toHaveTextContent("read");
	});

	it.each([
		["completed", "已完成"],
		["failed", "失败"],
		["aborted", "已中止"],
	])(
		"%s：停在最终用时，状态照常，不再显示工具与占用条",
		async (status, label) => {
			mount();
			deliver(
				progress("A", {
					durationMs: 60_000,
					currentTool: "bash",
					contextTokens: 50,
					contextWindow: 100,
				}),
			);
			await tick(5000);
			deliver(
				progress("A", { status, durationMs: 65_200, currentTool: "bash" }),
				lifecycle("A", status),
			);
			expect(elapsed()).toEqual([]);
			const final = screen.getByTestId("subagent-duration").textContent;
			expect(final).toBe("1m 5s");
			await tick(10_000);
			expect(screen.getByTestId("subagent-duration").textContent).toBe(final);
			expect(screen.getByTitle(label)).toBeInTheDocument();
			expect(screen.queryByTestId("subagent-now")).toBeNull();
			expect(screen.queryByTestId("subagent-context")).toBeNull();
		},
	);

	it("占用条用 contextTokens ÷ 模型目录里的窗口，不用累计的 tokens 或进度自带的窗口；目录里没有这个模型时不画", () => {
		mount();
		const usage = {
			durationMs: 1000,
			tokens: 900_000,
			contextTokens: 50_000,
		};
		deliver(
			// 进度没带窗口、目录有；实际所用模型带思考级别后缀
			progress("A", { ...usage, resolvedModel: "p/known:high" }),
			// 进度带了窗口、目录没有
			progress("B", {
				...usage,
				resolvedModel: "p/unknown",
				contextWindow: 100_000,
			}),
			// 两边都有但不同：以目录为准
			progress("C", {
				...usage,
				resolvedModel: "p/known",
				contextWindow: 100_000,
			}),
			progress("D", usage),
		);
		expect(elapsed()).toHaveLength(4);
		const rows = within(screen.getByTestId("info-subagents"))
			.getAllByRole("listitem")
			.map((li) => within(li).getByRole("button"));
		const used = rows.map((row) => {
			fireEvent.click(row);
			const value = screen
				.queryByTestId("subagent-context")
				?.querySelector('[role="meter"]')
				?.getAttribute("aria-valuenow");
			fireEvent.click(screen.getByRole("button", { name: "返回" }));
			return value;
		});
		expect(used).toEqual(["25", undefined, "25", undefined]);
	});

	it("实时帧的压缩位置随占用条一起更新；关闭自动压缩后不沿用旧位置", () => {
		mount();
		const usage = { contextTokens: 50_000, resolvedModel: "p/known" };
		deliver(
			progress("A", usage, {
				compactionBoundaries: { thresholdPercent: 87, speculationPercent: 73 },
			}),
		);
		fireEvent.click(
			within(
				within(screen.getByTestId("info-subagents")).getByRole("listitem"),
			).getByRole("button"),
		);
		const context = screen.getByTestId("subagent-context");
		const meter = within(context).getByRole("meter");
		expect(meter).toHaveAccessibleName(/25%/);
		expect(meter).toHaveAccessibleName(/87%/);
		expect(meter).toHaveAccessibleName(/73%/);
		expect(context).toHaveAttribute("title", meter.getAttribute("aria-label"));
		deliver(progress("A", usage, { compactionBoundaries: null }));
		const updated = within(screen.getByTestId("subagent-context")).getByRole(
			"meter",
		);
		expect(updated).toHaveAccessibleName(/25%/);
		expect(updated).not.toHaveAccessibleName(/87%|73%/);
	});

	it("工具与意图：都有、只有工具、换工具的间隙用最近的意图、都没有时不占行", () => {
		mount();
		const now = () => screen.queryByTestId("subagent-now")?.textContent;
		deliver(
			progress("A", {
				currentTool: "bash",
				currentToolIntent: "跑\n测试",
				lastIntent: "跑测试",
			}),
		);
		expect(now()).toBe("跑 测试");
		deliver(
			progress("A", {
				currentTool: "read",
				currentToolArgs: "a.ts",
				lastIntent: "跑测试",
			}),
		);
		expect(now()).toBe("read");
		deliver(progress("A", { lastIntent: "跑测试" }));
		expect(now()).toBe("跑测试");
		deliver(progress("A"));
		expect(now()).toBeUndefined();
	});

	it("多行共用一个每秒定时器；页面隐藏时停走，回来立即是正确的值；时长不进播报区", async () => {
		const setVisible = (state: DocumentVisibilityState) =>
			act(() => {
				vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
				document.dispatchEvent(new Event("visibilitychange"));
			});
		const start = vi.spyOn(globalThis, "setInterval");
		const everySecond = () =>
			start.mock.calls.filter(([, ms]) => ms === 1000).length;
		mount();
		deliver(
			...["A", "B", "C"].map((id) => progress(id, { durationMs: 10_000 })),
		);
		expect(elapsed()).toEqual(["10s", "10s", "10s"]);
		expect(everySecond()).toBe(1);
		await tick(2000);
		expect(elapsed()).toEqual(["12s", "12s", "12s"]);

		setVisible("hidden");
		await tick(30_000);
		expect(elapsed()).toEqual(["12s", "12s", "12s"]);
		setVisible("visible");
		expect(elapsed()).toEqual(["42s", "42s", "42s"]);
		expect(everySecond()).toBe(2);
		for (const e of screen.getAllByTestId("subagent-elapsed")) {
			expect(e).toHaveAttribute("role", "timer");
			expect(e.closest('[aria-live="polite"],[role="log"]')).toBeNull();
		}
	});
});

/** 刷新页面（或重连）：控制面重放各子 agent 最后一帧，帧停在 10 分钟前。 */
function replay(...subagents: OmpFrame[]) {
	const store = getThreadStore(TID).getState();
	act(() =>
		store.patchLocal(
			applySnapshot(store, {
				type: "thread.snapshot",
				threadId: TID,
				thread: { id: TID },
				orb: makeOrb("orb-1", [TID], "ready"),
				agent: { status: "ready", pendingUi: [], subagents, live: [] },
				lastSeq: 0,
				transcriptRev: 0,
				fullReplay: false,
			} as never),
		),
	);
}

describe("重放的帧不带时刻", () => {
	const FRAME = progress("A", { durationMs: 60_000 });
	const SKEW = 25 * 60_000;

	it("刷新后按 Core 快照推算，本机时钟快 25 分钟也对", async () => {
		// 服务端此刻是 NOW - SKEW；最后一帧在它之前 10 分钟
		noteServerDate(new Date(NOW - SKEW).toUTCString(), NOW - 500, NOW + 500);
		snapshots = [
			{
				id: "A",
				agent: "scout",
				status: "running",
				lastUpdate: NOW - SKEW - 600_000,
				progress: { status: "running", durationMs: 60_000 },
			},
		];
		replay(FRAME);
		mount();
		await tick(0);
		const [text] = elapsed();
		expect(["10:59", "11:00"]).toContain(text);
	});

	it("还不知道与服务端差多少时不显示，不拿没校正的时刻凑数", async () => {
		snapshots = [
			{
				id: "A",
				agent: "scout",
				status: "running",
				lastUpdate: NOW - 600_000,
				progress: { status: "running", durationMs: 60_000 },
			},
		];
		replay(FRAME);
		mount();
		await tick(0);
		expect(elapsed()).toEqual([]);
	});

	it("重连：同一次运行沿用原来的起跑时刻，不从重放时刻重数，也不重复累加", async () => {
		mount();
		deliver(progress("A", { durationMs: 60_000 }));
		await tick(600_000);
		replay(progress("A", { durationMs: 630_000 }));
		await tick(0);
		expect(elapsed()).toEqual(["11:00"]);
	});
});

describe("task 卡片", () => {
	const row = { index: 0, id: "A", agent: "scout", status: "running" };

	function card(p: Json, toolCallId = CALL) {
		const ctx: TranscriptContextValue = {
			threadId: TID,
			toolResults: new Map([
				[
					toolCallId,
					{
						role: "toolResult",
						toolCallId,
						content: [],
						details: {
							results: [],
							// 后台任务的卡片帧：运行中 durationMs 一直是 0
							progress: [{ ...row, durationMs: 0, ...p }],
							async: { state: "running", jobId: "A", type: "task" },
						},
					},
				],
			]),
			openSubagent: () => undefined,
			forkFrom: () => undefined,
			rewindTo: () => undefined,
			labelEntry: () => undefined,
		};
		return mount(
			<TranscriptContext.Provider value={ctx}>
				<ToolCard
					toolCallId={toolCallId}
					name="task"
					args={{ tasks: [{ name: "A", agent: "scout", task: "a" }] }}
				/>
			</TranscriptContext.Provider>,
		);
	}
	const open = (c: HTMLElement) =>
		act(() => c.querySelector<HTMLElement>(".tv-head")?.click());

	it("后台子 agent 的行：时长取线程里的实时状态，另有工具与占用条", async () => {
		deliver(progress("A", { durationMs: 30_000 }));
		const { container } = card({
			currentTool: "bash",
			contextTokens: 180_000,
			resolvedModel: "p/known",
			compactionBoundaries: { thresholdPercent: 95, speculationPercent: null },
		});
		open(container);
		await tick(0);
		expect(elapsed()).toEqual(["30s"]);
		await tick(2000);
		expect(elapsed()).toEqual(["32s"]);
		expect(container.querySelector(".tv-subagent-now")).toHaveTextContent(
			/^bash$/,
		);
		expect(screen.getByTestId("subagent-context")).toHaveAttribute(
			"title",
			expect.stringContaining("90%"),
		);
		expect(screen.getByRole("meter")).toHaveAccessibleName(/95%/);
	});

	it("卡片从同次调用的实时帧取得压缩位置，不串用另一次调用或另一个模型", () => {
		const usage = { contextTokens: 20_000, resolvedModel: "p/known" };
		const bounds = {
			compactionBoundaries: { thresholdPercent: 85, speculationPercent: null },
		};
		deliver(progress("A", usage, bounds));
		const { container } = card(usage);
		open(container);
		expect(screen.getByRole("meter")).toHaveAccessibleName(/85%/);
		deliver(progress("A", { ...usage, resolvedModel: "p/other" }, bounds));
		expect(screen.getByRole("meter")).not.toHaveAccessibleName(/85%/);
		deliver(progress("A", usage, { ...bounds, parentToolCallId: "call-2" }));
		expect(screen.getByRole("meter")).not.toHaveAccessibleName(/85%/);
	});

	it("后来的调用复用了同一个 id：旧卡片不跟着计时", async () => {
		deliver(progress("A", { durationMs: 30_000 }));
		const { container } = card({}, "call-0");
		open(container);
		await tick(0);
		expect(container.querySelector('[data-agent-id="A"]')).not.toBeNull();
		expect(elapsed()).toEqual([]);
	});
});
