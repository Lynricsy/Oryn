import { act, fireEvent, render, screen } from "@testing-library/react";
import { useRef } from "react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useScrollMemory } from "./useScrollMemory";

let goto: ReturnType<typeof useNavigate>;

function Page() {
	const { pathname } = useLocation();
	const scroller = useRef<HTMLDivElement>(null);
	const content = useRef<HTMLDivElement>(null);
	goto = useNavigate();
	useScrollMemory(scroller, content, pathname);
	return (
		<div key={pathname} ref={scroller} data-testid="scroller">
			<div ref={content} />
		</div>
	);
}

const scroller = () => screen.getByTestId("scroller");
const scrollTo = (top: number) => {
	scroller().scrollTop = top;
	fireEvent.scroll(scroller());
};
const go = (to: string | number) =>
	act(async () => {
		await (typeof to === "number" ? goto(to) : goto(to));
	});

afterEach(() => vi.unstubAllGlobals());

describe("设置页的滚动位置", () => {
	it("点进新的一页从头看起；后退、返回上一级都回到原处", async () => {
		render(
			<MemoryRouter initialEntries={["/settings"]}>
				<Page />
			</MemoryRouter>,
		);
		scrollTo(420);
		await go("/settings/secrets");
		expect(scroller().scrollTop).toBe(0);
		scrollTo(300);
		await go(-1);
		expect(scroller().scrollTop).toBe(420);
		// 从目录再点进同一页：从头看起；没滚动就后退、前进，也不冒出上一次访问的位置
		await go("/settings/secrets");
		expect(scroller().scrollTop).toBe(0);
		await go(-1);
		await go(1);
		expect(scroller().scrollTop).toBe(0);
		// 页面上的返回键是一次新的导航
		await go("/settings");
		expect(scroller().scrollTop).toBe(420);
	});

	it("内容还没长出来时等它够高再滚到位；用户先动手就不再拉回", async () => {
		let grow: (() => void) | undefined;
		vi.stubGlobal(
			"ResizeObserver",
			class {
				#stopped = false;
				constructor(cb: () => void) {
					grow = () => !this.#stopped && cb();
				}
				observe() {}
				disconnect() {
					this.#stopped = true;
				}
			},
		);
		render(
			<MemoryRouter initialEntries={["/settings/a"]}>
				<Page />
			</MemoryRouter>,
		);
		scrollTo(500);
		let height = 0;
		const top = new WeakMap<Element, number>();
		const clamp = vi
			.spyOn(Element.prototype, "scrollTop", "set")
			.mockImplementation(function (this: Element, v: number) {
				top.set(this, Math.min(v, height));
			});
		const read = vi
			.spyOn(Element.prototype, "scrollTop", "get")
			.mockImplementation(function (this: Element) {
				return top.get(this) ?? 0;
			});
		try {
			await go("/settings/b");
			await go(-1);
			fireEvent.scroll(scroller());
			expect(scroller().scrollTop).toBe(0);
			height = 900;
			grow?.();
			expect(scroller().scrollTop).toBe(500);

			await go("/settings/b");
			height = 0;
			await go(-1);
			fireEvent.wheel(window);
			height = 900;
			grow?.();
			expect(scroller().scrollTop).toBe(0);
		} finally {
			clamp.mockRestore();
			read.mockRestore();
		}
	});
});
