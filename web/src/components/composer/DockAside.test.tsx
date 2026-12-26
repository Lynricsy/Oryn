import { fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { DockAside } from "./DockAside";

const Nothing = () => null;
function mount(props: {
	notices?: ReactNode;
	queue?: ReactNode;
	queued?: number;
	crowded?: boolean;
}) {
	return (
		<DockAside
			notices={props.notices}
			queue={props.queue}
			queued={props.queued ?? 0}
			crowded={props.crowded ?? false}
		/>
	);
}
const TWO = (
	<>
		<Nothing />
		<div role="alert">启动失败</div>
		<div role="status">对话已回退</div>
	</>
);
const notices = () => screen.getByTestId("dock-notices");

describe("输入框上方的提示与排队", () => {
	it("没有内容时不占地方", () => {
		render(mount({ notices: <Nothing />, queue: <Nothing /> }));
		expect(notices()).toHaveClass("hidden");
		expect(screen.queryByRole("button")).toBeNull();
	});

	it("几条提示：其余收成一句，点开都在，条数随提示增减", async () => {
		const { rerender } = render(mount({ notices: TWO }));
		const more = screen.getByRole("button", { name: "另有 1 条" });
		fireEvent.click(more);
		expect(more).toHaveAttribute("aria-expanded", "true");
		rerender(mount({ notices: <div role="status">对话已回退</div> }));
		await expect.poll(() => screen.queryByRole("button")).toBeNull();
	});

	it("有卡片等着回答：提示与排队合成一行，点开再铺开；只有一样时不合", () => {
		const queue = <div>排着的消息</div>;
		const { rerender } = render(
			mount({ notices: TWO, queue, queued: 3, crowded: true }),
		);
		const line = screen.getByTestId("dock-aside");
		expect(line).toHaveTextContent("2 条提示 · 有出错的 · 排队 3 条");
		expect(notices()).toHaveClass("hidden");
		expect(screen.getByText("排着的消息").parentElement).toHaveClass("hidden");
		fireEvent.click(line);
		expect(notices()).not.toHaveClass("hidden");
		expect(screen.getByText("排着的消息").parentElement).not.toHaveClass(
			"hidden",
		);
		rerender(mount({ notices: TWO, queue, queued: 3 }));
		expect(screen.queryByTestId("dock-aside")).toBeNull();
	});

	it("排队里有正在改的或没发出去的：不收进那一行", () => {
		render(
			mount({
				notices: TWO,
				queue: <div data-keep="">正在改的消息</div>,
				queued: 1,
				crowded: true,
			}),
		);
		expect(screen.queryByTestId("dock-aside")).toBeNull();
		expect(screen.getByText("正在改的消息").parentElement).not.toHaveClass(
			"hidden",
		);
	});

	it("收着的提示里有出错的：写出来；处理完再来新的，照旧先收着", async () => {
		const bad = <div role="alert">启动失败</div>;
		const plain = <div role="status">对话已回退</div>;
		const { rerender } = render(
			mount({
				notices: (
					<>
						{plain}
						{bad}
					</>
				),
			}),
		);
		const more = () => screen.queryByRole("button");
		expect(more()).toHaveTextContent("另有 1 条有出错的");
		fireEvent.click(more() as HTMLElement);
		rerender(mount({ notices: plain }));
		await expect.poll(more).toBeNull();
		rerender(mount({ notices: TWO }));
		await expect.poll(more).toHaveAttribute("aria-expanded", "false");
	});
});
