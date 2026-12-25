/**
 * 自绘标题栏的窗口控件：各 `controls` 取值下唯一的一组按钮在哪一侧、页头两端与侧栏标题行有没有让位，
 * 最大化 / 还原图标切换、全屏隐藏、失焦变淡，以及浏览器里完全不渲染（页头与侧栏不多任何东西）。
 * 每个页面都有按钮与标题行见 `App.chrome.test.tsx`。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Thread } from "../../api/client";
import { qk } from "../../api/queries";
import {
	type ChromeControls,
	setWindowChrome,
	type WindowButton,
	type WindowChrome,
	type WindowFlags,
} from "../../lib/window-chrome";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { ThreadHeader } from "../thread/ThreadHeader";
import {
	ChromeBar,
	ChromeLead,
	ChromeTail,
	SidebarBrandRow,
	SidebarChromeRow,
	WindowControls,
} from "./WindowControls";

/** 假的标题栏适配：`set` 模拟壳推来的 `window` 事件；`fullscreenLights` = 壳全屏时把红绿灯交给页面画。 */
function install(
	controls: ChromeControls,
	buttons: WindowButton[] = controls.startsWith("custom")
		? ["minimize", "maximize", "close"]
		: [],
	flags: Partial<WindowFlags> = {},
	fullscreenLights = false,
) {
	let f: WindowFlags = {
		maximized: false,
		fullscreen: false,
		focused: true,
		...flags,
	};
	const subs = new Set<() => void>();
	const wc: WindowChrome = {
		chrome: {
			platform: controls === "native-left" ? "macos" : "linux",
			controls,
			buttons,
			inset: {
				top: 48,
				left: controls === "native-left" ? 84 : 0,
				right: 0,
			},
			radius: 0,
			fullscreenLights,
		},
		getFlags: () => f,
		subscribe: (cb) => {
			subs.add(cb);
			return () => subs.delete(cb);
		},
		act: vi.fn(),
	};
	act(() => setWindowChrome(wc));
	return {
		wc,
		set(next: Partial<WindowFlags>) {
			f = { ...f, ...next };
			act(() => {
				for (const cb of subs) cb();
			});
		},
	};
}

afterEach(() => {
	act(() => setWindowChrome(null));
});

const group = (side: "left" | "right") =>
	document.querySelector(`[data-window-controls=${side}]`);
const order = (side: "left" | "right") =>
	Array.from(
		group(side)?.querySelectorAll("[data-window-control]") ?? [],
		(b) => b.getAttribute("data-window-control"),
	);

function Shell() {
	return (
		<>
			<SidebarChromeRow />
			<header>
				<ChromeLead />
				<ChromeTail />
			</header>
			<WindowControls />
		</>
	);
}

describe("各 controls 取值", () => {
	it("custom-right：右侧一组三个按钮（最小化 / 最大化 / 关闭），页头右端让位，左侧与侧栏标题行都没有", () => {
		install("custom-right");
		// jsdom 不做布局：页头按铺满窗口算
		const wide = vi
			.spyOn(HTMLElement.prototype, "clientWidth", "get")
			.mockReturnValue(window.innerWidth);
		render(<Shell />);
		expect(document.querySelectorAll("[data-window-controls]")).toHaveLength(1);
		// 1024 宽是三栏布局：离边 16 + 三个 32 + 两个间距 2 + 空隙 6
		expect(document.querySelector("header [data-chrome-tail]")).toHaveStyle({
			width: "122px",
		});
		wide.mockRestore();
		expect(order("right")).toEqual(["minimize", "maximize", "close"]);
		expect(group("left")).toBeNull();
		expect(document.querySelector("[data-chrome-row=sidebar]")).toBeNull();
		expect(document.querySelector("[data-chrome-lead]")).toBeNull();
		cleanup();
		// 贴顶条整条可拖动
		render(<ChromeBar />);
		expect(document.querySelector("[data-chrome-row=bar]")).toHaveAttribute(
			"data-window-drag",
			"",
		);
	});

	it("custom-left：按 GTK 给的顺序在左侧排一组，侧栏标题行与页头左端让位，右侧没有", () => {
		install("custom-left", ["close", "minimize", "maximize"]);
		render(<Shell />);
		expect(document.querySelectorAll("[data-window-controls]")).toHaveLength(1);
		expect(order("left")).toEqual(["close", "minimize", "maximize"]);
		expect(document.querySelector("[data-chrome-tail]")).toBeNull();
		expect(
			document.querySelector("header [data-chrome-lead=custom]"),
		).toHaveStyle({
			width: "124px",
		});
		expect(document.querySelector("[data-chrome-row=sidebar]")).toHaveAttribute(
			"data-window-drag",
			"",
		);
	});

	it("native-left（macOS）：不画按钮、侧栏不另起标题行（红绿灯与品牌行同一行），页头左端让出红绿灯的宽度", () => {
		install("native-left");
		render(<Shell />);
		expect(document.querySelector("[data-window-control]")).toBeNull();
		expect(document.querySelector("[data-chrome-row=sidebar]")).toBeNull();
		// jsdom 不做布局：页头左缘按 0 算，让出 inset.left 整段
		expect(document.querySelector("[data-chrome-lead=native]")).toHaveStyle({
			width: "84px",
		});
	});

	it("native-left：页头不在顶部标题行里（下面板、对话框里的页头）时不让位", () => {
		install("native-left");
		const top = vi
			.spyOn(HTMLElement.prototype, "offsetTop", "get")
			.mockImplementation(function (this: HTMLElement) {
				return this.tagName === "HEADER" ? 60 : 0;
			});
		render(<Shell />);
		expect(document.querySelector("[data-chrome-lead=native]")).toHaveStyle({
			display: "none",
		});
		top.mockRestore();
	});

	it("页头从隐藏变为可见（切回标签）、或面板晚一拍收走才变宽时，重新量让位", () => {
		const observed: ResizeObserverCallback[] = [];
		vi.stubGlobal(
			"ResizeObserver",
			class {
				constructor(cb: ResizeObserverCallback) {
					observed.push(cb);
				}
				observe() {}
				unobserve() {}
				disconnect() {}
			},
		);
		install("custom-right");
		let width = 0;
		const client = vi
			.spyOn(HTMLElement.prototype, "clientWidth", "get")
			.mockImplementation(() => width);
		render(
			<header>
				<ChromeTail />
			</header>,
		);
		const tail = document.querySelector("[data-chrome-tail]");
		expect(tail).toHaveStyle({ display: "none" });
		width = window.innerWidth;
		for (const cb of observed) cb([], {} as ResizeObserver);
		expect(tail).toHaveStyle({ width: "122px" });
		client.mockRestore();
		vi.unstubAllGlobals();
	});

	it("native-left：侧栏收起 / 展开没有过渡事件（减少动效）时，状态提交后同步重算让位", () => {
		install("native-left");
		uiStore.setState({ sidebarCollapsed: false });
		// 侧栏展开时页头在 309px 处，收起后贴到 21px（侧栏列宽归 0，没有 transitionrun / transitionend）
		const left = vi
			.spyOn(HTMLElement.prototype, "offsetLeft", "get")
			.mockImplementation(function (this: HTMLElement) {
				if (this.tagName !== "HEADER") return 0;
				return uiStore.getState().sidebarCollapsed ? 21 : 309;
			});
		render(
			<header>
				<ChromeLead />
			</header>,
		);
		const lead = document.querySelector("[data-chrome-lead=native]");
		expect(lead).toHaveStyle({ display: "none" });
		act(() => uiStore.setState({ sidebarCollapsed: true }));
		expect(lead).toHaveStyle({ width: "63px" });
		act(() => uiStore.setState({ sidebarCollapsed: false }));
		expect(lead).toHaveStyle({ display: "none" });
		left.mockRestore();
	});

	it("浏览器（没有标题栏适配）与 controls=none：什么都不渲染", () => {
		const { container } = render(<Shell />);
		expect(container.innerHTML).toBe("<header></header>");
		cleanup();
		install("none");
		const again = render(<Shell />);
		expect(again.container.innerHTML).toBe("<header></header>");
	});
});

describe("窗口状态", () => {
	it("最大化后图标与名称切到「还原」，点击仍发 toggleMaximize；其它按钮各发各的动作", () => {
		const { wc, set } = install("custom-right");
		render(<WindowControls />);
		const max = screen.getByRole("button", { name: "最大化" });
		fireEvent.click(max);
		expect(wc.act).toHaveBeenLastCalledWith("toggleMaximize");
		set({ maximized: true });
		expect(screen.queryByRole("button", { name: "最大化" })).toBeNull();
		const restore = screen.getByRole("button", { name: "还原" });
		expect(restore).toHaveAttribute("data-window-control", "maximize");
		fireEvent.click(restore);
		expect(wc.act).toHaveBeenLastCalledWith("toggleMaximize");
		fireEvent.click(screen.getByRole("button", { name: "最小化" }));
		expect(wc.act).toHaveBeenLastCalledWith("minimize");
		fireEvent.click(screen.getByRole("button", { name: "关闭窗口" }));
		expect(wc.act).toHaveBeenLastCalledWith("close");
		// 关闭悬停变 err 色，其余悬停出中性底色
		expect(
			screen.getByRole("button", { name: "关闭窗口" }).className,
		).toContain("hover:text-err");
	});

	it("全屏时按钮、侧栏标题行、页头让位都隐藏；退出全屏后恢复", () => {
		const right = install("custom-right");
		render(<Shell />);
		expect(group("right")).not.toBeNull();
		right.set({ fullscreen: true });
		expect(group("right")).toBeNull();
		expect(document.querySelector("[data-chrome-row]")).toBeNull();
		right.set({ fullscreen: false });
		expect(group("right")).not.toBeNull();

		const mac = install("native-left", [], { fullscreen: true });
		expect(document.querySelector("[data-chrome-lead]")).toBeNull();
		mac.set({ fullscreen: false });
		expect(document.querySelector("[data-chrome-lead=native]")).not.toBeNull();
	});

	it("窗口失焦时整组变淡，聚焦后恢复", () => {
		const { set } = install("custom-right");
		render(<WindowControls />);
		expect(group("right")).toHaveAttribute("data-focused");
		set({ focused: false });
		expect(group("right")).not.toHaveAttribute("data-focused");
		expect(group("right")?.className).toContain("opacity-50");
	});
});

describe("线程页头", () => {
	function renderHeader() {
		const id = "T-chrome";
		getThreadStore(id)
			.getState()
			.patchLocal({ thread: { id, title: "标题栏" } as Thread });
		const client = new QueryClient({
			defaultOptions: { queries: { retry: false, staleTime: Infinity } },
		});
		client.setQueryData(qk.projects, { projects: [] });
		render(
			<QueryClientProvider client={client}>
				<MemoryRouter>
					<ThreadHeader threadId={id} sidebarToggle />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		return document.querySelector("header") as HTMLElement;
	}

	const tail = (header: HTMLElement) =>
		header.querySelector("[data-chrome-tail]");

	it("custom-right：页头最右（「更多操作」之后）给按钮让位，页头整条可拖动", () => {
		install("custom-right");
		const header = renderHeader();
		expect(header).toHaveAttribute("data-window-drag", "");
		expect(tail(header)).not.toBeNull();
		expect(header.lastElementChild).toBe(tail(header));
	});

	it("custom-left：页头最左（侧栏开关之前）给按钮让位", () => {
		install("custom-left", ["close", "minimize", "maximize"]);
		const header = renderHeader();
		const first = Array.from(header.children).find(
			(c) => !c.classList.contains("veil"),
		);
		expect(first).toHaveAttribute("data-chrome-lead", "custom");
		expect(tail(header)).toBeNull();
	});

	it("浏览器里页头与以前相同", () => {
		act(() => setWindowChrome(null));
		const header = renderHeader();
		expect(tail(header)).toBeNull();
		expect(header.querySelector("[data-chrome-lead]")).toBeNull();
	});
});

describe("侧栏品牌行", () => {
	function brandRow() {
		render(
			<SidebarBrandRow>
				<button type="button">新建</button>
			</SidebarBrandRow>,
		);
		const row = document.querySelector("[data-window-drag]") as HTMLElement;
		const shift = row.querySelector("[data-brand-shift]") as HTMLElement | null;
		return { row, shift };
	}

	it("浏览器 / 自绘按钮：与以前相同（56px 行高、无让位、品牌区不平移）", () => {
		const { row, shift } = brandRow();
		expect(row.className).toContain("h-14");
		expect(row).not.toHaveAttribute("data-brand-row");
		expect(row.querySelector("[data-lights-reserve]")).toBeNull();
		expect(shift).toBeNull();
		expect(row).toHaveTextContent("Oryn");
		cleanup();
		install("custom-right");
		expect(brandRow().row.querySelector("[data-lights-reserve]")).toBeNull();
	});

	it("字标按实际宽度决定显隐：品牌区放得下品牌标 + 字标才显示，否则隐藏且不占位", () => {
		// 品牌标 24 + 字标 54（jsdom 无样式，gap 为 0）= 78
		let boxWidth = 78;
		const rect = vi
			.spyOn(HTMLElement.prototype, "getBoundingClientRect")
			.mockImplementation(function (this: HTMLElement) {
				const width = this.hasAttribute("data-wordmark")
					? 54
					: this.querySelector(":scope > [data-wordmark]")
						? boxWidth
						: 24;
				return DOMRect.fromRect({ x: 0, y: 0, width, height: 24 });
			});
		try {
			let word = brandRow().row.querySelector("[data-wordmark]") as HTMLElement;
			expect(word).toHaveAttribute("data-wordmark", "shown");
			expect(word.className).not.toContain("invisible");
			cleanup();
			boxWidth = 77.5;
			word = brandRow().row.querySelector("[data-wordmark]") as HTMLElement;
			expect(word).toHaveAttribute("data-wordmark", "hidden");
			expect(word.className).toContain("invisible absolute");
		} finally {
			rect.mockRestore();
		}
	});

	it("macOS：与红绿灯同一行——48px 行高、左端让到 inset.left、侧栏贴着窗口上缘时补内边距对齐红绿灯中线", () => {
		install("native-left");
		// 侧栏玻璃离窗口上缘 8px（宽屏三栏）：行高正好 48，不补内边距。位置按布局偏移量（offsetLeft / offsetTop）算
		const top = vi
			.spyOn(HTMLElement.prototype, "offsetTop", "get")
			.mockImplementation(function (this: HTMLElement) {
				return this.hasAttribute("data-brand-row") ? 8 : 0;
			});
		const left = vi
			.spyOn(HTMLElement.prototype, "offsetLeft", "get")
			.mockImplementation(function (this: HTMLElement) {
				return this.hasAttribute("data-lights-reserve") ? 24 : 0;
			});
		// 侧栏收起时整块平移出屏，屏幕坐标是负的：让位不能跟着变宽（否则品牌行被推回屏幕里漏出来）
		const rect = vi
			.spyOn(HTMLElement.prototype, "getBoundingClientRect")
			.mockReturnValue(
				DOMRect.fromRect({ x: -300, y: 0, width: 10, height: 10 }),
			);
		const { row, shift } = brandRow();
		expect(row).toHaveAttribute("data-brand-row", "lights");
		expect(row).toHaveStyle({ height: "48px", paddingTop: "0px" });
		expect(row.querySelector("[data-lights-reserve]")).toHaveStyle({
			width: "73px",
		});
		expect(shift).toHaveAttribute("data-brand-shift", "lights");
		top.mockRestore();
		left.mockRestore();
		rect.mockRestore();
		cleanup();
		// 贴着窗口上缘（jsdom 默认 0）：补 8px，中线仍在 32
		expect(brandRow().row).toHaveStyle({ height: "56px", paddingTop: "8px" });
	});

	it("macOS 全屏：品牌区用 transform 平移到红绿灯原位（进入延后 180ms），退出平移回来；减少动效时不过渡", () => {
		const mac = install("native-left");
		const { row, shift } = brandRow();
		const reserve = row.querySelector("[data-lights-reserve]") as HTMLElement;
		// 让位 84 + 分隔线区 13：分隔线在红绿灯右缘（76）外 10px，品牌标再隔 10px
		expect(reserve).toHaveStyle({ width: "97px" });
		const divider = row.querySelector("[data-lights-divider]") as HTMLElement;
		expect(divider).toHaveStyle({ left: "86px" });
		expect(divider.className).toContain("opacity-100");
		expect(divider.className).toContain("delay-[260ms]");
		expect(shift?.style.transform).toBe("");
		expect(shift?.className).toContain("transition-transform");
		expect(shift?.className).toContain("duration-[260ms]");
		expect(shift?.className).toContain("ease-[var(--ease)]");
		expect(shift?.className).toContain("motion-reduce:transition-none");

		mac.set({ fullscreen: true });
		expect(shift).toHaveAttribute("data-brand-shift", "fullscreen");
		expect(shift?.style.transform).toBe("translateX(-97px)");
		// 红绿灯消失：分隔线立即淡出
		expect(divider.className).toContain("opacity-0");
		expect(divider.className).toContain("delay-0");
		expect(shift?.className).toContain("delay-[180ms]");
		// 只动 transform：让位的宽度不变，布局不跳
		expect(reserve).toHaveStyle({ width: "97px" });

		mac.set({ fullscreen: false });
		expect(shift).toHaveAttribute("data-brand-shift", "lights");
		expect(shift?.style.transform).toBe("");
		expect(shift?.className).toContain("delay-0");
	});

	it("macOS 全屏且壳交出红绿灯：左上角自绘一组，指针移入才出现、品牌区让回；绿灯退出全屏，最小化不可用；离开 300ms 后收起", () => {
		vi.useFakeTimers();
		try {
			const mac = install("native-left", [], { fullscreen: true }, true);
			const { shift } = brandRow();
			render(
				<>
					<header>
						<ChromeLead />
					</header>
					<WindowControls />
				</>,
			);
			const spot = document.querySelector(
				"[data-fullscreen-lights]",
			) as HTMLElement;
			// 热区 = 红绿灯让位宽 × 标题行（中线 32 + 半行 24）；页头仍让位，红绿灯不会盖住页头按钮
			expect(spot).toHaveStyle({ width: "84px", height: "56px" });
			expect(
				document.querySelector("[data-chrome-lead=native]"),
			).not.toBeNull();
			expect(spot).toHaveAttribute("data-fullscreen-lights", "hidden");
			expect(shift).toHaveAttribute("data-brand-shift", "fullscreen");

			fireEvent.pointerEnter(spot);
			expect(spot).toHaveAttribute("data-fullscreen-lights", "shown");
			expect(shift).toHaveAttribute("data-brand-shift", "lights");
			expect(screen.getByRole("button", { name: "最小化" })).toBeDisabled();
			fireEvent.click(screen.getByRole("button", { name: "退出全屏" }));
			expect(mac.wc.act).toHaveBeenCalledWith("toggleFullscreen");
			fireEvent.click(screen.getByRole("button", { name: "关闭窗口" }));
			expect(mac.wc.act).toHaveBeenCalledWith("close");

			fireEvent.pointerLeave(spot);
			act(() => vi.advanceTimersByTime(299));
			expect(spot).toHaveAttribute("data-fullscreen-lights", "shown");
			act(() => vi.advanceTimersByTime(1));
			expect(spot).toHaveAttribute("data-fullscreen-lights", "hidden");
			expect(shift).toHaveAttribute("data-brand-shift", "fullscreen");

			// 唤出后退出全屏：自绘红绿灯消失，下次进全屏从隐藏开始
			fireEvent.pointerEnter(spot);
			mac.set({ fullscreen: false });
			expect(document.querySelector("[data-fullscreen-lights]")).toBeNull();
			mac.set({ fullscreen: true });
			expect(
				document.querySelector("[data-fullscreen-lights]"),
			).toHaveAttribute("data-fullscreen-lights", "hidden");
		} finally {
			vi.useRealTimers();
		}
	});
});
