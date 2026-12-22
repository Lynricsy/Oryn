/**
 * 转录虚拟列表的最小布局模型（jsdom 没有布局）：视口高固定，行高由行里的文字量决定，行的纵向位置取虚拟列表
 * 写在 `top` 上的值，总高取内层容器的 `height`。尺寸变化经假 ResizeObserver 报告，`settle` 投递到稳定为止。
 */
import { act, fireEvent, screen } from "@testing-library/react";
import { vi } from "vitest";

export const VIEW_HEIGHT = 400;
const VIEW_WIDTH = 800;
const LINE_CHARS = 20;
const LINE_HEIGHT = 20;

const offsets = new WeakMap<Element, number>();
const reported = new WeakMap<Element, number>();
const observers = new Set<FakeResizeObserver>();

const isScroller = (el: Element) =>
	el.getAttribute("data-testid") === "transcript";

function heightOf(el: Element): number {
	if (isScroller(el)) return VIEW_HEIGHT;
	if (!el.hasAttribute("data-index")) return 0;
	const chars = el.textContent?.length ?? 0;
	return chars === 0 ? 0 : 20 + Math.ceil(chars / LINE_CHARS) * LINE_HEIGHT;
}

function scrollHeightOf(el: Element): number {
	if (!isScroller(el)) return 0;
	const inner = el.firstElementChild as HTMLElement | null;
	return Math.max(
		VIEW_HEIGHT,
		Number.parseFloat(inner?.style.height ?? "") || 0,
	);
}

const maxTop = (el: Element) => Math.max(0, scrollHeightOf(el) - heightOf(el));

class FakeResizeObserver {
	private seen = new Map<Element, number>();
	private cb: ResizeObserverCallback;
	constructor(cb: ResizeObserverCallback) {
		this.cb = cb;
		observers.add(this);
	}
	observe(el: Element) {
		if (!this.seen.has(el)) this.seen.set(el, -1);
	}
	unobserve(el: Element) {
		this.seen.delete(el);
	}
	disconnect() {
		this.seen.clear();
	}
	/** 尺寸变了的被观察元素；先全部收集再统一回调，同浏览器的一轮观察。 */
	gather(): (() => void) | null {
		const entries: ResizeObserverEntry[] = [];
		for (const [el, last] of this.seen) {
			const height = heightOf(el);
			if (height === last) continue;
			this.seen.set(el, height);
			const size = [{ inlineSize: VIEW_WIDTH, blockSize: height }];
			entries.push({
				target: el,
				contentRect: DOMRect.fromRect({ width: VIEW_WIDTH, height }),
				borderBoxSize: size,
				contentBoxSize: size,
				devicePixelContentBoxSize: [],
			});
		}
		return entries.length > 0
			? () => this.cb(entries, this as unknown as ResizeObserver)
			: null;
	}
}

function settle() {
	for (let round = 0; round < 30; round++) {
		let changed = false;
		act(() => {
			for (const call of [...observers].map((o) => o.gather())) {
				if (!call) continue;
				changed = true;
				call();
			}
		});
		const el = screen.queryByTestId("transcript");
		if (el && el.scrollTop !== reported.get(el)) {
			reported.set(el, el.scrollTop);
			fireEvent.scroll(el);
			changed = true;
		}
		if (!changed) return;
	}
	throw new Error("布局没有稳定");
}

export interface LayoutModel {
	settle(): void;
	restore(): void;
}

export function installLayout(): LayoutModel {
	vi.stubGlobal("ResizeObserver", FakeResizeObserver);
	const undo: (() => void)[] = [];
	const patch = (proto: object, prop: string, desc: PropertyDescriptor) => {
		const orig = Object.getOwnPropertyDescriptor(proto, prop);
		Object.defineProperty(proto, prop, { configurable: true, ...desc });
		undo.push(() => {
			if (orig) Object.defineProperty(proto, prop, orig);
			else Reflect.deleteProperty(proto, prop);
		});
	};
	patch(HTMLElement.prototype, "offsetHeight", {
		get(this: Element) {
			return heightOf(this);
		},
	});
	patch(Element.prototype, "clientHeight", {
		get(this: Element) {
			return heightOf(this);
		},
	});
	patch(Element.prototype, "clientWidth", { get: () => VIEW_WIDTH });
	patch(Element.prototype, "scrollHeight", {
		get(this: Element) {
			return scrollHeightOf(this);
		},
	});
	patch(Element.prototype, "scrollTop", {
		get(this: Element) {
			return Math.min(offsets.get(this) ?? 0, maxTop(this));
		},
		set(this: Element, v: number) {
			offsets.set(this, Math.max(0, Math.min(v, maxTop(this))));
		},
	});
	patch(Element.prototype, "scrollTo", {
		writable: true,
		value(this: Element, o?: ScrollToOptions) {
			if (o?.top !== undefined) this.scrollTop = o.top;
		},
	});
	patch(Element.prototype, "getBoundingClientRect", {
		writable: true,
		value(this: Element) {
			const row = this.closest<HTMLElement>("[data-index]");
			const view = row?.closest("[data-testid=transcript]");
			if (!row || !view) return new DOMRect(0, 0, 0, 0);
			const y = Number.parseFloat(row.style.top) - view.scrollTop;
			return new DOMRect(0, y, VIEW_WIDTH, heightOf(row));
		},
	});
	return {
		settle,
		restore: () => {
			for (const f of undo.reverse()) f();
			observers.clear();
		},
	};
}

/** 主人用滚轮翻到 `top`。 */
export function userScrollTo(top: number) {
	const el = screen.getByTestId("transcript");
	fireEvent.wheel(el, { deltaY: top < el.scrollTop ? -120 : 120 });
	el.scrollTop = top;
	settle();
}

/** 元素顶边在视口里的位置（阅读锚点的度量）。 */
export function viewportTop(selector: string): number {
	const el = screen
		.getByTestId("transcript")
		.querySelector<HTMLElement>(selector);
	if (!el) throw new Error(`转录里没有 ${selector}`);
	return el.getBoundingClientRect().top;
}
