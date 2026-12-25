/**
 * 手机页头骨架右边的图标钮：iOS 壳收工具胶囊时交给原生（网页那份藏起来），点原生钮走最新的回调或链接；
 * 旧壳与浏览器仍由网页画；同一页的另一份页头（不登记的）不往原生写任何东西。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type * as NativeHeaderModule from "../../lib/native-header";
import { type HeaderParts, NativeHeaderContext } from "../../lib/native-header";
import { CompactHeader, type HeaderTool } from "./CompactHeader";

const nh = vi.hoisted(() => ({
	hero: true,
	parts: new Map<string, unknown>(),
}));

vi.mock("../../lib/native-header", async (orig) => {
	// vi.mock 的工厂被提升到所有 import 之前，只能在这里取 React
	const { useEffect } = await import("react");
	return {
		...(await orig<typeof NativeHeaderModule>()),
		useNativeHeaderActive: () => true,
		useNativeHeaderAvailable: () => true,
		useNativeHeroAvailable: () => nh.hero,
		useNativeHeaderPart: (part: string, value: unknown, on = true) => {
			useEffect(() => {
				if (on) nh.parts.set(part, value);
			});
		},
		useSlotFrame: (_ref: unknown, on = true) =>
			on ? { x: 0, y: 0, width: 44, height: 44 } : null,
		useHeaderTheme: () => null,
		useHeaderCover: () => undefined,
	};
});

function mount(tools: HeaderTool[], registers = true) {
	return render(
		<NativeHeaderContext.Provider value={registers}>
			<MemoryRouter initialEntries={["/"]}>
				<Routes>
					<Route
						path="/"
						element={
							<CompactHeader
								id="x"
								testId="header"
								titleTestId="title"
								veil={78}
								title="标题"
								tools={tools}
							/>
						}
					/>
					<Route path="/t/T-1" element={<p>线程页</p>} />
				</Routes>
			</MemoryRouter>
		</NativeHeaderContext.Provider>,
	);
}

const tools = () => nh.parts.get("tools") as HeaderParts["tools"];

beforeEach(() => {
	nh.hero = true;
	nh.parts.clear();
});

describe("CompactHeader 的右侧图标钮", () => {
	it("原生接管：登记带 SF Symbol 的钮，网页那份不再可聚焦；点原生钮跳到链接", () => {
		mount([{ id: "thread", icon: "reply", label: "回去", to: "/t/T-1" }]);
		expect(tools().items).toEqual([
			{ id: "thread", symbol: "arrow.uturn.left", label: "回去" },
		]);
		expect(screen.queryByRole("link", { name: "回去" })).toBeNull();
		act(() => tools().onTap("thread"));
		expect(screen.getByText("线程页")).toBeInTheDocument();
	});

	it("旧壳不收工具胶囊：网页仍画可点的钮", () => {
		nh.hero = false;
		const onSelect = vi.fn();
		mount([{ id: "board", icon: "fileText", label: "白板", onSelect }]);
		expect(tools()).toBeUndefined();
		fireEvent.click(screen.getByRole("button", { name: "白板" }));
		expect(onSelect).toHaveBeenCalledOnce();
	});

	it("不登记的那份（同一页的另一个视图）不往原生写", () => {
		mount([{ id: "a", icon: "list", label: "线程" }], false);
		expect(nh.parts.size).toBe(0);
		expect(screen.getByRole("button", { name: "线程" })).toBeEnabled();
	});
});
