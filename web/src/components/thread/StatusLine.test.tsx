import { act, fireEvent, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { realtime } from "../../realtime/socket";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { queryWrapper } from "../../test/query";
import { StatusLine, useStatusView } from "./StatusLine";

const T = "T-status";
const NOW = 1_800_000_000_000;
const onLatest = vi.fn();
const onUnfold = vi.fn();

function Page({ atBottom = true, cardsFolded = false }) {
	const bodyRef = useRef<HTMLDivElement>(null);
	const view = useStatusView(T, { atBottom, cardsFolded, desktopShown: false });
	return (
		<div ref={bodyRef}>
			{view.shown && (
				<StatusLine
					threadId={T}
					view={view}
					bodyRef={bodyRef}
					folded={false}
					onLatest={onLatest}
					onUnfold={onUnfold}
				/>
			)}
		</div>
	);
}
const line = () => document.querySelector<HTMLElement>("[data-status-line]");
const set = (patch: object) =>
	act(() => getThreadStore(T).setState(patch as never));
const thread = (state: string, activity?: string) => ({
	id: T,
	state,
	stateChangedAt: NOW - 134_000,
	activity,
});
const message = (seq: number, role: string, rest: object, ts: number) => ({
	seq,
	entryId: `e${seq}`,
	parentId: seq > 1 ? `e${seq - 1}` : undefined,
	type: "message",
	file: "main.jsonl",
	ts,
	payload: {
		message: { role, content: [{ type: "text", text: "嗯" }], ...rest },
	},
});
const agent = (id: string, status: string, updatedAt = NOW) => ({
	key: id,
	index: 0,
	id,
	agent: "task",
	status,
	updatedAt,
});
const working = (activity = "对照三处的重试间隔") =>
	set({
		running: true,
		agentStatus: "ready",
		snapshotReceived: true,
		thread: thread("working", activity),
	});
const finish = (stopReason: string) =>
	set({
		running: false,
		thread: thread("idle"),
		leafEntryId: "e2",
		entries: [
			message(1, "user", {}, NOW - 134_000),
			message(2, "assistant", { stopReason }, NOW),
		],
	});
const mount = (props = {}) =>
	render(<Page {...props} />, { wrapper: queryWrapper() });

beforeEach(() => {
	vi.useFakeTimers({ now: NOW });
	resetThreadStores();
	onLatest.mockClear();
	onUnfold.mockClear();
});
afterEach(() => vi.useRealTimers());

it("空闲时不出现；工作时写用时和正在做的事，点它回到最新", () => {
	mount();
	expect(line()).toBeNull();
	working();
	expect(line()).toHaveTextContent("2:14对照三处的重试间隔");
	fireEvent.click(screen.getByText("对照三处的重试间隔"));
	expect(onLatest).toHaveBeenCalledOnce();
});

it("正在做的事变得太快：每句至少停 1.5 秒，一闪而过的跳过", () => {
	mount();
	working("第一步");
	act(() => vi.advanceTimersByTime(300));
	working("一闪而过");
	act(() => vi.advanceTimersByTime(300));
	working("第三步");
	expect(line()).toHaveTextContent("第一步");
	act(() => vi.advanceTimersByTime(1500));
	expect(line()).toHaveTextContent("第三步");
	expect(line()).not.toHaveTextContent("一闪而过");
});

it("模型半天没动静：写等了多久；从开始就在等时只写一遍时间", () => {
	mount();
	working("跑测试");
	set({
		leafEntryId: "e1",
		entries: [message(1, "user", {}, NOW - 134_000)],
	});
	expect(line()).toHaveTextContent(/^运行中2:14等模型回复$/);
	set({
		leafEntryId: "e2",
		entries: [
			message(1, "user", {}, NOW - 134_000),
			message(2, "toolResult", {}, NOW - 40_000),
		],
	});
	expect(line()).toHaveTextContent(/^运行中2:14等模型回复 40s$/);
});

it("正常做完留 4.5 秒；人翻在上面时等回到底部才计时", () => {
	const { rerender } = mount({ atBottom: false });
	working();
	finish("stop");
	expect(line()).toHaveTextContent("已完成，用时 2:14");
	act(() => vi.advanceTimersByTime(60_000));
	expect(line()).toHaveTextContent("已完成");
	rerender(<Page atBottom />);
	act(() => vi.advanceTimersByTime(4600));
	expect(line()).toBeNull();
});

it.each(["aborted", "error"])("%s 结束的不写「已完成」", (stopReason) => {
	mount();
	working();
	finish(stopReason);
	expect(line()).toBeNull();
});

it("子 agent：在跑的给个数，失败的标出来排最前，看过就收起；上一轮的失败不算", () => {
	mount();
	working();
	set({
		turn: { current: { id: "t2", text: "" }, since: NOW - 1000, prior: null },
		subagents: {
			old: agent("Old", "failed", NOW - 5000),
			a: agent("Alpha", "running"),
			b: agent("Beta", "failed"),
		},
	});
	const chip = () => screen.queryByTestId("status-agents");
	expect(chip()).toHaveTextContent("1 个失败，1 个在跑");
	fireEvent.click(chip() as HTMLElement);
	expect(screen.getAllByRole("listitem").map((x) => x.textContent)).toEqual([
		expect.stringContaining("Beta"),
		expect.stringContaining("Alpha"),
	]);
	fireEvent.click(chip() as HTMLElement);
	expect(chip()).toHaveTextContent("1 个子 agent");
});

it("答完之后后台还在跑：说清楚两件事，不写已完成", () => {
	mount();
	working();
	set({ subagents: { a: agent("Alpha", "running") } });
	finish("stop");
	expect(line()).toHaveTextContent("已答完后台 1 个在跑");
});

it("等着回答：卡片在时不占地方，收起后写在等什么，点它放回卡片", () => {
	const { rerender } = mount();
	set({
		agentStatus: "ready",
		running: true,
		thread: thread("awaiting_input"),
		pendingUi: [
			{
				type: "extension_ui_request",
				id: "q",
				method: "ask",
				questions: [{ id: "q1", question: "重试间隔用哪个？", options: [] }],
			},
		],
	});
	expect(line()).toBeNull();
	rerender(<Page cardsFolded />);
	expect(line()).toHaveTextContent("重试间隔用哪个？");
	fireEvent.click(screen.getByRole("button", { name: "去回答" }));
	expect(onUnfold).toHaveBeenCalled();
});

it("重试中：倒数到下一次，「不等了」停掉重试", () => {
	const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
	mount();
	working();
	set({
		retry: { attempt: 2, maxAttempts: 5, delayMs: 12_000, errorMessage: "529" },
	});
	expect(line()).toHaveTextContent("请求失败，12 秒后第 2 次重试");
	act(() => vi.advanceTimersByTime(5000));
	expect(line()).toHaveTextContent("7 秒后");
	fireEvent.click(screen.getByRole("button", { name: "不等了" }));
	expect(cmd).toHaveBeenCalledWith(T, { type: "abort_retry" });
	cmd.mockRestore();
});
