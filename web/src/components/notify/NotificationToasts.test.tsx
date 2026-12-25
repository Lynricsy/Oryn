import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it } from "vitest";
import i18n from "../../i18n";
import { notificationsStore } from "../../state/notifications";
import { Popover } from "../ui/PickerPopover";
import { Menu, Select } from "../ui/primitives";
import { NotificationToasts } from "./NotificationToasts";

beforeEach(() => {
	notificationsStore.setState({
		toasts: [
			{
				id: "ntf_1",
				kind: "done",
				title: "别的线程",
				body: "完成了",
				url: "/t/T-x",
				createdAt: 0,
				deliveries: [],
			},
		],
	});
});
afterEach(() => {
	cleanup();
	notificationsStore.setState({ toasts: [] });
});

const press = (el: Element) => {
	fireEvent.pointerDown(el);
	// 浏览器里按下鼠标会把焦点移过去，除非被拦下
	if (fireEvent.mouseDown(el) && el instanceof HTMLElement) el.focus();
	fireEvent.click(el);
};
const closeToast = () => {
	press(screen.getByRole("button", { name: i18n.t("common.close") }));
	expect(notificationsStore.getState().toasts).toHaveLength(0);
};

it("菜单开着时关掉通知横幅：菜单留着，点别处才关", () => {
	render(
		<MemoryRouter>
			<Menu
				trigger={(p) => (
					<button type="button" {...p}>
						视图
					</button>
				)}
				items={[{ key: "a", label: "文件", onSelect() {} }]}
			/>
			<p>别处</p>
			<NotificationToasts />
		</MemoryRouter>,
	);
	press(screen.getByRole("button", { name: "视图" }));
	closeToast();
	expect(screen.getByRole("menuitem", { name: "文件" })).toBeInTheDocument();
	press(screen.getByText("别处"));
	expect(screen.queryByRole("menuitem")).toBeNull();
});

it("菜单开着时点横幅正文跳走：菜单收起，不留在别的页面上", () => {
	render(
		<MemoryRouter>
			<Menu
				trigger={(p) => (
					<button type="button" {...p}>
						视图
					</button>
				)}
				items={[{ key: "a", label: "文件", onSelect() {} }]}
			/>
			<NotificationToasts />
		</MemoryRouter>,
	);
	press(screen.getByRole("button", { name: "视图" }));
	press(screen.getByText("完成了"));
	expect(screen.queryByRole("menuitem")).toBeNull();
});

it("下拉与选项弹层同样不因关掉横幅而收起", () => {
	let closed = 0;
	render(
		<MemoryRouter>
			<Select
				aria-label="模型"
				value="a"
				onChange={() => undefined}
				options={[
					{ value: "a", label: "甲" },
					{ value: "b", label: "乙" },
				]}
			/>
			<Popover onClose={() => closed++}>选项</Popover>
			<NotificationToasts />
		</MemoryRouter>,
	);
	press(screen.getByRole("combobox", { name: "模型" }));
	closed = 0;
	const focused = document.activeElement;
	closeToast();
	expect(document.activeElement).toBe(focused);
	expect(screen.getByRole("option", { name: "乙" })).toBeInTheDocument();
	expect(closed).toBe(0);
});
