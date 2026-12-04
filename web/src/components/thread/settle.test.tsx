import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetThreadStores } from "../../state/stores";
import { SETTLE_MS, type SettleItem, useSettled } from "./settle";

const T = "t-settle";

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(1_000_000);
	resetThreadStores();
});

afterEach(() => {
	vi.useRealTimers();
});

function render(items: SettleItem[]) {
	return renderHook(
		(props: SettleItem[]) => useSettled(T, "subagents", props),
		{ initialProps: items },
	);
}

describe("useSettled", () => {
	it("第一次看到就已结束、没有时刻的条目直接收起", () => {
		const { result } = render([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(true);
	});

	it("看着结束的条目静置满 SETTLE_MS 后才收起", () => {
		const { result, rerender } = render([{ key: "a", active: true }]);
		expect(result.current.has("a")).toBe(false);
		rerender([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(false);
		act(() => vi.advanceTimersByTime(SETTLE_MS - 1));
		expect(result.current.has("a")).toBe(false);
		act(() => vi.advanceTimersByTime(1));
		expect(result.current.has("a")).toBe(true);
	});

	it("没有客户端开着时结束的：再打开按数据时刻算，久的直接收起，刚结束的列到满 SETTLE_MS", () => {
		const { result } = render([
			{ key: "old", active: false, endedAt: Date.now() - SETTLE_MS },
			{ key: "new", active: false, endedAt: Date.now() - 1_000 },
		]);
		expect(result.current.has("old")).toBe(true);
		expect(result.current.has("new")).toBe(false);
		act(() => vi.advanceTimersByTime(SETTLE_MS - 1_000));
		expect(result.current.has("new")).toBe(true);
	});

	it("复活：重新运行时立刻列出，再结束后重新计时", () => {
		const { result, rerender } = render([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(true);
		rerender([{ key: "a", active: true }]);
		expect(result.current.has("a")).toBe(false);
		rerender([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(false);
	});

	it("面板没挂载时复活又结束：数据时刻更新了就重新列出", () => {
		const first = render([
			{ key: "a", active: false, endedAt: Date.now() - SETTLE_MS },
		]);
		expect(first.result.current.has("a")).toBe(true);
		first.unmount();
		act(() => vi.advanceTimersByTime(10_000));
		const { result } = render([
			{ key: "a", active: false, endedAt: Date.now() - 1_000 },
		]);
		expect(result.current.has("a")).toBe(false);
	});

	it("面板重挂载后接着算，已收起的不重新冒出来", () => {
		const first = render([{ key: "a", active: true }]);
		first.rerender([{ key: "a", active: false }]);
		act(() => vi.advanceTimersByTime(SETTLE_MS));
		first.unmount();
		const { result } = render([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(true);
	});
});
