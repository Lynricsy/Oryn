import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { Floating } from "./Floating";

afterEach(() => {
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

/** jsdom 不排版：模拟包含边框、受 max-height 限制但不受入场 transform 影响的尺寸。 */
function layout() {
	vi.useFakeTimers();
	vi.stubGlobal("ResizeObserver", undefined);
	vi.stubGlobal("innerHeight", 480);
	vi.spyOn(document.documentElement, "clientWidth", "get").mockReturnValue(390);
	render(<button type="button">trigger</button>);
	const trigger = screen.getByRole("button");
	const rect = new DOMRect(356, 250, 32, 32);
	trigger.getBoundingClientRect = () => rect;
	const content = { height: 320 };
	vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(
		function (this: HTMLElement) {
			return Number.parseFloat(this.style.width) || 220;
		},
	);
	vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(
		function (this: HTMLElement) {
			return Math.min(content.height, Number.parseFloat(this.style.maxHeight));
		},
	);
	return { anchor: { current: trigger }, rect, content };
}

it("stretch 受视口限制，变窄后按换行后的高度贴锚，切回普通对齐时不残留宽度", () => {
	const { anchor, rect } = layout();
	rect.width = 480;
	const { rerender } = render(
		<Floating anchor={anchor} align="stretch" role="menu">
			menu
		</Floating>,
	);
	const menu = screen.getByRole("menu");
	expect(menu.style.width).toBe("374px");
	expect(menu.style.left).toBe("8px");
	Object.defineProperty(menu, "offsetHeight", {
		get: () => (menu.style.width === "240px" ? 215 : 160),
	});
	rect.width = 240;
	fireEvent.resize(window);
	vi.advanceTimersToNextFrame();
	expect(menu.style.width).toBe("240px");
	expect(menu.style.top).toBe("31px");
	rerender(
		<Floating anchor={anchor} align="start" role="menu">
			menu
		</Floating>,
	);
	expect(menu.style.width).toBe("");
});

it("受限长菜单翻到上方并贴边，空间变大时恢复真实高度，再随外层滚动翻回下方", () => {
	const { anchor, rect } = layout();
	render(
		<Floating anchor={anchor} align="end" role="menu">
			long menu
		</Floating>,
	);
	const menu = screen.getByRole("menu");
	expect(menu.dataset.side).toBe("top");
	expect(menu.style.left).toBe("162px");
	expect(menu.style.top).toBe("8px");
	expect(menu.style.maxHeight).toBe("238px");

	vi.stubGlobal("innerHeight", 610);
	rect.y = 340;
	fireEvent.resize(window);
	vi.advanceTimersToNextFrame();
	expect(menu.dataset.side).toBe("top");
	expect(menu.style.top).toBe("16px");
	expect(menu.style.maxHeight).toBe("320px");

	rect.y = 50;
	fireEvent.scroll(document);
	vi.advanceTimersToNextFrame();
	expect(menu.dataset.side).toBe("bottom");
	expect(menu.style.top).toBe("86px");
});

it("在首次绘制前按最新布局定位；短菜单能放下就不翻，子菜单变高时再翻", () => {
	const { anchor, rect, content } = layout();
	let notify: ((entries: ResizeObserverEntry[]) => void) | undefined;
	vi.stubGlobal(
		"ResizeObserver",
		class {
			constructor(callback: (entries: ResizeObserverEntry[]) => void) {
				notify = callback;
			}
			observe() {}
			unobserve() {}
			disconnect() {}
		},
	);
	render(
		<Floating anchor={anchor} role="menu">
			menu
		</Floating>,
	);
	const menu = screen.getByRole("menu");
	// 同次提交里父组件完成布局，浏览器才投递首次 ResizeObserver。
	rect.y = 270;
	content.height = 120;
	function resize() {
		notify?.([
			{
				target: menu,
				borderBoxSize: [{ inlineSize: 220, blockSize: menu.offsetHeight }],
				contentBoxSize: [],
				devicePixelContentBoxSize: [],
				contentRect: new DOMRect(0, 0, 218, menu.offsetHeight - 2),
			},
		]);
	}
	resize();
	expect(menu.dataset.side).toBe("bottom");
	expect(menu.style.top).toBe("306px");
	expect(menu.style.maxHeight).toBe("166px");

	vi.advanceTimersToNextFrame();
	content.height = 300;
	resize();
	vi.advanceTimersToNextFrame();
	expect(menu.dataset.side).toBe("top");
	expect(menu.style.top).toBe("8px");
	expect(menu.style.maxHeight).toBe("258px");
});
