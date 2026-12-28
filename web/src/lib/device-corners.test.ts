/** 屏幕圆角同心：视口角半径、贴边公式、CSS 变量注入与移动壳下的安装。 */
import { describe, expect, it, vi } from "vitest";
import {
	applyDeviceCorners,
	applyDeviceGeometry,
	applyFloatCorners,
	concentricRadius,
	installDeviceCorners,
	viewportCornerRadii,
} from "./device-corners";
import type { DeviceGeometry, Host, MobileHost, MobileInfo } from "./host";
import { parseGeometry } from "./host";

const R40 = { tl: 40, tr: 40, bl: 40, br: 40 };
const NO_INSETS = { top: 0, right: 0, bottom: 0, left: 0 };

describe("viewportCornerRadii", () => {
	it("屏幕半径减去相邻两边 inset 的较大者，不小于 0", () => {
		expect(
			viewportCornerRadii({
				cornerRadii: R40,
				insets: { top: 24, right: 0, bottom: 16, left: 30 },
			}),
		).toEqual({ tl: 10, tr: 16, bl: 10, br: 24 });
		// 软键盘弹出：底边 inset 远大于圆角 → 下两角为 0
		expect(
			viewportCornerRadii({
				cornerRadii: R40,
				insets: { top: 0, right: 0, bottom: 300, left: 0 },
			}),
		).toEqual({ tl: 40, tr: 40, bl: 0, br: 0 });
		expect(
			viewportCornerRadii({
				cornerRadii: { tl: 0, tr: 0, bl: 0, br: 0 },
				insets: NO_INSETS,
			}),
		).toEqual({ tl: 0, tr: 0, bl: 0, br: 0 });
	});
});

describe("concentricRadius", () => {
	it("max(令牌, 视口角半径 − 间距)：设备为 0 时就是令牌", () => {
		expect(concentricRadius(36, 0, 8)).toBe(36);
		expect(concentricRadius(36, 40, 8)).toBe(36);
		expect(concentricRadius(32, 56, 12)).toBe(44);
		expect(concentricRadius(0, 40, 0)).toBe(40);
	});
});

describe("applyDeviceCorners / installDeviceCorners", () => {
	const vars = (el: HTMLElement) =>
		["tl", "tr", "bl", "br"].map((k) =>
			el.style.getPropertyValue(`--device-r-${k}`),
		);

	it("浮着的弹窗：iPhone 按连续曲线换算，左右各算各的，没圆角的一侧去掉变量", () => {
		const el = document.createElement("div");
		const read = () =>
			["r-l", "shape-l", "r-r", "shape-r"].map((k) =>
				el.style.getPropertyValue(`--sheet-${k}`),
			);
		applyFloatCorners(el, { bl: 62, br: 62 }, "continuous", true);
		expect(read()).toEqual([
			"68px",
			"superellipse(1.41)",
			"68px",
			"superellipse(1.41)",
		]);
		// iPhone Duo 合上：靠铰链的一侧几乎是直角
		applyFloatCorners(el, { bl: 8, br: 59 }, "continuous", true);
		expect(read()).toEqual(["", "", "64.3px", "superellipse(1.41)"]);
		// WebView 不认 corner-shape：圆弧代替
		applyFloatCorners(el, { bl: 47, br: 47 }, "continuous", false);
		expect(read()).toEqual(["39.4px", "round", "39.4px", "round"]);
		// 圆弧不再乘全站的降级系数；同一个弹窗里缺省圆角的一侧自己乘上
		expect(el.style.getPropertyValue("--sheet-sq")).toBe("1");
		applyFloatCorners(el, { bl: 8, br: 59 }, "continuous", false);
		expect(read()).toEqual([
			"calc(var(--r-xl) * 0.6979)",
			"round",
			"51.5px",
			"round",
		]);
		applyFloatCorners(el, { bl: 0, br: 0 }, "continuous", false);
		expect(read()).toEqual(["", "", "", ""]);
		expect(el.style.getPropertyValue("--sheet-sq")).toBe("");
		// Android 圆弧屏是同心圆
		applyFloatCorners(el, { bl: 40, br: 40 }, "round");
		expect(read()).toEqual(["32px", "round", "32px", "round"]);
	});

	it("写入四个 CSS 变量（整数 px）", () => {
		const el = document.createElement("div");
		applyDeviceCorners(el, {
			cornerRadii: { tl: 40.4, tr: 40, bl: 40, br: 40 },
			insets: { top: 0, right: 0, bottom: 16, left: 0 },
		});
		expect(vars(el)).toEqual(["40px", "40px", "24px", "24px"]);
	});

	function fakeHost(info: Partial<MobileInfo> | null) {
		let cb: ((g: DeviceGeometry) => void) | null = null;
		const h = {
			mobile: info
				? ({
						info: vi.fn(async () => info as MobileInfo),
					} as unknown as MobileHost)
				: null,
			onInsets: (f: (g: DeviceGeometry) => void) => {
				cb = f;
				return () => {
					cb = null;
				};
			},
		} as unknown as Host;
		return { h, emit: (g: DeviceGeometry) => cb?.(g) };
	}

	it("非移动宿主不做任何事", () => {
		const el = document.createElement("div");
		const { h } = fakeHost(null);
		installDeviceCorners(h, el)();
		expect(vars(el)).toEqual(["", "", "", ""]);
	});

	it("先用 MobileInfo 的几何，之后跟随 insets 事件；取消后不再更新", async () => {
		const el = document.createElement("div");
		const { h, emit } = fakeHost({
			cornerRadii: R40,
			insets: { top: 24, right: 0, bottom: 0, left: 0 },
		});
		const off = installDeviceCorners(h, el);
		await vi.waitFor(() =>
			expect(vars(el)).toEqual(["16px", "16px", "40px", "40px"]),
		);
		emit({ cornerRadii: R40, insets: NO_INSETS });
		expect(vars(el)).toEqual(["40px", "40px", "40px", "40px"]);
		off();
		emit({ cornerRadii: R40, insets: { ...NO_INSETS, top: 40 } });
		expect(vars(el)).toEqual(["40px", "40px", "40px", "40px"]);
	});

	it("事件先于初值到达时不被旧初值覆盖", async () => {
		const el = document.createElement("div");
		let resolve: (i: MobileInfo) => void = () => {};
		const { h, emit } = fakeHost({});
		(h.mobile as unknown as { info: () => Promise<MobileInfo> }).info = () =>
			new Promise((r) => {
				resolve = r;
			});
		installDeviceCorners(h, el);
		emit({ cornerRadii: R40, insets: NO_INSETS });
		resolve({
			cornerRadii: R40,
			insets: { ...NO_INSETS, top: 40 },
		} as MobileInfo);
		await Promise.resolve();
		await Promise.resolve();
		expect(vars(el)).toEqual(["40px", "40px", "40px", "40px"]);
	});

	it("写入移动壳上报的 safeArea 到 --host-safe-*，并在键盘弹出后归零 bottom", () => {
		const el = document.createElement("div");
		const readSafe = () =>
			["top", "right", "bottom", "left"].map((k) =>
				el.style.getPropertyValue(`--host-safe-${k}`),
			);
		applyDeviceGeometry(el, {
			cornerRadii: R40,
			insets: NO_INSETS,
			safeArea: { top: 32, right: 0, bottom: 24, left: 12 },
		});
		expect(readSafe()).toEqual(["32px", "0px", "24px", "12px"]);
		applyDeviceGeometry(el, {
			cornerRadii: R40,
			insets: { ...NO_INSETS, bottom: 280 },
			safeArea: { top: 32, right: 0, bottom: 0, left: 12 },
		});
		expect(readSafe()).toEqual(["32px", "0px", "0px", "12px"]);
		expect(vars(el)).toEqual(["40px", "40px", "0px", "0px"]);
	});

	it("parseGeometry 兼容含 safeArea 与不含 safeArea 的旧载荷", () => {
		expect(
			parseGeometry({
				cornerRadii: R40,
				insets: NO_INSETS,
				safeArea: { top: 36, right: 0, bottom: 24, left: 0 },
			}),
		).toEqual({
			cornerRadii: R40,
			insets: NO_INSETS,
			safeArea: { top: 36, right: 0, bottom: 24, left: 0 },
		});
		expect(parseGeometry({ cornerRadii: R40, insets: NO_INSETS })).toEqual({
			cornerRadii: R40,
			insets: NO_INSETS,
		});
	});
});
