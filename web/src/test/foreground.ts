/**
 * 测试里模拟宿主的前后台：标签页保持可见，只由宿主报告窗口进入后台（桌面壳把窗口最小化 / 藏到托盘）。
 * 在 `vi.spyOn` 上实现，`vi.restoreAllMocks()` 即可还原。
 */
import { act } from "@testing-library/react";
import { vi } from "vitest";
import { host } from "../lib/host";

export function fakeForeground(initial = true): (foreground: boolean) => void {
	let foreground = initial;
	const listeners = new Set<() => void>();
	vi.spyOn(host, "isForeground").mockImplementation(() => foreground);
	vi.spyOn(host, "onForegroundChange").mockImplementation((cb) => {
		listeners.add(cb);
		return () => {
			listeners.delete(cb);
		};
	});
	return (next) =>
		act(() => {
			foreground = next;
			for (const cb of [...listeners]) cb();
		});
}
