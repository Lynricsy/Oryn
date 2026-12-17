/**
 * clock：CSS 动画暂停标记与共享时钟跟随宿主的前台判断（桌面壳窗口最小化时标签页仍可能报告可见）。
 */
import { renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { fakeForeground } from "../test/foreground";
import { installVisibilityTracking, useSharedClock } from "./clock";

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

it("宿主报告后台：挂上 data-page-hidden、共享时钟停走；回前台撤掉标记并立即对齐时间", () => {
	vi.useFakeTimers();
	const setForeground = fakeForeground();
	installVisibilityTracking();
	const { result } = renderHook(() => useSharedClock(1_000));
	const root = document.documentElement;
	expect(root.dataset.pageHidden).toBeUndefined();

	setForeground(false);
	expect(root.dataset.pageHidden).toBe("");
	const frozen = result.current;
	vi.advanceTimersByTime(5_000);
	expect(result.current).toBe(frozen);
	expect(vi.getTimerCount()).toBe(0);

	setForeground(true);
	expect(root.dataset.pageHidden).toBeUndefined();
	expect(result.current).toBe(Date.now());
	expect(vi.getTimerCount()).toBe(1);
});
