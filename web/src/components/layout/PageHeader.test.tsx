/**
 * 列表类页面的公共页头：iOS 手机布局把标题、左钮、动作与菜单登记给原生，切页后不残留上一页的；
 * 没有原生页头的宿主仍是网页的一行。
 */
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type * as NativeHeaderModule from "../../lib/native-header";
import type { HeaderParts } from "../../lib/native-header";
import { uiStore } from "../../state/ui";
import { PageHeader, PageTop } from "./PageHeader";

const nh = vi.hoisted(() => ({
	available: true,
	parts: new Map<string, unknown>(),
}));

vi.mock("../../lib/native-header", async (orig) => {
	// vi.mock 的工厂被提升到所有 import 之前，只能在这里取 React
	const { useEffect } = await import("react");
	return {
		...(await orig<typeof NativeHeaderModule>()),
		useNativeHeaderActive: () => nh.available,
		useNativeHeaderAvailable: () => nh.available,
		useNativeHeroAvailable: () => nh.available,
		useNativeHeaderPart: (part: string, value: unknown, on = true) => {
			useEffect(() => {
				if (on) nh.parts.set(part, value);
			});
			useEffect(
				() => (on ? () => void nh.parts.delete(part) : undefined),
				[part, on],
			);
		},
		useSlotFrame: (_ref: unknown, on = true) =>
			on ? { x: 0, y: 0, width: 44, height: 44 } : null,
		useHeaderTheme: () => null,
		useHeaderCover: () => undefined,
	};
});

function ListPage() {
	const navigate = useNavigate();
	return (
		<main>
			<PageHeader
				icon="hardDrives"
				title="列表"
				actions={<button type="button">新建</button>}
				nav={{
					id: "page:list",
					tools: [
						{
							id: "new",
							icon: "plus",
							label: "新建",
							onSelect: () => navigate("/detail"),
						},
					],
					menu: [[{ key: "a", label: "项" }]],
				}}
			/>
			<PageTop>
				<p>分段</p>
			</PageTop>
		</main>
	);
}

function mount() {
	return render(
		<MemoryRouter initialEntries={["/"]}>
			<Routes>
				<Route path="/" element={<ListPage />} />
				<Route
					path="/detail"
					element={
						<PageHeader
							icon="hardDrives"
							title="详情"
							nav={{
								id: "detail",
								back: "/",
								menu: [[{ key: "b", label: "项" }]],
							}}
						/>
					}
				/>
			</Routes>
		</MemoryRouter>,
	);
}

const lead = () => nh.parts.get("lead") as HeaderParts["lead"];
const title = () => nh.parts.get("title") as HeaderParts["title"];
const tools = () => nh.parts.get("tools") as HeaderParts["tools"] | undefined;

describe("PageHeader", () => {
	const initialWidth = window.innerWidth;
	beforeEach(() => {
		window.innerWidth = 390;
		nh.available = true;
		nh.parts.clear();
	});
	afterEach(() => {
		window.innerWidth = initialWidth;
		uiStore.setState({ sidebarOpen: false });
	});

	it("iOS：顶层页左钮开侧栏；进详情变成返回，标题跟着换，上一页的动作不残留", () => {
		mount();
		expect(title().text).toBe("列表");
		expect(lead().back).toBe(false);
		act(() => lead().onTap());
		expect(uiStore.getState().sidebarOpen).toBe(true);

		act(() => tools()?.onTap("new"));
		expect(title().text).toBe("详情");
		expect(tools()?.items ?? []).toEqual([]);
		expect(lead().back).toBe(true);
		act(() => lead().onTap());
		expect(title().text).toBe("列表");
	});

	it("iOS：分段留在页面里，网页那行页头不出现；离开后外壳的安全区还回去", () => {
		const { container } = mount();
		expect(screen.getByText("分段")).toBeInTheDocument();
		expect(document.querySelector("header.border-b")).toBeNull();
		const main = container.querySelector("main") as HTMLElement;
		expect(main.dataset.safeBleed).toBe("");
		act(() => tools()?.onTap("new"));
		expect(main.dataset.safeBleed).toBeUndefined();
	});

	it("浏览器：仍是网页页头，不登记原生，分段不重复显示", () => {
		nh.available = false;
		mount();
		expect(nh.parts.size).toBe(0);
		expect(screen.getByRole("heading", { name: "列表" })).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "新建" })).toBeInTheDocument();
		expect(screen.queryByText("分段")).toBeNull();
	});
});
