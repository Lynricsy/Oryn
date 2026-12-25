/** 公共按钮：忙碌时拦下点击、不丢焦点；带原因的不能点按钮，点按与聚焦都看得到原因。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { Button } from "./primitives";

describe("Button", () => {
	it("忙碌时点击与回车提交都不生效，焦点留在按钮上", () => {
		const onClick = vi.fn();
		const onSubmit = vi.fn((e: React.FormEvent) => e.preventDefault());
		const ui = (busy: boolean) => (
			<form onSubmit={onSubmit}>
				<Button type="submit" busy={busy} onClick={onClick}>
					保存
				</Button>
			</form>
		);
		const { rerender } = render(ui(false));
		const button = screen.getByRole("button", { name: "保存" });
		button.focus();
		fireEvent.click(button);
		expect(onSubmit).toHaveBeenCalledTimes(1);
		rerender(ui(true));
		expect(button).toHaveFocus();
		expect(button).toHaveAttribute("aria-busy", "true");
		fireEvent.click(button);
		expect(onClick).toHaveBeenCalledTimes(1);
		expect(onSubmit).toHaveBeenCalledTimes(1);
	});

	it("不能点又带原因：点按时显示原因，不触发操作；能点了就照常", () => {
		const onClick = vi.fn();
		const ui = (disabled: boolean) => (
			<Button disabled={disabled} disabledReason="先填名称" onClick={onClick}>
				创建
			</Button>
		);
		const { rerender } = render(ui(true));
		const button = screen.getByRole("button", { name: "创建" });
		expect(button).toHaveAttribute("aria-disabled", "true");
		fireEvent.click(button);
		expect(onClick).not.toHaveBeenCalled();
		expect(screen.getByText("先填名称")).toBeInTheDocument();
		// iOS 点按钮不给焦点：点到别处也要收起
		fireEvent.pointerDown(document.body);
		expect(screen.queryByText("先填名称")).toBeNull();
		rerender(ui(false));
		fireEvent.click(button);
		expect(onClick).toHaveBeenCalledTimes(1);
	});
});

describe("共用一个进行中标记的按钮（pending）", () => {
	it("被点的那个转圈，其余变灰；结束后都恢复", () => {
		const ui = (pending: boolean) => (
			<>
				<Button pending={pending}>允许</Button>
				<Button pending={pending}>拒绝</Button>
			</>
		);
		const { rerender } = render(ui(false));
		const [allow, deny] = screen.getAllByRole("button");
		fireEvent.click(allow as HTMLElement);
		fireEvent.click(deny as HTMLElement);
		rerender(ui(true));
		expect(deny).toHaveAttribute("aria-busy", "true");
		expect(allow).not.toHaveAttribute("aria-busy");
		expect(allow).toBeDisabled();
		rerender(ui(false));
		expect(allow).toBeEnabled();
		expect(deny).not.toHaveAttribute("aria-busy");
		// 下一次不是点按钮引起的：谁都不转圈
		rerender(ui(true));
		expect(deny).not.toHaveAttribute("aria-busy");
		expect(deny).toBeDisabled();
	});
});
