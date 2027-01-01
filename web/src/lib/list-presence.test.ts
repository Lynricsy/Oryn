import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LEAVE_MS, useListPresence } from "./list-presence";

/** 收起的动画还在走；页面卡住时它晚走，计时器照走 */
let folding = true;
let hidden = false;

beforeEach(() => {
	folding = true;
	hidden = false;
	vi.useFakeTimers();
	Object.defineProperty(document, "getAnimations", {
		configurable: true,
		value: () => [
			{ id: "", animationName: "spin", playState: "running" },
			{
				id: "",
				animationName: "inbox-leave",
				playState: folding ? "running" : "finished",
			},
		],
	});
	vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
});

afterEach(() => {
	cleanup();
	Reflect.deleteProperty(document, "getAnimations");
	vi.useRealTimers();
	vi.restoreAllMocks();
});

const byId = (a: { id: string }, b: { id: string }) => a.id.localeCompare(b.id);
const keyOf = (i: { id: string }) => i.id;
const [a, b] = [{ id: "a" }, { id: "b" }];

function leave() {
	const view = renderHook(({ items }) => useListPresence(items, keyOf, byId), {
		initialProps: { items: [a, b] },
	});
	view.rerender({ items: [b] });
	return () => view.result.current.live.map(keyOf);
}
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms));

it("页面卡住，到点了还没收完：那一行先留着，收完才拿掉", () => {
	const shown = leave();
	wait(1000);
	expect(shown()).toEqual(["a", "b"]);
	folding = false;
	wait(50);
	expect(shown()).toEqual(["b"]);
});

it("按时收完：到点就拿掉，别的动画不算", () => {
	const shown = leave();
	wait(LEAVE_MS);
	expect(shown()).toEqual(["a", "b"]);
	folding = false;
	wait(100);
	expect(shown()).toEqual(["b"]);
});

it("页面在后台：没有帧可等，到点就拿掉", () => {
	hidden = true;
	const shown = leave();
	wait(LEAVE_MS + 100);
	expect(shown()).toEqual(["b"]);
});

it("一直收不完：再等一秒也拿掉，不会一直留着", () => {
	const shown = leave();
	wait(1000);
	expect(shown()).toEqual(["a", "b"]);
	wait(400);
	expect(shown()).toEqual(["b"]);
	expect(vi.getTimerCount()).toBe(0);
});

it("等它收完的时候卸载：不再等", () => {
	leave();
	wait(LEAVE_MS + 100);
	expect(vi.getTimerCount()).toBe(1);
	cleanup();
	expect(vi.getTimerCount()).toBe(0);
});

it("浏览器问不了动画：到点就拿掉", () => {
	Reflect.deleteProperty(document, "getAnimations");
	const shown = leave();
	wait(LEAVE_MS + 100);
	expect(shown()).toEqual(["b"]);
});
