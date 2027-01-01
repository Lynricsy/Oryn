/** 走表的地方都从事情真正开始的时刻算起：晚打开、断线重连、换设备、本机时钟不准，读数都一样。 */
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import "../../i18n";
import type { WsThreadSnapshot } from "../../api/client";
import { noteServerDate, resetServerClock } from "../../lib/server-clock";
import type { ExtensionUiRequest } from "../../omp/types";
import { sendAskAnswer } from "../../state/ask-send";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { applySnapshot } from "../../state/thread-reducer";
import { UiRequestCard } from "../thread/UiRequestCard";
import { TranscriptContext, type TranscriptContextValue } from "./context";
import { ToolCard } from "./MessageView";

vi.mock("../../state/ask-send", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	sendAskAnswer: vi.fn(),
}));

const T = "T-elapsed";
const NOW = 1_800_000_000_000;
const MIN = 60_000;

const ctx = {
	threadId: T,
	toolResults: new Map(),
	liveTools: {},
	subagents: {},
	openSubagent: () => {},
	forkFrom: () => {},
	rewindTo: () => {},
	labelEntry: () => {},
} as unknown as TranscriptContextValue;

const start = (orynAt?: number) => ({
	type: "tool_execution_start",
	toolCallId: "c1",
	toolName: "bash",
	args: { command: "sleep 600" },
	...(orynAt === undefined ? {} : { orynAt }),
});

/** 打开页面 / 重连：服务端快照重放在途帧。 */
function open(...live: object[]) {
	act(() => {
		const store = getThreadStore(T);
		store.setState(
			applySnapshot(store.getState(), {
				type: "thread.snapshot",
				threadId: T,
				agent: {
					status: "ready",
					pendingUi: [],
					displayUi: [],
					subagents: [],
					live,
				},
				lastSeq: 0,
				transcriptRev: 1,
			} as unknown as WsThreadSnapshot),
		);
	});
}

function show() {
	const view = render(
		<TranscriptContext.Provider value={ctx}>
			<ToolCard toolCallId="c1" name="bash" args={{ command: "sleep 600" }} />
		</TranscriptContext.Provider>,
	);
	return {
		...view,
		time: () => view.container.querySelector(".sp-clock")?.textContent,
	};
}

beforeEach(() => {
	vi.useFakeTimers({ now: NOW });
});
afterEach(() => {
	cleanup();
	resetThreadStores();
	resetServerClock();
	vi.mocked(sendAskAnswer).mockClear();
	vi.useRealTimers();
});

describe("运行中的工具卡", () => {
	it("开始 5 分钟后才打开：从 5:00 走起；重连、切走再回来不归零", () => {
		open(start(NOW - 5 * MIN));
		const first = show();
		expect(first.time()).toBe("5 分钟");
		act(() => void vi.advanceTimersByTime(10_000));
		expect(first.time()).toBe("5 分 10 秒");
		open(start(NOW - 5 * MIN));
		expect(first.time()).toBe("5 分 10 秒");
		first.unmount();
		resetThreadStores();
		act(() => void vi.advanceTimersByTime(20_000));
		open(start(NOW - 5 * MIN));
		expect(show().time()).toBe("5 分 30 秒");
	});

	it.each([
		["快", 3 * MIN],
		["慢", -3 * MIN],
	])("这台设备的时钟%s 3 分钟，读数与别的设备一致", (_name, skew) => {
		noteServerDate(new Date(NOW - skew).toUTCString(), NOW, NOW);
		open(start(NOW - skew - 5 * MIN));
		// `Date` 头只精确到秒，允许差 1 秒
		expect(["4 分 59 秒", "5 分钟", "5 分 1 秒"]).toContain(show().time());
	});

	it("服务端时刻比本机略晚：从 1 秒起，不出负数", () => {
		open(start(NOW + 400));
		expect(show().time()).toBe("1 秒");
	});

	it("不知道何时开始：照样显示运行中，用对话里那次调用的时刻；说不准就不显示时长", () => {
		const call = (id: string) => ({ type: "toolCall", id, name: "bash" });
		const entry = (ids: string[]) => ({
			seq: 1,
			file: "s.jsonl",
			entryId: "e1",
			type: "message",
			ts: NOW - 2 * MIN,
			payload: {
				type: "message",
				message: { role: "assistant", content: ids.map(call) },
			},
		});
		open(start());
		const card = show();
		expect(getThreadStore(T).getState().liveToolOrder).toEqual(["c1"]);
		expect(card.time()).toBeUndefined();
		act(() =>
			getThreadStore(T).setState({ entries: [entry(["c1"])] } as never),
		);
		expect(card.time()).toBe("2 分钟");
		act(() =>
			getThreadStore(T).setState({ entries: [entry(["c0", "c1"])] } as never),
		);
		expect(card.time()).toBeUndefined();
	});
});

describe("提问的倒计时", () => {
	const ask = (orynAt?: number) =>
		({
			type: "extension_ui_request",
			id: "q1",
			method: "confirm",
			title: "继续吗",
			message: "",
			timeout: 5 * MIN,
			...(orynAt === undefined ? {} : { orynAt }),
		}) as ExtensionUiRequest;
	const card = (req: ExtensionUiRequest) =>
		render(<UiRequestCard threadId={T} req={req} queued={0} />);

	it("从提问的时刻倒数，切走再回来不重新计；到点才代答", () => {
		const first = card(ask(NOW - 3 * MIN));
		expect(screen.getByText(/120/)).toBeVisible();
		first.unmount();
		vi.advanceTimersByTime(MIN);
		card(ask(NOW - 3 * MIN));
		expect(screen.getByText(/60/)).toBeVisible();
		act(() => void vi.advanceTimersByTime(59_000));
		expect(sendAskAnswer).not.toHaveBeenCalled();
		act(() => void vi.advanceTimersByTime(1_500));
		expect(sendAskAnswer).toHaveBeenCalledTimes(1);
	});

	it.each([
		["不知道什么时候问的", undefined],
		["打开时已经过点", NOW - 6 * MIN],
	])("%s：不倒数、不代答，由 agent 自己收回", (_name, at) => {
		card(ask(at));
		act(() => void vi.advanceTimersByTime(10 * MIN));
		expect(sendAskAnswer).not.toHaveBeenCalled();
		expect(screen.queryByText(/\d+ ?(s|秒)/)).toBeNull();
	});
});
