import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { installArrival, SETTLE_MS } from "./arrival";
import type { Dom } from "./dom";

type Listener = (event: unknown) => void;
type Paint = { name: string; startTime: number };

/**
 * 假窗口：jsdom 派不出 `isTrusted` 为真的事件，也没有绘制通知。
 * `paints` 为假时模拟没有绘制通知的浏览器。
 */
function setup(paints = true) {
	const listeners = new Map<string, Listener[]>();
	const on = (type: string, cb: Listener) =>
		listeners.set(type, [...(listeners.get(type) ?? []), cb]);
	const fire = (type: string, event: unknown = {}) => {
		for (const cb of listeners.get(type) ?? []) cb(event);
	};
	let report = (_: Paint) => {};
	class Observer {
		static supportedEntryTypes = ["paint"];
		constructor(cb: (list: { getEntries(): Paint[] }) => void) {
			report = (entry) => cb({ getEntries: () => [entry] });
		}
		observe() {}
		disconnect() {}
	}
	const start = Date.now();
	const frames: (() => void)[] = [];
	const dom = {
		win: {
			setTimeout,
			performance: { now: () => Date.now() - start },
			addEventListener: on,
			PerformanceObserver: paints ? Observer : undefined,
		},
		doc: { readyState: "loading", addEventListener: on },
		frame: (cb: () => void) => frames.push(cb),
		detail: (e: { detail: number }) => e.detail,
		stopImmediatePropagation: (e: { stopped: boolean }) => {
			e.stopped = true;
		},
		preventDefault: () => {},
	} as unknown as Dom;
	const reply = installArrival(dom);
	/** 页面收到了这个事件没有。 */
	const gets = (type: string, { isTrusted = true, detail = 1 } = {}) => {
		const event = { type, isTrusted, detail, stopped: false };
		fire(type, event);
		return !event.stopped;
	};
	return {
		reply,
		gets,
		tap: () => [gets("pointerdown"), gets("pointerup"), gets("click")],
		paint: (name: string, startTime: number) => report({ name, startTime }),
		fire,
		frame: () => {
			for (const cb of frames.splice(0)) cb();
		},
	};
}

const ALL = [true, true, true];
const NONE = [false, false, false];

describe("换掉旧页面时先不收点击", () => {
	beforeEach(() => {
		vi.useFakeTimers();
	});
	afterEach(() => {
		vi.useRealTimers();
	});

	it("答复到之前先挡着；不是换页就立即放开", () => {
		const page = setup();
		expect(page.tap()).toEqual(NONE);
		page.reply(false);
		expect(page.tap()).toEqual(ALL);
	});

	it("从画面露出的时刻起算，通知晚到的部分不另加", () => {
		const page = setup();
		page.reply(true);
		vi.advanceTimersByTime(500);
		// 480 毫秒时露出，20 毫秒后才收到通知
		page.paint("first-contentful-paint", 480);
		vi.advanceTimersByTime(SETTLE_MS - 21);
		expect(page.tap()).toEqual(NONE);
		vi.advanceTimersByTime(1);
		expect(page.tap()).toEqual(ALL);
	});

	it("按着跨过放开时刻的那一下整下不算，下一下照常", () => {
		const page = setup();
		page.reply(true);
		expect(page.gets("pointerdown")).toBe(false);
		page.paint("first-contentful-paint", 0);
		vi.advanceTimersByTime(SETTLE_MS);
		expect([page.gets("pointerup"), page.gets("click")]).toEqual([
			false,
			false,
		]);
		expect(page.tap()).toEqual(ALL);
	});

	it("键盘触发的与页面脚本派发的点击不挡", () => {
		const page = setup();
		page.reply(true);
		expect(page.gets("click", { detail: 0 })).toBe(true);
		expect(page.gets("click", { isTrusted: false })).toBe(true);
	});

	it("只画了底色时，加载完也不放开；一直没有内容才由兜底放开", () => {
		const page = setup();
		page.reply(true);
		page.paint("first-paint", 0);
		page.fire("load");
		vi.advanceTimersByTime(999);
		expect(page.tap()).toEqual(NONE);
		vi.advanceTimersByTime(1);
		expect(page.tap()).toEqual(ALL);
	});

	it("兜底到点时内容刚露出来，仍等满余量", () => {
		const page = setup();
		page.reply(true);
		page.fire("load");
		vi.advanceTimersByTime(980);
		page.paint("first-contentful-paint", 980);
		vi.advanceTimersByTime(SETTLE_MS - 1);
		expect(page.tap()).toEqual(NONE);
		vi.advanceTimersByTime(1);
		expect(page.tap()).toEqual(ALL);
	});

	it("没有绘制通知的浏览器从解析完后的第二帧起算", () => {
		const page = setup(false);
		page.reply(true);
		page.fire("DOMContentLoaded");
		page.frame();
		vi.advanceTimersByTime(1000);
		expect(page.tap()).toEqual(NONE);
		page.frame();
		vi.advanceTimersByTime(SETTLE_MS - 1);
		expect(page.tap()).toEqual(NONE);
		vi.advanceTimersByTime(1);
		expect(page.tap()).toEqual(ALL);
	});
});
