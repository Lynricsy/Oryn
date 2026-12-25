import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import { Option, Popover } from "../components/ui/PickerPopover";
import { Menu } from "../components/ui/primitives";
import { focusKeys } from "./roving";

const press = (key: string) =>
	fireEvent.keyDown(document.activeElement ?? document.body, { key });
const focused = () => document.activeElement?.textContent;

function Demo() {
	const [open, setOpen] = useState(false);
	const [at, setAt] = useState("二");
	return (
		<div>
			<button type="button" onClick={() => setOpen(true)}>
				打开
			</button>
			{open && (
				<Popover onClose={() => setOpen(false)}>
					{["一", "二", "三"].map((o) => (
						<Option
							key={o}
							selected={o === at}
							onClick={() => {
								setAt(o);
								setOpen(false);
							}}
						>
							{o}
						</Option>
					))}
				</Popover>
			)}
		</div>
	);
}

function Tabs() {
	const [at, setAt] = useState(0);
	return (
		<div role="tablist" onKeyDown={focusKeys}>
			{["甲", "乙"].map((n, i) => (
				<button
					key={n}
					type="button"
					role="tab"
					aria-selected={i === at}
					onClick={() => setAt(i)}
				>
					{n}
				</button>
			))}
			<input aria-label="改名" />
		</div>
	);
}

describe("方向键", () => {
	it("下拉菜单：↓ 进入并跳过禁用项，→ 进子菜单，← 返回，Esc 焦点回触发钮", () => {
		render(
			<Menu
				trigger={(p) => (
					<button type="button" {...p}>
						更多
					</button>
				)}
				items={[
					{ key: "a", label: "甲" },
					{ key: "b", label: "乙", disabled: true },
					{ key: "c", label: "丙", children: [{ key: "d", label: "丁" }] },
				]}
			/>,
		);
		const trigger = screen.getByRole("button", { name: "更多" });
		trigger.focus();
		fireEvent.click(trigger);
		press("Home");
		expect(focused()).toBe("甲");
		press("ArrowDown");
		expect(focused()).toBe("丙");
		press("ArrowDown");
		expect(focused()).toBe("甲");
		press("End");
		press("ArrowRight");
		expect(focused()).toBe("丁");
		press("ArrowLeft");
		expect(focused()).toBe("甲");
		press("Escape");
		expect(screen.queryByRole("menu")).toBeNull();
		expect(trigger).toHaveFocus();
	});

	it("选项弹层：打开时焦点在选中项，上下移动，选完焦点回到打开它的按钮", () => {
		render(<Demo />);
		const opener = screen.getByRole("button", { name: "打开" });
		opener.focus();
		fireEvent.click(opener);
		expect(focused()).toBe("二");
		expect(document.activeElement).toHaveAttribute("aria-pressed", "true");
		press("ArrowDown");
		expect(focused()).toBe("三");
		fireEvent.click(document.activeElement as Element);
		expect(opener).toHaveFocus();
	});

	it("标签页：方向键只移动焦点、不切换；组合键与标签里的输入框不受影响", () => {
		render(<Tabs />);
		screen.getByRole("tab", { name: "甲" }).focus();
		press("ArrowRight");
		const second = screen.getByRole("tab", { name: "乙" });
		expect(second).toHaveFocus();
		expect(second).toHaveAttribute("aria-selected", "false");
		fireEvent.keyDown(second, { key: "ArrowLeft", altKey: true });
		expect(second).toHaveFocus();
		screen.getByRole("textbox").focus();
		press("ArrowLeft");
		expect(screen.getByRole("textbox")).toHaveFocus();
	});
});
