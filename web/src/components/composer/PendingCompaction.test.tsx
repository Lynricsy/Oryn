/**
 * 发送前压缩的标记：Core 报告有一次待执行的压缩时出现，可从详情卡或在输入框最前面按退格取消；
 * Core 不推送它的变化，所以缓存变冷、orb 恢复、开始写草稿时要重取。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { OmpCommand, SessionState } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";

const TID = "T-cold";
const PENDING = {
	method: "spotlight",
	methods: ["spotlight", "shake"],
	reason: "expired",
	targetTokens: 64_000,
	contextTokens: 236_000,
	thresholdTokens: 200_000,
} as const;
type Pending = SessionState["pendingColdCompaction"];

const sent: string[] = [];
/** Core 当前的判定：get_state 照它应答，取消命令把它清掉 */
let core: Pending = null;
let cache: Record<string, unknown> | undefined;

function stateWith(pending: Pending): SessionState {
	return {
		contextUsage: { tokens: 236_000, contextWindow: 400_000, percent: 59 },
		pendingColdCompaction: pending,
		isSettled: true,
		isStreaming: false,
	} as unknown as SessionState;
}

function mount(variant?: "mainline") {
	const client = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={TID} {...(variant ? { variant } : {})} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const mark = () => screen.queryByTestId("pending-compaction");
const box = () =>
	screen.getByRole("textbox", { name: "消息" }) as HTMLTextAreaElement;
const count = (type: string) => sent.filter((t) => t === type).length;
const advance = (ms: number) =>
	act(async () => {
		await vi.advanceTimersByTimeAsync(ms);
	});

beforeEach(() => {
	vi.useFakeTimers();
	sent.length = 0;
	core = PENDING;
	cache = undefined;
	resetThreadStores();
	resetComposerDrafts();
	getThreadStore(TID).setState({
		agentStatus: "ready",
		state: stateWith(PENDING),
	});
	vi.spyOn(realtime, "cmd").mockImplementation((async (
		_tid: string,
		frame: OmpCommand,
	) => {
		sent.push(frame.type);
		if (frame.type === "get_state") return stateWith(core);
		if (frame.type === "get_session_stats") return { promptCache: cache };
		if (frame.type === "cancel_pending_cold_compaction") {
			core = null;
			return { cancelled: true };
		}
		return {};
	}) as never);
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
	resetThreadStores();
});

describe("发送前压缩的标记", () => {
	it("写明方法与目标；详情卡里取消后标记消失", async () => {
		mount();
		expect(mark()).toHaveTextContent("Spotlight<64k");
		fireEvent.click(mark() as HTMLElement);
		expect(screen.getByText("236k → <64k")).toBeInTheDocument();
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: "这次不压缩" }));
		});
		expect(count("cancel_pending_cold_compaction")).toBe(1);
		expect(mark()).toBeNull();
	});

	it("光标在最前按退格取消，草稿不变；光标在别处、有选区或连发时不取消", async () => {
		mount();
		fireEvent.change(box(), { target: { value: "继续" } });
		box().setSelectionRange(2, 2);
		fireEvent.keyDown(box(), { key: "Backspace" });
		box().setSelectionRange(0, 2);
		fireEvent.keyDown(box(), { key: "Backspace" });
		box().setSelectionRange(0, 0);
		fireEvent.keyDown(box(), { key: "Backspace", repeat: true });
		expect(count("cancel_pending_cold_compaction")).toBe(0);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Backspace" });
		});
		expect(count("cancel_pending_cold_compaction")).toBe(1);
		expect(box().value).toBe("继续");
		expect(mark()).toBeNull();
	});

	it("回合开始即撤下；回合进行中只显示换模型引起的压缩", () => {
		mount();
		const store = getThreadStore(TID);
		act(() =>
			store
				.getState()
				.apply([{ type: "frame", frame: { type: "agent_start" } as never }]),
		);
		expect(mark()).toBeNull();
		const running = (reason: "expired" | "model-switch") =>
			act(() => store.setState({ state: stateWith({ ...PENDING, reason }) }));
		running("expired");
		expect(mark()).toBeNull();
		running("model-switch");
		expect(mark()).not.toBeNull();
	});

	it("开始写草稿时重取，标记随 Core 的判定出现；继续打字不再重取", async () => {
		getThreadStore(TID).setState({ state: stateWith(null) });
		mount();
		await advance(1_000);
		expect(count("get_state")).toBe(0);
		fireEvent.change(box(), { target: { value: "你" } });
		await advance(300);
		expect(mark()).not.toBeNull();
		fireEvent.change(box(), { target: { value: "你好" } });
		await advance(300);
		expect(count("get_state")).toBe(1);
	});

	it("提示缓存已冷时不用打字就重取", async () => {
		getThreadStore(TID).setState({ state: stateWith(null) });
		cache = {
			state: "cold",
			reason: { kind: "expired", at: Date.now() },
			inferred: false,
			tier: "short",
			touchedAt: Date.now() - 600_000,
			ttlMs: 300_000,
			cachedTokens: 0,
			nextTokens: 236_000,
		};
		mount();
		await advance(1_000);
		expect(count("get_state")).toBe(1);
		expect(mark()).not.toBeNull();
	});

	it("预告 Shake 时稍后再问一次，Spotlight 权限确认后换成 Spotlight", async () => {
		getThreadStore(TID).setState({
			state: stateWith({ ...PENDING, method: "shake", methods: ["shake"] }),
		});
		mount();
		expect(mark()).toHaveTextContent("Shake");
		await advance(5_100);
		expect(mark()).toHaveTextContent("Spotlight");
		await advance(20_000);
		expect(count("get_state")).toBe(1);
	});

	it("旧 Core 没有这个字段时不显示，退格不发命令", () => {
		getThreadStore(TID).setState({
			state: stateWith(undefined),
		});
		mount();
		fireEvent.keyDown(box(), { key: "Backspace" });
		expect(mark()).toBeNull();
		expect(count("cancel_pending_cold_compaction")).toBe(0);
	});
});
