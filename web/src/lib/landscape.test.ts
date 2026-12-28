/** 请系统横屏：App 里走壳，不碰网页全屏；旧壳和别的浏览器没有按钮、什么都不做。 */
import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const shell = vi.hoisted(() => ({
	host: { kind: "tauri", mobile: { setOrientation: null } } as {
		kind: string;
		platform?: string;
		mobile: { setOrientation: ((to: string | null) => void) | null } | null;
	},
}));
const sink = vi.hoisted(() => ({
	available: true,
	engaged: false,
	rest: "open" as string | null,
}));
vi.mock("./host", () => shell);
vi.mock("./native-sink", () => ({
	nativeSink: {
		available: () => sink.available,
		engaged: () => sink.engaged,
	},
	sinkRest: () => sink.rest,
}));

import {
	canTurn,
	turnBack,
	turnBackThen,
	turnTo,
	useLandscape,
} from "./landscape";

afterEach(() => {
	vi.restoreAllMocks();
	vi.useRealTimers();
	Reflect.deleteProperty(screen, "orientation");
});

describe("横屏", () => {
	it("App：横过来、竖回去、还给系统都交给壳", async () => {
		const set = vi.fn();
		shell.host = { kind: "tauri", mobile: { setOrientation: set } };
		expect(canTurn()).toBe(true);
		expect(await turnTo("landscape")).toBe(true);
		await turnTo("portrait");
		turnBack();
		expect(set.mock.calls).toEqual([["landscape"], ["portrait"], [null]]);
	});

	it("收回：转回竖屏、手机侧栏回到关闭位之后才撤下画面；一直转不回来也不会卡住", () => {
		vi.useFakeTimers({
			toFake: ["setTimeout", "clearTimeout", "performance"],
		});
		let type = "landscape-primary";
		Object.defineProperty(screen, "orientation", {
			configurable: true,
			get: () => ({ type }),
		});
		const set = vi.fn();
		shell.host = { kind: "tauri", mobile: { setOrientation: set } };
		const done = vi.fn();
		turnBackThen(done);
		expect(set).toHaveBeenCalledWith(null);
		vi.advanceTimersByTime(300);
		expect(done).not.toHaveBeenCalled();
		type = "portrait-primary";
		vi.advanceTimersByTime(300);
		// 侧栏还露着
		expect(done).not.toHaveBeenCalled();
		sink.engaged = true;
		sink.rest = "closed";
		vi.advanceTimersByTime(50);
		expect(done).toHaveBeenCalledTimes(1);

		// 手机还横着拿：系统不转，等一小会就撤
		type = "landscape-primary";
		const held = vi.fn();
		turnBackThen(held);
		vi.advanceTimersByTime(600);
		expect(held).toHaveBeenCalledTimes(1);

		// 本来就竖着：马上撤
		type = "portrait-primary";
		const now = vi.fn();
		turnBackThen(now);
		expect(now).toHaveBeenCalledTimes(1);
	});

	it("iPhone：系统转过来了、screen.orientation 还停在竖屏时，按视口算横屏", () => {
		Object.defineProperty(screen, "orientation", {
			configurable: true,
			value: { type: "portrait-primary" },
		});
		shell.host = { kind: "tauri", platform: "ios", mobile: null };
		vi.stubGlobal("innerWidth", 402);
		vi.stubGlobal("innerHeight", 874);
		const { result } = renderHook(useLandscape);
		expect(result.current).toBe(false);
		vi.stubGlobal("innerWidth", 874);
		vi.stubGlobal("innerHeight", 402);
		act(() => {
			window.dispatchEvent(new Event("resize"));
		});
		expect(result.current).toBe(true);
		vi.unstubAllGlobals();
	});

	it("旧壳、桌面 App、iPhone 浏览器：没有横屏按钮，点放大也不报错", async () => {
		for (const host of [
			{ kind: "tauri", mobile: { setOrientation: null } },
			{ kind: "tauri", mobile: null },
			{ kind: "web", mobile: null },
		]) {
			shell.host = host;
			expect(canTurn()).toBe(false);
			expect(await turnTo("landscape")).toBe(false);
			turnBack();
		}
	});
});
