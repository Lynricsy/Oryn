import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { motionAllowed, reducedMotion } from "../lib/motion";
import { WALLPAPER_IMAGE_KEY } from "../lib/wallpaper";
import {
	applyDisplay,
	applyTheme,
	installTheme,
	parseTheme,
	resolveMode,
	THEME_KEY,
	themeStore,
} from "./theme";

const DEFAULTS = {
	mode: "system",
	accent: "teal",
	wallpaper: "aurora",
	motion: "system",
	transparency: "system",
	textScale: "m",
	convWidth: "standard",
};

describe("parseTheme", () => {
	it.each([
		["null", null],
		["非法 JSON", "{oops"],
		["非对象", "42"],
	])("%s 回落默认", (_, raw) => {
		expect(parseTheme(raw)).toEqual(DEFAULTS);
	});

	it("未知字段逐项回落", () => {
		expect(
			parseTheme(JSON.stringify({ mode: "dark", accent: "neon" })),
		).toEqual({ ...DEFAULTS, mode: "dark" });
		expect(parseTheme(JSON.stringify({ mode: "dim", accent: "fox" }))).toEqual({
			...DEFAULTS,
			accent: "fox",
		});
	});

	it("显示偏好：旧数据缺字段取默认，非法值逐项回落，合法值保留", () => {
		expect(
			parseTheme(
				JSON.stringify({ mode: "dark", accent: "fox", wallpaper: "waves" }),
			),
		).toEqual({
			...DEFAULTS,
			mode: "dark",
			accent: "fox",
			wallpaper: "waves",
		});
		expect(
			parseTheme(
				JSON.stringify({
					motion: "reduce",
					transparency: true,
					textScale: "xl",
					convWidth: "wide",
				}),
			),
		).toEqual({ ...DEFAULTS, motion: "reduce", convWidth: "wide" });
	});

	it("非法 wallpaper 与 tone 回落；合法值保留", () => {
		expect(
			parseTheme(
				JSON.stringify({ mode: "dark", wallpaper: "neon", tone: [2, "x"] }),
			),
		).toEqual({ ...DEFAULTS, mode: "dark" });
		expect(
			parseTheme(JSON.stringify({ wallpaper: "custom", tone: [0.2, 0.9] })),
		).toEqual({ ...DEFAULTS, wallpaper: "custom", tone: [0.2, 0.9] });
	});
});

describe("resolveMode", () => {
	it("system 跟随系统偏好，显式模式不受影响", () => {
		expect(resolveMode("system", true)).toBe("dark");
		expect(resolveMode("system", false)).toBe("light");
		expect(resolveMode("light", true)).toBe("light");
		expect(resolveMode("dark", false)).toBe("dark");
	});
});

describe("applyTheme", () => {
	const root = document.documentElement;
	afterEach(() => {
		delete root.dataset.theme;
		delete root.dataset.accent;
		delete root.dataset.wallpaper;
		root.removeAttribute("style");
		localStorage.clear();
	});

	it("写入 data-theme 与 data-accent；teal 不写 data-accent", () => {
		applyTheme("dark", "cobalt");
		expect({ ...root.dataset }).toEqual({
			theme: "dark",
			accent: "cobalt",
			wallpaper: "aurora",
		});
		applyTheme("light", "teal");
		expect({ ...root.dataset }).toEqual({
			theme: "light",
			wallpaper: "aurora",
		});
	});

	it("写入 data-wallpaper；custom 带上图片与亮度变量，没有图片时退回 aurora", () => {
		applyTheme("light", "teal", "waves");
		expect(root.dataset.wallpaper).toBe("waves");
		applyTheme("light", "teal", "custom", [0.2, 0.7]);
		expect(root.dataset.wallpaper).toBe("aurora");
		expect(root.style.getPropertyValue("--wallpaper-image")).toBe("");
		localStorage.setItem(WALLPAPER_IMAGE_KEY, "data:image/webp;base64,AAAA");
		applyTheme("light", "teal", "custom", [0.2, 0.7]);
		expect(root.dataset.wallpaper).toBe("custom");
		expect(root.style.getPropertyValue("--wallpaper-image")).toContain(
			"data:image/webp;base64,AAAA",
		);
		expect(root.style.getPropertyValue("--wp-lo")).toBe("0.2");
		expect(root.style.getPropertyValue("--wp-hi")).toBe("0.7");
		applyTheme("light", "teal", "grain");
		expect(root.style.getPropertyValue("--wallpaper-image")).toBe("");
	});
});

describe("applyDisplay", () => {
	const root = document.documentElement;
	const prefs = {
		motion: "system",
		transparency: "system",
		textScale: "m",
		convWidth: "standard",
	} as const;
	afterEach(() => {
		vi.unstubAllGlobals();
		delete root.dataset.motion;
		delete root.dataset.transparency;
		root.removeAttribute("style");
	});
	/** 系统只开了 `on` 里的减少项。 */
	const system = (...on: string[]) =>
		vi.stubGlobal("matchMedia", (q: string) => ({
			matches: on.some((f) => q === `(prefers-reduced-${f}: reduce)`),
		}));

	it("跟随系统时按媒体查询各自解析；显式选择压过系统，JS 判定同步", () => {
		system("motion");
		applyDisplay(prefs);
		expect(root.dataset).toMatchObject({
			motion: "reduce",
			transparency: "full",
		});
		expect(motionAllowed()).toBe(false);
		applyDisplay({ ...prefs, motion: "full", transparency: "reduce" });
		expect(root.dataset).toMatchObject({
			motion: "full",
			transparency: "reduce",
		});
		expect(motionAllowed()).toBe(true);
		system();
		applyDisplay({ ...prefs, motion: "reduce" });
		expect(reducedMotion()).toBe(true);
	});

	it("文字大小与对话宽度写成根元素变量，回到默认档时删掉", () => {
		const read = () => [
			root.style.getPropertyValue("--text-scale"),
			root.style.getPropertyValue("--conv-max-w"),
		];
		applyDisplay({ ...prefs, textScale: "l", convWidth: "full" });
		expect(read()).toEqual(["1.125", "none"]);
		applyDisplay({ ...prefs, textScale: "s", convWidth: "wide" });
		expect(read()).toEqual(["0.9", "64rem"]);
		applyDisplay(prefs);
		expect(read()).toEqual(["", ""]);
	});
});

describe("themeStore", () => {
	beforeEach(() => {
		localStorage.clear();
		themeStore.setState({
			mode: "system",
			accent: "teal",
			wallpaper: "aurora",
			tone: undefined,
		});
	});

	it("别的标签页刚改过、本页还没收到通知：只改自己那一项，不把它写回去", () => {
		// 另一个标签页改了字号、宽度与动效
		const other = {
			...DEFAULTS,
			textScale: "l",
			convWidth: "wide",
			motion: "reduce",
		};
		localStorage.setItem(THEME_KEY, JSON.stringify(other));
		themeStore.getState().setAccent("fox");
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual({
			...other,
			accent: "fox",
		});
		expect(themeStore.getState()).toMatchObject({ textScale: "l" });
		themeStore
			.getState()
			.setDisplay({ textScale: "m", convWidth: "standard", motion: "system" });
	});

	it("别的标签页改了外观：本页收到 storage 事件就应用", () => {
		installTheme();
		const root = document.documentElement;
		const stored = JSON.stringify({
			...DEFAULTS,
			accent: "cobalt",
			textScale: "l",
			motion: "reduce",
		});
		localStorage.setItem(THEME_KEY, stored);
		window.dispatchEvent(
			new StorageEvent("storage", { key: THEME_KEY, newValue: stored }),
		);
		expect(root.dataset.accent).toBe("cobalt");
		expect(root.dataset.motion).toBe("reduce");
		expect(root.style.getPropertyValue("--text-scale")).toBe("1.125");
		// 整个清空：回到默认
		localStorage.clear();
		window.dispatchEvent(new StorageEvent("storage", { key: null }));
		expect(root.dataset.accent).toBeUndefined();
		expect(root.style.getPropertyValue("--text-scale")).toBe("");
	});

	it("存不下来时本页的选择不丢：接着改别的项不会退回旧值", () => {
		const set = vi
			.spyOn(Storage.prototype, "setItem")
			.mockImplementation(() => {
				throw new DOMException("full", "QuotaExceededError");
			});
		themeStore.getState().setAccent("fox");
		themeStore.getState().setMode("dark");
		set.mockRestore();
		expect(themeStore.getState()).toMatchObject({
			accent: "fox",
			mode: "dark",
		});
		themeStore.getState().setAccent("teal");
		themeStore.getState().setMode("system");
	});

	it("cycleMode 三步回到原值并持久化", () => {
		const seen: string[] = [];
		for (let i = 0; i < 3; i++) {
			themeStore.getState().cycleMode();
			seen.push(themeStore.getState().mode);
		}
		expect(seen).toEqual(["light", "dark", "system"]);
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual(
			DEFAULTS,
		);
	});

	it("setAccent 持久化当前模式与主题色", () => {
		themeStore.getState().setMode("dark");
		themeStore.getState().setAccent("fox");
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual({
			...DEFAULTS,
			mode: "dark",
			accent: "fox",
		});
	});

	it("setDisplay 只改给出的项，与主题存在同一个 JSON", () => {
		themeStore.getState().setAccent("fox");
		themeStore.getState().setDisplay({ textScale: "l" });
		themeStore.getState().setDisplay({ motion: "reduce" });
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual({
			...DEFAULTS,
			accent: "fox",
			textScale: "l",
			motion: "reduce",
		});
		themeStore.getState().setDisplay({ textScale: "m", motion: "system" });
	});

	it("壁纸与 mode、accent 存在同一个 JSON；没有图片时不能选 custom", () => {
		themeStore.getState().setWallpaper("grain");
		themeStore.getState().setWallpaper("custom");
		expect(themeStore.getState().wallpaper).toBe("grain");
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual({
			...DEFAULTS,
			wallpaper: "grain",
		});
	});

	it("自定义图片：存入后切到 custom，移除后回到 aurora 并删掉图片", () => {
		themeStore
			.getState()
			.setCustomWallpaper("data:image/webp;base64,BBBB", [0.3, 0.6]);
		expect(themeStore.getState()).toMatchObject({
			wallpaper: "custom",
			tone: [0.3, 0.6],
		});
		expect(localStorage.getItem(WALLPAPER_IMAGE_KEY)).toBe(
			"data:image/webp;base64,BBBB",
		);
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual({
			...DEFAULTS,
			wallpaper: "custom",
			tone: [0.3, 0.6],
		});
		themeStore.getState().removeCustomWallpaper();
		expect(themeStore.getState().wallpaper).toBe("aurora");
		expect(localStorage.getItem(WALLPAPER_IMAGE_KEY)).toBeNull();
		expect(JSON.parse(localStorage.getItem(THEME_KEY) ?? "null")).toEqual(
			DEFAULTS,
		);
	});
});
