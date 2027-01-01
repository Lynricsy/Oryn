/** 操作面板：开关就地拨、要先确认的才执行、点不动的说得出原因；菜单里方向键走得到每一项。 */
import {
	act,
	cleanup,
	fireEvent,
	render,
	screen,
} from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { ActionPanel, ActionSheet, type PanelAction } from "./ActionPanel";
import { Menu } from "./primitives";

afterEach(cleanup);

const stop = (over: Partial<PanelAction> = {}): PanelAction => ({
	key: "stop",
	icon: "browser",
	label: "关闭浏览器",
	danger: true,
	confirm: { text: "打开的网页不会恢复", action: "关闭" },
	stay: true,
	...over,
});
const cancel = () =>
	screen.getByRole("button", { name: i18n.t("common.cancel") });

function Sheet() {
	const [open, setOpen] = useState(true);
	return (
		<ActionSheet open={open} onClose={() => setOpen(false)} title="重连">
			<p>内容</p>
		</ActionSheet>
	);
}

describe("ActionPanel", () => {
	it("要确认的一件：第一下只问，取消不执行、焦点回到原处；再点动作才执行一次", () => {
		const run = vi.fn();
		render(
			<ActionPanel
				testId="p"
				close={() => {}}
				tail={stop({ onSelect: run })}
			/>,
		);
		fireEvent.click(screen.getByTestId("p-stop"));
		expect(
			screen.getByRole("group", { name: "打开的网页不会恢复" }),
		).toBeInTheDocument();
		// 先停在「取消」上，连按两下回车不会误关
		expect(cancel()).toHaveFocus();
		fireEvent.click(cancel());
		expect(run).not.toHaveBeenCalled();
		expect(screen.getByTestId("p-stop")).toHaveFocus();
		fireEvent.click(screen.getByTestId("p-stop"));
		fireEvent.click(screen.getByTestId("p-stop-confirm"));
		expect(run).toHaveBeenCalledTimes(1);
	});

	it("等着确认时它自己已经关掉：不再问，之后又能关时也从头问起", () => {
		const { rerender } = render(
			<ActionPanel testId="p" close={() => {}} tail={stop()} />,
		);
		fireEvent.click(screen.getByTestId("p-stop"));
		rerender(
			<ActionPanel
				testId="p"
				close={() => {}}
				tail={stop({ label: "启动浏览器", confirm: undefined, danger: false })}
			/>,
		);
		expect(screen.getByTestId("p-stop")).toHaveTextContent("启动浏览器");
		rerender(<ActionPanel testId="p" close={() => {}} tail={stop()} />);
		expect(screen.queryByTestId("p-stop-confirm")).toBeNull();
	});

	it("点不动的开关：不执行，贴着它说原因，过一会儿自己收起", () => {
		vi.useFakeTimers();
		const set = vi.fn();
		render(
			<ActionPanel
				testId="p"
				close={() => {}}
				tiles={[
					{
						key: "watch",
						icon: "eye",
						label: "仅观看",
						on: true,
						why: "先点「我来登录」才能改",
						onSelect: set,
					},
				]}
			/>,
		);
		const tile = screen.getByRole("switch", { name: "仅观看" });
		expect(tile).toBeChecked();
		expect(tile).toHaveAccessibleDescription("先点「我来登录」才能改");
		fireEvent.click(tile);
		expect(set).not.toHaveBeenCalled();
		expect(screen.getByRole("status")).toHaveTextContent(
			"先点「我来登录」才能改",
		);
		act(() => vi.advanceTimersByTime(3000));
		expect(screen.queryByRole("status")).toBeNull();
		vi.useRealTimers();
	});

	it("忙着时再点不重复执行", () => {
		const run = vi.fn();
		render(
			<ActionPanel
				testId="p"
				close={() => {}}
				tail={stop({ confirm: undefined, busy: true, onSelect: run })}
			/>,
		);
		fireEvent.click(screen.getByTestId("p-stop"));
		expect(run).not.toHaveBeenCalled();
		expect(screen.getByTestId("p-stop")).toHaveAttribute("aria-busy", "true");
	});

	it("放进菜单：方向键走得到每一项（含点不动的），离开的一项先关菜单、焦点还给触发钮", () => {
		const copy = vi.fn();
		render(
			<Menu
				trigger={(p) => (
					<button type="button" {...p}>
						更多
					</button>
				)}
				panel={(close) => (
					<ActionPanel
						menu
						testId="m"
						close={close}
						tiles={[
							{
								key: "copy",
								icon: "clipboard",
								label: "剪贴板",
								onSelect: copy,
							},
							{ key: "full", icon: "maximize", label: "全屏", disabled: true },
						]}
						groups={[
							[
								{
									key: "watch",
									icon: "eye",
									label: "仅观看",
									on: false,
									why: "先点「接管」才能改",
								},
							],
						]}
						tail={stop()}
					/>
				)}
			/>,
		);
		const trigger = screen.getByRole("button", { name: "更多" });
		fireEvent.click(trigger);
		const menu = screen.getByRole("menu");
		const down = () =>
			fireEvent.keyDown(document.activeElement ?? menu, { key: "ArrowDown" });
		fireEvent.keyDown(menu, { key: "ArrowDown" });
		expect(screen.getByRole("menuitem", { name: "剪贴板" })).toHaveFocus();
		down();
		expect(
			screen.getByRole("menuitemcheckbox", { name: "仅观看" }),
		).toHaveFocus();
		down();
		expect(screen.getByRole("menuitem", { name: "关闭浏览器" })).toHaveFocus();
		fireEvent.click(screen.getByRole("menuitem", { name: "剪贴板" }));
		expect(copy).toHaveBeenCalledTimes(1);
		expect(screen.queryByRole("menu")).toBeNull();
		expect(trigger).toHaveFocus();
	});
});

describe("ActionSheet", () => {
	it("按住标题往下拖一段就收起；拖一点点松手还在，按 × 不算拖", () => {
		render(<Sheet />);
		const head = screen.getByRole("heading", { name: "重连" });
		const drag = (to: number) => {
			fireEvent.pointerDown(head, { clientY: 100 });
			fireEvent.pointerMove(head, { clientY: to });
			fireEvent.pointerUp(head, { clientY: to });
		};
		drag(130);
		expect(screen.getByRole("dialog", { name: "重连" })).toBeInTheDocument();
		drag(220);
		expect(screen.queryByRole("dialog")).toBeNull();
	});
});
