import { render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
	applyMessageUpdate,
	applyMessageUpdateBatch,
	type JsonRecord,
	type LiveMessage,
	startLiveMessage,
} from "../../state/message-builder";
import {
	readThinkingDuration,
	recordThinkingDuration,
	resetThinkingDurationCache,
	thinkingDurationKey,
} from "../../state/thinking-duration";
import { buildTranscript } from "../../state/transcript";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { MessageView } from "./MessageView";

const ctx = (threadId: string): TranscriptContextValue => ({
	threadId,
	toolResults: new Map(),
	liveTools: {},
	subagents: {},
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
});

const frame = (ev: JsonRecord, orynAt?: number): JsonRecord => ({
	type: "message_update",
	...(orynAt === undefined ? {} : { orynAt }),
	messageId: "m1",
	message: { role: "assistant" },
	assistantMessageEvent: ev,
});

const start = (at?: number) =>
	frame(
		{
			type: "thinking_start",
			contentIndex: 0,
			block: { type: "thinking", thinking: "" },
		},
		at,
	);
const DELTA = frame({ type: "thinking_delta", contentIndex: 0, delta: "想" });
const end = (at?: number) =>
	frame({ type: "thinking_end", contentIndex: 0, content: "想" }, at);

function begin(): LiveMessage {
	return startLiveMessage(
		{
			type: "message_start",
			messageId: "m1",
			message: { role: "assistant", content: [], timestamp: 5000 },
		},
		"live-0",
	);
}

/** 在途消息经 buildTranscript 成行（与线程页同一路径）后渲染。 */
function liveView(live: LiveMessage) {
	const row = buildTranscript({
		entries: [],
		leafEntryId: undefined,
		liveMessage: live,
		liveTools: {},
		liveToolOrder: [],
		notices: [],
	}).items.at(-1);
	if (row?.kind !== "message") throw new Error("缺少在途消息行");
	return (
		<TranscriptContext.Provider value={ctx("T-think")}>
			<MessageView
				message={row.message}
				live={row.live}
				endedBlocks={row.endedBlocks}
				thinkingClock={row.thinkingClock}
			/>
		</TranscriptContext.Provider>
	);
}

/** 入库后的同一条消息：没有本机计时。`model` 不同即另一条消息。 */
function committedView(model?: string) {
	return (
		<TranscriptContext.Provider value={ctx("T-think")}>
			<MessageView
				message={{
					role: "assistant",
					timestamp: 5000,
					...(model ? { model } : {}),
					content: [{ type: "thinking", thinking: "想" }],
				}}
				live={false}
			/>
		</TranscriptContext.Provider>
	);
}

const head = () => screen.getByRole("button", { name: /思考/ });

beforeEach(() => {
	localStorage.clear();
	resetThinkingDurationCache();
});
afterEach(() => vi.restoreAllMocks());

describe("思考了 N 秒", () => {
	it("流式看到起止两端就显示时长；在途行没来得及渲染就入库也能按同一键读回；别的模型的消息不串", () => {
		let live = applyMessageUpdate(begin(), start(10_000));
		live = applyMessageUpdate(live, DELTA);
		live = applyMessageUpdate(live, end(17_200));
		// 思考结束与入库在同一批帧里：在途行从没渲染过，入库的条目照样有时长
		const { rerender, unmount } = render(committedView());
		expect(head().textContent).toContain("思考了 7 秒");

		rerender(liveView(live));
		expect(head().textContent).toContain("思考了 7 秒");
		unmount();

		render(committedView("other-model"));
		expect(head().textContent).not.toMatch(/思考了|思考中/);
	});

	it("批量应用帧时同样计时；满一分钟写分秒", () => {
		const live = applyMessageUpdateBatch(begin(), [
			start(1_000),
			DELTA,
			end(66_000),
		]);
		expect(live.thinkingClock?.[0]).toEqual({ start: 1_000, end: 66_000 });
		render(liveView(live));
		expect(head().textContent).toContain("思考了 1 分 5 秒");
	});

	it("中途加入（没看到 thinking_start）时不推算，退回「思考」", () => {
		const live = applyMessageUpdate(
			applyMessageUpdate(begin(), DELTA),
			end(9_000),
		);
		expect(live.thinkingClock).toBeUndefined();
		render(liveView(live));
		expect(head().textContent).not.toMatch(/思考了|思考中/);
	});

	it("帧上没有时刻（Oryn 重启期间补来的）时不拿收到的时刻顶替", () => {
		const live = applyMessageUpdateBatch(begin(), [start(), DELTA, end()]);
		render(liveView(live));
		expect(head().textContent).not.toMatch(/思考了|思考中/);
	});

	it("agent 记在块上的时长优先：换一台设备打开也有", () => {
		const message = {
			role: "assistant",
			timestamp: 5000,
			content: [{ type: "thinking", thinking: "想", duration: 7_995 }],
		};
		recordThinkingDuration(thinkingDurationKey(message, 0) ?? "", 1_000);
		render(
			<TranscriptContext.Provider value={ctx("T-think")}>
				<MessageView message={message} live={false} />
			</TranscriptContext.Provider>,
		);
		expect(head().textContent).toContain("思考了 8 秒");
	});

	it("记录持久化到 localStorage，超过上限淘汰最早的", () => {
		for (let i = 0; i <= 2000; i++) recordThinkingDuration(`k${i}`, i);
		resetThinkingDurationCache();
		expect(readThinkingDuration("k0")).toBeUndefined();
		expect(readThinkingDuration("k1")).toBe(1);
		expect(readThinkingDuration("k2000")).toBe(2000);
	});
});
