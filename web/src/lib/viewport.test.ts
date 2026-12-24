/**
 * 视口：双段视口只认「恰好两段、同一行、不重叠」；安装跟踪后根元素带当前断点与段数；
 * `useViewportSegments` 按值缓存，值不变时引用不变（useSyncExternalStore 要求）。
 */
import { act, render, renderHook } from "@testing-library/react";
import { createElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
	installNoFocusZoom,
	installViewportTracking,
	keyboardInset,
	notifySafeAreaChange,
	readSegments,
	setMinScale,
	settleViewport,
	useBreakpoint,
	useSafeTop,
	useViewportSegments,
} from "./viewport";

function rect(x: number, y: number, width: number, height: number) {
	return { x, y, left: x, top: y, width, height } as DOMRectReadOnly;
}

const fakeWindow = (segments?: DOMRectReadOnly[] | null) =>
	(segments === undefined ? {} : { viewport: { segments } }) as Window;

/** 与页面一样按断点换外框：断点一变，输入框就会重建。 */
function Page({ onRender }: { onRender: () => void }) {
	const bp = useBreakpoint();
	onRender();
	return createElement("div", { key: bp }, createElement("textarea"));
}

const initialWidth = window.innerWidth;

afterEach(() => {
	window.innerWidth = initialWidth;
	delete window.viewport;
	delete document.documentElement.dataset.bp;
	delete document.documentElement.dataset.segments;
	document.documentElement.style.removeProperty("--kb-inset");
	document.documentElement.style.removeProperty("--vvh");
});

describe("readSegments", () => {
	it("没有 Viewport Segments API 或 segments 为空时为 null", () => {
		expect(readSegments(fakeWindow())).toBeNull();
		expect(readSegments(fakeWindow(null))).toBeNull();
	});

	it("只有一段时为 null", () => {
		expect(readSegments(fakeWindow([rect(0, 0, 800, 600)]))).toBeNull();
	});

	it("同一行的两段：左段宽、铰链宽、右段宽", () => {
		expect(
			readSegments(fakeWindow([rect(0, 0, 500, 800), rect(530, 0, 470, 800)])),
		).toEqual({ left: 500, gap: 30, right: 470 });
		// 无缝铰链
		expect(
			readSegments(fakeWindow([rect(0, 0, 400, 800), rect(400, 0, 400, 800)])),
		).toEqual({ left: 400, gap: 0, right: 400 });
	});

	it("上下排列、高度不同或重叠时为 null", () => {
		expect(
			readSegments(fakeWindow([rect(0, 0, 800, 400), rect(0, 420, 800, 400)])),
		).toBeNull();
		expect(
			readSegments(fakeWindow([rect(0, 0, 500, 800), rect(530, 0, 470, 700)])),
		).toBeNull();
		expect(
			readSegments(fakeWindow([rect(0, 0, 500, 800), rect(480, 0, 500, 800)])),
		).toBeNull();
	});

	it("三段时为 null", () => {
		expect(
			readSegments(
				fakeWindow([
					rect(0, 0, 300, 800),
					rect(300, 0, 300, 800),
					rect(600, 0, 300, 800),
				]),
			),
		).toBeNull();
	});
});

describe("installViewportTracking", () => {
	it("根元素写入当前断点与段数，resize 后更新，卸载后不再更新", () => {
		window.innerWidth = 390;
		const root = document.documentElement;
		const uninstall = installViewportTracking();
		try {
			expect(root.dataset.bp).toBe("compact");
			expect(root.dataset.segments).toBe("1");

			window.innerWidth = 1030;
			window.viewport = {
				segments: [rect(0, 0, 500, 800), rect(530, 0, 500, 800)],
			};
			window.dispatchEvent(new Event("resize"));
			expect(root.dataset.bp).toBe("expanded");
			expect(root.dataset.segments).toBe("2");
		} finally {
			uninstall();
		}
		window.innerWidth = 700;
		window.dispatchEvent(new Event("resize"));
		expect(root.dataset.bp).toBe("expanded");
	});
});

describe("keyboardInset", () => {
	const win = (height: number, offsetTop: number, scale = 1) =>
		({
			innerHeight: 800,
			visualViewport: { height, offsetTop, scale },
		}) as unknown as Window;

	it("键盘高 = 布局视口高 − 视觉视口高，不扣被推走的偏移", () => {
		expect(keyboardInset(win(500, 0))).toBe(300);
		// iOS 把页面整个推上去时：拉回后输入区要让出的仍是整个键盘
		expect(keyboardInset(win(500, 300))).toBe(300);
		expect(keyboardInset(win(800, 0))).toBe(0);
	});

	it("双指放大时视觉视口变矮不算键盘", () => {
		expect(keyboardInset(win(400, 120, 2))).toBe(0);
	});

	it("innerHeight 随键盘缩（iOS 27.2 实测）而应用壳仍整屏高时，按量出的壳高算", () => {
		const shrunk = {
			innerHeight: 478,
			visualViewport: { height: 478, offsetTop: 0, scale: 1 },
		} as unknown as Window;
		expect(keyboardInset(shrunk)).toBe(0);
		expect(keyboardInset(shrunk, 874)).toBe(396);
		// Chromium：壳（dvh）跟着缩，壳自己让开了，不再额外让位
		expect(keyboardInset(shrunk, 478)).toBe(0);
	});
});

describe("settleViewport", () => {
	function setup(opts: {
		offsetTop: number;
		scrollY?: number;
		scale?: number;
		focusedBottom?: number;
	}) {
		// 游离文档里 focus() 不改 activeElement，聚焦要在当前文档里做
		const input = document.createElement("textarea");
		if (opts.focusedBottom !== undefined) {
			document.body.appendChild(input);
			input.focus();
			input.getBoundingClientRect = () =>
				({ bottom: opts.focusedBottom }) as DOMRect;
		}
		const scrollTo = vi.fn();
		const win = {
			visualViewport: {
				height: 500,
				offsetTop: opts.offsetTop,
				scale: opts.scale ?? 1,
			},
			scrollX: 320,
			scrollY: opts.scrollY ?? opts.offsetTop,
			scrollTo,
			document,
		} as unknown as Window;
		try {
			settleViewport(win);
		} finally {
			input.remove();
		}
		return scrollTo;
	}

	it("键盘把页面推上去、输入区已让出键盘：纵向拉回顶，横向（侧栏开合）不动", () => {
		expect(setup({ offsetTop: 300, focusedBottom: 480 })).toHaveBeenCalledWith(
			320,
			0,
		);
	});

	it("键盘收起后页面停在平移状态（没有聚焦元素）：拉回", () => {
		expect(setup({ offsetTop: 0, scrollY: 300 })).toHaveBeenCalledWith(320, 0);
	});

	it("拉回会把聚焦的输入框压到键盘底下（它没有随键盘让位）：保留系统的平移", () => {
		expect(
			setup({ offsetTop: 300, focusedBottom: 700 }),
		).not.toHaveBeenCalled();
	});

	it("没被推走或正在双指放大：不动", () => {
		expect(setup({ offsetTop: 0, focusedBottom: 480 })).not.toHaveBeenCalled();
		expect(setup({ offsetTop: 200, scale: 2 })).not.toHaveBeenCalled();
	});
});

it("多个断点订阅者随窗口跨档更新，最后卸载后再挂载不沿用旧宽度", () => {
	window.innerWidth = 390;
	const first = renderHook(useBreakpoint);
	const second = renderHook(useBreakpoint);
	expect(first.result.current).toBe("compact");
	act(() => {
		window.innerWidth = 600;
		window.dispatchEvent(new Event("resize"));
	});
	expect(first.result.current).toBe("medium");
	expect(second.result.current).toBe("medium");
	first.unmount();
	act(() => {
		window.innerWidth = 840;
		window.dispatchEvent(new Event("resize"));
	});
	expect(second.result.current).toBe("expanded");
	second.unmount();
	window.innerWidth = 599;
	const next = renderHook(useBreakpoint);
	expect(next.result.current).toBe("compact");
	next.unmount();
});

describe("断点随 visualViewport resize 更新", () => {
	function stubVisual() {
		const vv = Object.assign(new EventTarget(), { scale: 1, height: 800 });
		vi.stubGlobal("visualViewport", vv);
		return (change: { width?: number; scale?: number; height?: number }) =>
			act(() => {
				if (change.width !== undefined) window.innerWidth = change.width;
				vv.scale = change.scale ?? vv.scale;
				vv.height = change.height ?? vv.height;
				vv.dispatchEvent(new Event("resize"));
			});
	}
	afterEach(() => vi.unstubAllGlobals());

	it("展开折叠屏：window resize 先到而宽度后变，只剩 visualViewport resize 时也换到宽屏布局", () => {
		const visual = stubVisual();
		window.innerWidth = 466;
		const { result, unmount } = renderHook(useBreakpoint);
		act(() => {
			window.dispatchEvent(new Event("resize"));
		});
		expect(result.current).toBe("compact");
		visual({ width: 951 });
		expect(result.current).toBe("expanded");
		unmount();
	});

	it("平板上双指放大（innerWidth 跟着变小）不切到手机布局，缩回后照常", () => {
		const visual = stubVisual();
		window.innerWidth = 1024;
		const { result, unmount } = renderHook(useBreakpoint);
		visual({ width: 512, scale: 2 });
		expect(result.current).toBe("expanded");
		visual({ width: 1024, scale: 1 });
		expect(result.current).toBe("expanded");
		visual({ width: 512 });
		expect(result.current).toBe("compact");
		unmount();
	});

	it("软键盘弹出、收起与放大时不重渲染，正在写的输入框不重建、不失焦", () => {
		const visual = stubVisual();
		window.innerWidth = 1024;
		const onRender = vi.fn();
		const { container, unmount } = render(createElement(Page, { onRender }));
		const input = container.querySelector("textarea");
		input?.focus();
		onRender.mockClear();
		visual({ height: 450 });
		visual({ width: 512, scale: 2 });
		visual({ width: 1024, scale: 1 });
		visual({ height: 800 });
		expect(onRender).not.toHaveBeenCalled();
		expect(container.querySelector("textarea")).toBe(input);
		expect(document.activeElement).toBe(input);
		unmount();
	});
});

describe("useViewportSegments", () => {
	it("值不变时返回同一个对象，段变化或消失时跟着变", () => {
		window.viewport = {
			segments: [rect(0, 0, 500, 800), rect(530, 0, 500, 800)],
		};
		const { result, rerender } = renderHook(() => useViewportSegments());
		const first = result.current;
		expect(first).toEqual({ left: 500, gap: 30, right: 500 });
		rerender();
		expect(result.current).toBe(first);

		act(() => {
			window.viewport = {
				segments: [rect(0, 0, 600, 800), rect(620, 0, 400, 800)],
			};
			window.dispatchEvent(new Event("resize"));
		});
		expect(result.current).toEqual({ left: 600, gap: 20, right: 400 });

		act(() => {
			delete window.viewport;
			window.dispatchEvent(new Event("resize"));
		});
		expect(result.current).toBeNull();
	});
});

describe("installNoFocusZoom", () => {
	const BASE = "width=device-width, initial-scale=1.0, viewport-fit=cover";
	function docWith(content: string): Document {
		const doc = document.implementation.createHTMLDocument("");
		const meta = doc.createElement("meta");
		meta.name = "viewport";
		meta.content = content;
		doc.head.appendChild(meta);
		return doc;
	}
	const content = (doc: Document) =>
		doc.querySelector<HTMLMetaElement>('meta[name="viewport"]')?.content;

	it("iPhone 与报 MacIntel 的 iPadOS 加 maximum-scale=1；Android 与桌面 Mac 不动", () => {
		const cases = [
			{
				ua: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_0 like Mac OS X)",
				platform: "iPhone",
				touch: 5,
				zoom: true,
			},
			{
				ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
				platform: "MacIntel",
				touch: 5,
				zoom: true,
			},
			{
				ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
				platform: "MacIntel",
				touch: 0,
				zoom: false,
			},
			{
				ua: "Mozilla/5.0 (Linux; Android 15)",
				platform: "Linux armv8l",
				touch: 5,
				zoom: false,
			},
		];
		for (const c of cases) {
			const doc = docWith(BASE);
			installNoFocusZoom(doc, {
				userAgent: c.ua,
				platform: c.platform,
				maxTouchPoints: c.touch,
			});
			expect(content(doc), c.ua).toBe(
				c.zoom ? `${BASE}, maximum-scale=1` : BASE,
			);
		}
	});

	it("已有 maximum-scale 时不重复追加", () => {
		const doc = docWith(`${BASE}, maximum-scale=2`);
		installNoFocusZoom(doc, {
			userAgent: "iPhone",
			platform: "iPhone",
			maxTouchPoints: 5,
		});
		expect(content(doc)).toBe(`${BASE}, maximum-scale=2`);
	});
});

describe("setMinScale", () => {
	const BASE = "width=device-width, initial-scale=1.0, viewport-fit=cover";
	const docWith = (content: string) => {
		const doc = document.implementation.createHTMLDocument("");
		const meta = doc.createElement("meta");
		meta.name = "viewport";
		meta.content = content;
		doc.head.appendChild(meta);
		return doc;
	};
	const content = (doc: Document) =>
		doc.querySelector<HTMLMetaElement>('meta[name="viewport"]')?.content;

	it("开两次只追加一次 minimum-scale=1，关掉后回到原样（保留 maximum-scale）", () => {
		const doc = docWith(`${BASE}, maximum-scale=1`);
		setMinScale(true, doc);
		setMinScale(true, doc);
		expect(content(doc)).toBe(`${BASE}, maximum-scale=1, minimum-scale=1`);
		setMinScale(false, doc);
		setMinScale(false, doc);
		expect(content(doc)).toBe(`${BASE}, maximum-scale=1`);
	});
});

describe("useSafeTop", () => {
	afterEach(() => vi.restoreAllMocks());

	it("卸载期间转屏、安全区变了，再挂载读到新值（不沿用离开前的高度）", () => {
		let pad = "47px";
		const real = window.getComputedStyle.bind(window);
		vi.spyOn(window, "getComputedStyle").mockImplementation((el, pseudo) => {
			const s = real(el, pseudo);
			return (el as HTMLElement).style?.cssText.includes("safe-area-inset-top")
				? ({ ...s, paddingTop: pad } as CSSStyleDeclaration)
				: s;
		});
		const first = renderHook(() => useSafeTop());
		expect(first.result.current).toBe(47);
		first.unmount();
		pad = "0px"; // 转到横屏：这时没有订阅者在场
		const second = renderHook(() => useSafeTop());
		expect(second.result.current).toBe(0);
	});

	it("notifySafeAreaChange 触发 useSafeTop 立即重读（无需 window resize）", () => {
		let pad = "0px";
		const real = window.getComputedStyle.bind(window);
		vi.spyOn(window, "getComputedStyle").mockImplementation((el, pseudo) => {
			const s = real(el, pseudo);
			return (el as HTMLElement).style?.cssText.includes("safe-area-inset-top")
				? ({ ...s, paddingTop: pad } as CSSStyleDeclaration)
				: s;
		});
		const hook = renderHook(() => useSafeTop());
		expect(hook.result.current).toBe(0);
		pad = "36px";
		act(() => notifySafeAreaChange());
		expect(hook.result.current).toBe(36);
		hook.unmount();
	});
});
