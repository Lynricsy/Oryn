/**
 * usePageAway：按宿主的前台判断计时，标签页仍可见但桌面壳报告窗口已最小化时同样会断开桌面连接。
 */
import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { fakeForeground } from "../../test/foreground";
import { AWAY_MS, usePageAway } from "./page-away";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

it("宿主报告窗口进入后台：满 AWAY_MS 后为真，重复的后台事件不重置计时，回前台立即为假", () => {
	vi.useFakeTimers();
	const setForeground = fakeForeground();
	const { result } = renderHook(() => usePageAway(AWAY_MS));
	expect(result.current).toBe(false);

	setForeground(false);
	act(() => vi.advanceTimersByTime(AWAY_MS - 1));
	expect(result.current).toBe(false);
	setForeground(false);
	act(() => vi.advanceTimersByTime(1));
	expect(result.current).toBe(true);

	setForeground(true);
	expect(result.current).toBe(false);
});
