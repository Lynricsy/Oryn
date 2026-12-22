/** 弹窗开着时的提示栏：点得到、Tab 走得到、不关弹窗；带操作的提示不因计时消失；换页的操作先确认。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { confirmStore } from "../../lib/confirm";
import {
	ACTION_TOAST_MS,
	dismissToast,
	showToast,
	toastsStore,
} from "../../state/toasts";
import { answerConfirm } from "../../test/confirm";
import { ConfirmHost } from "./ConfirmHost";
import { Dialog } from "./primitives";
import { ToastLayer } from "./ToastLayer";
import { Toasts } from "./Toasts";

function Page({ children }: { children?: ReactNode }) {
	const [open, setOpen] = useState(true);
	return (
		<MemoryRouter>
			<button type="button">背景</button>
			<Dialog
				open={open}
				onClose={() => setOpen(false)}
				title="编辑"
				footer={<button type="button">保存</button>}
			>
				<input aria-label="名称" />
			</Dialog>
			{children}
			<ConfirmHost />
			<ToastLayer id="toast-layer-actions">
				<Toasts />
			</ToastLayer>
		</MemoryRouter>
	);
}
const toasts = () => toastsStore.getState().toasts.map((x) => x.id);
const button = (name: string) => screen.getByRole("button", { name });
const tab = (shiftKey = false) =>
	fireEvent.keyDown(document.activeElement as Element, {
		key: "Tab",
		shiftKey,
	});

beforeEach(() => vi.useFakeTimers());
afterEach(() => {
	for (const id of toasts()) dismissToast(id);
	vi.useRealTimers();
});

describe("弹窗开着时的提示栏", () => {
	it("提示不 inert、背景仍 inert；点操作只执行它，弹窗与输入都在，焦点回到输入框", () => {
		render(<Page />);
		const run = vi.fn();
		const input = screen.getByLabelText("名称");
		fireEvent.change(input, { target: { value: "写到一半" } });
		act(() => input.focus());
		act(() => {
			showToast({ id: "a", text: "已归档", action: { label: "撤销", run } });
		});
		const undo = button("撤销");
		expect(undo.closest("[inert]")).toBeNull();
		expect(screen.getByText("背景").closest("[inert]")).not.toBeNull();
		act(() => undo.focus());
		fireEvent.click(undo);
		expect(run).toHaveBeenCalledOnce();
		expect(screen.getByLabelText("名称")).toHaveValue("写到一半");
		expect(input).toHaveFocus();
	});

	it("Tab 从弹窗走到提示、再走回弹窗；Shift+Tab 反向；读屏经 aria-owns 到达", () => {
		render(<Page />);
		act(() => {
			showToast({ id: "a", text: "x", action: { label: "撤销", run() {} } });
		});
		act(() => button("保存").focus());
		tab();
		expect(button("撤销")).toHaveFocus();
		tab(true);
		expect(button("保存")).toHaveFocus();
		const close = screen
			.getByTestId("action-toast")
			.querySelector("button:last-child") as HTMLElement;
		act(() => close.focus());
		tab();
		const dialog = screen.getByRole("dialog");
		expect(dialog).toContainElement(document.activeElement as HTMLElement);
		expect(
			document
				.getElementById(dialog.getAttribute("aria-owns") ?? "")
				?.contains(close),
		).toBe(true);
	});

	it("带操作的提示在弹窗关闭前不消失，关闭后重新计时；不带操作的照常消失", () => {
		render(<Page />);
		act(() => {
			showToast({
				id: "a",
				text: "打开？",
				action: { label: "打开", run() {} },
			});
			showToast({ id: "b", text: "已保存" });
		});
		act(() => vi.advanceTimersByTime(ACTION_TOAST_MS * 5));
		expect(toasts()).toEqual(["a"]);
		fireEvent.keyDown(screen.getByLabelText("名称"), { key: "Escape" });
		expect(screen.queryByRole("dialog")).toBeNull();
		act(() => vi.advanceTimersByTime(ACTION_TOAST_MS - 1));
		expect(toasts()).toEqual(["a"]);
		act(() => vi.advanceTimersByTime(1));
		expect(toasts()).toEqual([]);
	});

	it("提示太多时先挤掉不带操作的", () => {
		showToast({ id: "a", text: "打开？", action: { label: "打开", run() {} } });
		for (const id of ["b", "c", "d", "e", "f"]) showToast({ id, text: id });
		expect(toasts()).toEqual(["a", "d", "e", "f"]);
	});

	it("会换页的操作先确认：取消则不执行、提示和弹窗都留着，确认才执行", async () => {
		render(<Page />);
		const run = vi.fn();
		act(() => {
			showToast({
				id: "a",
				text: "x",
				action: { label: "打开", run, leaves: true },
			});
		});
		vi.useRealTimers();
		fireEvent.click(button("打开"));
		expect(run).not.toHaveBeenCalled();
		expect((await answerConfirm(false)).title).toBe(
			i18n.t("uiOpen.leaveTitle"),
		);
		expect(toasts()).toEqual(["a"]);
		expect(screen.getByLabelText("名称")).toBeInTheDocument();
		fireEvent.click(button("打开"));
		await answerConfirm(true);
		expect(run).toHaveBeenCalledOnce();
		expect(confirmStore.getState().pending).toBeNull();
	});
});
