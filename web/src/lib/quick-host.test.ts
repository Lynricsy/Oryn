/** 快速提问小窗的桥：只在带 `quick` 的桌面壳里存在、命令参数形状、壳推来的唤起事件。 */
import { describe, expect, it, vi } from "vitest";
import { HOST_EVENT } from "./host";
import { createQuickHost } from "./quick-host";

function fakeWindow(meta: Record<string, unknown> | undefined) {
	const target = new EventTarget();
	const invoke = vi.fn(async () => undefined);
	const win = Object.assign(target, {
		__ORYN_HOST__: meta,
		__TAURI__: { core: { invoke } },
	}) as unknown as Window;
	return { win, invoke, target };
}

describe("createQuickHost", () => {
	it("主窗口（没有 __ORYN_HOST__.quick）与浏览器里为 null", () => {
		expect(
			createQuickHost(fakeWindow({ kind: "tauri", bridge: 19 }).win),
		).toBeNull();
		expect(createQuickHost(fakeWindow(undefined).win)).toBeNull();
		expect(
			createQuickHost(
				fakeWindow({ kind: "tauri", quick: { material: "frosted" } }).win,
			),
		).toBeNull();
	});

	it("命令一律经 host_quick，参数是带 kind 的 action", () => {
		const { win, invoke } = fakeWindow({
			kind: "tauri",
			bridge: 19,
			quick: { material: "acrylic", radius: 35, inset: 24 },
		});
		const q = createQuickHost(win);
		expect(q?.surface).toEqual({ material: "acrylic", radius: 35, inset: 24 });
		q?.layout("bar", 64);
		q?.openMain("/t/x", true);
		expect(invoke).toHaveBeenNthCalledWith(1, "host_quick", {
			action: { kind: "layout", mode: "bar", height: 64 },
		});
		expect(invoke).toHaveBeenNthCalledWith(2, "host_quick", {
			action: { kind: "openMain", path: "/t/x", hide: true },
		});
	});

	it("按当前减少动效偏好决定聊天窗是否渐进展开", () => {
		const { win, invoke } = fakeWindow({
			kind: "tauri",
			quick: { material: "vibrancy", radius: 35 },
		});
		let reduce = false;
		Object.assign(win, {
			matchMedia: (query: string) => ({
				matches: reduce && query === "(prefers-reduced-motion: reduce)",
			}),
		});
		const q = createQuickHost(win);
		q?.layout("chat", 0);
		reduce = true;
		q?.layout("chat", 0);
		expect(invoke.mock.calls).toEqual([
			[
				"host_quick",
				{ action: { kind: "layout", mode: "chat", height: 0, animate: true } },
			],
			["host_quick", { action: { kind: "layout", mode: "chat", height: 0 } }],
		]);
	});

	it("show / hide 事件分别触发回调，带出空闲重置分钟数；别的事件不触发", () => {
		const { win, target } = fakeWindow({
			kind: "tauri",
			quick: { material: "solid", radius: 18 },
		});
		const q = createQuickHost(win);
		const shown = vi.fn();
		const hidden = vi.fn();
		q?.onShow(shown);
		const off = q?.onHide(hidden);
		const fire = (detail: unknown) =>
			target.dispatchEvent(new CustomEvent(HOST_EVENT, { detail }));
		fire({ type: "quick", event: "show", resetMinutes: 10 });
		fire({ type: "tray", event: "show" });
		fire({ type: "quick", event: "hide" });
		off?.();
		fire({ type: "quick", event: "hide" });
		expect(shown).toHaveBeenCalledTimes(1);
		expect(shown).toHaveBeenCalledWith({ resetMinutes: 10 });
		expect(hidden).toHaveBeenCalledTimes(1);
	});
});
