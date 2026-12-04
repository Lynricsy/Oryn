import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SETTLE_MS, type SettleItem, useSettled } from "./settle";

let scope = 0;

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(1_000_000);
	scope += 1;
});

afterEach(() => {
	vi.useRealTimers();
});

function render(items: SettleItem[]) {
	return renderHook((props: SettleItem[]) => useSettled(`t${scope}`, props), {
		initialProps: items,
	});
}

describe("useSettled", () => {
	it("第一次看到就已结束、没有结束时刻的条目直接收起", () => {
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

	it("自带结束时刻的条目按结束时刻计时", () => {
		const { result } = render([
			{ key: "old", active: false, endedAt: Date.now() - SETTLE_MS },
			{ key: "new", active: false, endedAt: Date.now() - 1_000 },
		]);
		expect(result.current.has("old")).toBe(true);
		expect(result.current.has("new")).toBe(false);
		act(() => vi.advanceTimersByTime(SETTLE_MS - 1_000));
		expect(result.current.has("new")).toBe(true);
	});

	it("复用的 key 重新运行后再结束，重新计时", () => {
		const { result, rerender } = render([{ key: "a", active: false }]);
		expect(result.current.has("a")).toBe(true);
		rerender([{ key: "a", active: true }]);
		rerender([{ key: "a", active: false }]);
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
