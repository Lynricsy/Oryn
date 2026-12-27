/** 触控板手势：每条都看发给桌面的是什么。 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DROP_MS, HOLD_MS, type PadHost, TouchPad } from "./touchpad";

let log: string[];
let pad: TouchPad;

beforeEach(() => {
	vi.useFakeTimers();
	log = [];
	const host: PadHost = {
		move: (x, y) => log.push(`move ${x},${y}`),
		buttons: (m) => log.push(`btn ${m}`),
		scroll: (x, y) => log.push(`scroll ${x},${y}`),
		zoom: (f, done) => log.push(`zoom ${f.toFixed(1)}${done ? " end" : ""}`),
		held: () => log.push("held"),
	};
	pad = new TouchPad(host);
});
afterEach(() => vi.useRealTimers());

describe("单指", () => {
	it("点一下：抬手就发左键，不等第二下", () => {
		pad.down(1, 50, 50, true);
		pad.move(1, 52, 51);
		pad.up(1);
		expect(log).toEqual(["btn 1", "btn 0"]);
	});

	it("滑动只移指针，不点击", () => {
		pad.down(1, 50, 50, true);
		pad.move(1, 70, 50);
		pad.move(1, 80, 55);
		pad.up(1);
		expect(log).toEqual(["move 20,0", "move 10,5"]);
	});

	it("按住再抬手是右键", () => {
		pad.down(1, 50, 50, true);
		vi.advanceTimersByTime(HOLD_MS);
		pad.up(1);
		expect(log).toEqual(["held", "btn 4", "btn 0"]);
	});

	it("按住再滑是拖动；抬手后很快放回来接着拖，过了时间才松开", () => {
		pad.down(1, 50, 50, true);
		vi.advanceTimersByTime(HOLD_MS);
		pad.move(1, 60, 50);
		pad.up(1);
		vi.advanceTimersByTime(DROP_MS - 1);
		pad.down(2, 10, 50, true);
		pad.move(2, 30, 50);
		pad.up(2);
		expect(log).toEqual(["held", "btn 1", "move 10,0", "move 20,0"]);
		vi.advanceTimersByTime(DROP_MS);
		expect(log.at(-1)).toBe("btn 0");
	});

	it("拖动中被系统打断：马上松开；之后抬手不再点击", () => {
		pad.down(1, 50, 50, true);
		vi.advanceTimersByTime(HOLD_MS);
		pad.move(1, 60, 50);
		pad.cancel();
		pad.up(1);
		vi.runAllTimers();
		expect(log).toEqual(["held", "btn 1", "move 10,0", "btn 0"]);
	});

	it("只看时：滑动看别处，点和长按都不发", () => {
		pad.down(1, 50, 50, false);
		vi.advanceTimersByTime(HOLD_MS);
		pad.up(1);
		expect(log).toEqual([]);
	});
});

describe("双指", () => {
	const both = (live = true) => {
		pad.down(1, 100, 100, live);
		pad.down(2, 200, 100, live);
	};

	it("一起滑是滚动，内容跟着手指走；中途张开也不变成放大", () => {
		both();
		pad.move(1, 100, 60);
		pad.move(2, 200, 60);
		pad.move(2, 300, 60);
		pad.up(1);
		pad.up(2);
		const kinds = new Set(log.map((l) => l.split(" ")[0]));
		expect(kinds).toEqual(new Set(["scroll"]));
		expect(log[0]).toBe("scroll 0,1");
	});

	it("张开是放大；剩下的手指不接着移指针，也不点击", () => {
		both();
		pad.move(2, 250, 100);
		pad.move(2, 300, 100);
		pad.up(2);
		pad.move(1, 160, 100);
		pad.up(1);
		expect(log).toEqual(["zoom 1.5", "zoom 2.0", "zoom 2.0 end"]);
	});

	it("拖着东西时放下第二根手指：先松开", () => {
		pad.down(1, 50, 50, true);
		vi.advanceTimersByTime(HOLD_MS);
		pad.move(1, 60, 50);
		pad.down(2, 200, 50, true);
		expect(log.at(-1)).toBe("btn 0");
	});

	it("只看时一起滑是看别处，不滚桌面", () => {
		both(false);
		pad.move(1, 100, 60);
		pad.move(2, 200, 60);
		expect(log.some((l) => l.startsWith("move"))).toBe(true);
		expect(log.some((l) => l.startsWith("scroll"))).toBe(false);
	});
});
