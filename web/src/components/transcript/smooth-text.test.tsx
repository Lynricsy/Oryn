/** 平滑显现的循环：只要还落后就一直走，追平才停；停着时不空转。 */
import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import * as clock from "../../lib/clock";
import * as motion from "../../lib/motion";
import { useSmoothText } from "./smooth-text";

let queue = new Map<number, FrameRequestCallback>();
let now = 0;
let seq = 0;

/** 跑一帧：执行此刻排着的回调，返回执行了几个。 */
function frame(ms = 16): number {
	now += ms;
	const due = [...queue.values()];
	queue = new Map();
	for (const cb of due) cb(now);
	return due.length;
}

beforeEach(() => {
	queue = new Map();
	now = 0;
	vi.spyOn(performance, "now").mockImplementation(() => now);
	vi.spyOn(motion, "motionAllowed").mockReturnValue(true);
	vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
		queue.set(++seq, cb);
		return seq;
	});
	vi.stubGlobal("cancelAnimationFrame", (id: number) => queue.delete(id));
});
afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

const mount = () =>
	renderHook(({ text }) => useSmoothText(text, true), {
		initialProps: { text: "甲" },
	});

/** 显示到追平为止，返回用了几帧。 */
function settle(view: ReturnType<typeof mount>, text: string): number {
	for (let n = 0; n < 200; n++) {
		if (view.result.current === text) return n;
		act(() => void frame());
	}
	return Number.POSITIVE_INFINITY;
}

it.each([false, true])(
	"追平的那一帧与新到的文字合在同一次渲染里：接着显示到追平，之后停下（后台：%s）",
	(hidden) => {
		vi.spyOn(clock, "isPageHidden").mockReturnValue(hidden);
		const view = mount();
		view.rerender({ text: "甲乙" });
		// 连着几次都赶在一起
		let text = "甲乙";
		for (const more of ["丙丁", "戊", "己庚辛"]) {
			text += more;
			act(() => {
				frame();
				view.rerender({ text });
			});
		}
		expect(settle(view, text)).toBeLessThan(200);
		expect(queue.size).toBe(0);
	},
);

it("提交迟迟没有渲染（页面吃力）：不提前停，也只有一条循环", () => {
	const view = mount();
	view.rerender({ text: "甲乙" });
	act(() => {
		for (let i = 0; i < 5; i++) expect(frame()).toBe(1);
		view.rerender({ text: "甲乙丙丁" });
	});
	expect(settle(view, "甲乙丙丁")).toBeLessThan(200);
	expect(queue.size).toBe(0);
});
