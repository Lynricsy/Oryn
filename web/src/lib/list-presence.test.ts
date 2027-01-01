import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LEAVE_MS, useListPresence } from "./list-presence";

/** 眼前这一帧的时刻；页面卡住时它不走，计时器照走 */
let frame = 1000;
let hidden = false;

beforeEach(() => {
	frame = 1000;
	hidden = false;
	vi.useFakeTimers();
	Object.defineProperty(document, "timeline", {
		configurable: true,
		value: {
			get currentTime() {
				return frame;
			},
		},
	});
	vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
});

afterEach(() => {
	cleanup();
	Reflect.deleteProperty(document, "timeline");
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

it("页面卡住：到点了画面还停在收起途中，那一行先留着；画完收起的最后一帧才拿掉", () => {
	const shown = leave();
	frame += LEAVE_MS / 2;
	wait(1000);
	expect(shown()).toEqual(["a", "b"]);
	frame += LEAVE_MS;
	wait(50);
	expect(shown()).toEqual(["b"]);
});

it("页面卡在收起刚画出来的那一两帧：动画真走起来才起算，收完才拿掉", () => {
	const shown = leave();
	frame += LEAVE_MS;
	wait(20);
	frame += LEAVE_MS;
	wait(20);
	frame += LEAVE_MS * 0.7;
	wait(LEAVE_MS + 100);
	expect(shown()).toEqual(["a", "b"]);
	frame += LEAVE_MS * 0.3;
	wait(50);
	expect(shown()).toEqual(["b"]);
});

it("页面在后台：没有帧可等，到点就拿掉", () => {
	hidden = true;
	const shown = leave();
	wait(LEAVE_MS);
	expect(shown()).toEqual(["a", "b"]);
	wait(200);
	expect(shown()).toEqual(["b"]);
});

it("在后台开始收、回到前台才到点：到点就拿掉", () => {
	hidden = true;
	const shown = leave();
	hidden = false;
	wait(LEAVE_MS + 100);
	expect(shown()).toEqual(["b"]);
});

it("画面一直不往前走：再等一秒也拿掉，不会一直留着", () => {
	const shown = leave();
	wait(1000);
	expect(shown()).toEqual(["a", "b"]);
	wait(400);
	expect(shown()).toEqual(["b"]);
	expect(vi.getTimerCount()).toBe(0);
});

it("等那一帧的时候卸载：不再等", () => {
	leave();
	wait(LEAVE_MS + 100);
	expect(vi.getTimerCount()).toBe(1);
	cleanup();
	expect(vi.getTimerCount()).toBe(0);
});
