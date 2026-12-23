/** 刷新、关页面前只在真的会丢内容时询问；弹窗没有自己的确认时，写了长内容先问再关；只在内存的草稿换页后还在。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { ConfirmHost } from "../components/ui/ConfirmHost";
import { Dialog } from "../components/ui/primitives";
import { clearKeptDrafts, useKeptDraft } from "../state/kept-drafts";
import { dropQueueEdit, putQueueEdit } from "../state/queue-edits";
import { installEditTracking, useUnsaved } from "./leave-page";

let off: () => void;
beforeEach(() => {
	vi.stubGlobal("fetch", async () => Response.json({}));
	off = installEditTracking();
});
afterEach(() => {
	off();
	clearKeptDrafts();
	vi.unstubAllGlobals();
});

const asks = () => {
	const e = new Event("beforeunload", { cancelable: true });
	window.dispatchEvent(e);
	return e.defaultPrevented;
};
const LONG = "写了很久的一段话";

function Field({ label, from = "" }: { label: string; from?: string }) {
	const [v, set] = useState(from);
	return (
		<textarea
			aria-label={label}
			value={v}
			onChange={(e) => set(e.target.value)}
		/>
	);
}
function Line({ label }: { label: string }) {
	const [v, set] = useState("");
	return (
		<input aria-label={label} value={v} onChange={(e) => set(e.target.value)} />
	);
}
function Form({ dirty }: { dirty: boolean }) {
	useUnsaved(dirty);
	return null;
}
function Box({ id }: { id: string }) {
	const [v, set] = useKeptDraft(`room:${id}`, "");
	return (
		<>
			<textarea
				aria-label="发言"
				data-draft-kept=""
				value={v}
				onChange={(e) => set(e.target.value)}
			/>
			<button
				type="button"
				onClick={() => set((now) => (now === LONG ? "" : now))}
			>
				发出
			</button>
		</>
	);
}
function write(label: string, value: string) {
	const el = screen.getByLabelText(label);
	act(() => el.focus());
	fireEvent.input(el, { target: { value } });
}

it("刷新前询问：改过才问，改回原样、存成功之后不问", async () => {
	render(<Field label="正文" from="原文" />);
	expect(asks()).toBe(false);
	write("正文", LONG);
	expect(asks()).toBe(true);
	write("正文", "原文");
	expect(asks()).toBe(false);
	write("正文", LONG);
	await act(async () => {
		await api.PUT("/api/v1/settings/git-identity", {
			body: { name: LONG, email: "a@b.co" },
		});
	});
	expect(asks()).toBe(false);
	write("正文", `${LONG}，又写了一段`);
	expect(asks()).toBe(true);
});

it("刷新前询问：单个短字段与勾选不问，两个以上字段问；登记过没保存的表单问", () => {
	const { rerender } = render(
		<>
			<Line label="甲" />
			<Line label="乙" />
			<input type="checkbox" aria-label="开关" />
		</>,
	);
	fireEvent.click(screen.getByLabelText("开关"));
	write("甲", "过滤词");
	expect(asks()).toBe(false);
	write("乙", "第二项");
	expect(asks()).toBe(true);
	rerender(<Form dirty />);
	expect(asks()).toBe(true);
	rerender(<Form dirty={false} />);
	expect(asks()).toBe(false);
});

function Modal({
	children,
	onClose,
	unsaved,
}: {
	children: ReactNode;
	onClose: () => void;
	unsaved?: boolean;
}) {
	return (
		<>
			<Dialog
				open
				title="编辑"
				onClose={onClose}
				{...(unsaved === undefined ? {} : { unsaved })}
			>
				{children}
			</Dialog>
			<ConfirmHost />
		</>
	);
}

it.each([
	["Esc", () => fireEvent.keyDown(window, { key: "Escape" })],
	[
		"关闭按钮或遮罩",
		() => {
			const close = screen.getAllByRole("button", { name: "关闭" })[0];
			if (close) fireEvent.click(close);
		},
	],
])("弹窗写了长内容，%s 先确认：取消后原文还在，确认才关", async (_, close) => {
	const onClose = vi.fn();
	render(
		<Modal onClose={onClose}>
			<Field label="说明" />
		</Modal>,
	);
	write("说明", LONG);
	close();
	expect(onClose).not.toHaveBeenCalled();
	await act(async () => fireEvent.click(screen.getByTestId("confirm-cancel")));
	expect(screen.getByLabelText("说明")).toHaveValue(LONG);
	close();
	await act(async () => fireEvent.click(screen.getByTestId("confirm-ok")));
	expect(onClose).toHaveBeenCalledOnce();
});

it("弹窗没动过、只改了一个短字段、或调用方自己确认时直接关", () => {
	const onClose = vi.fn();
	const { unmount } = render(
		<Modal onClose={onClose}>
			<Line label="名称" />
		</Modal>,
	);
	fireEvent.keyDown(window, { key: "Escape" });
	expect(onClose).toHaveBeenCalledTimes(1);
	write("名称", "新名字");
	fireEvent.keyDown(window, { key: "Escape" });
	expect(onClose).toHaveBeenCalledTimes(2);
	unmount();
	render(
		<Modal onClose={onClose} unsaved>
			<Field label="说明" />
		</Modal>,
	);
	write("说明", LONG);
	fireEvent.keyDown(window, { key: "Escape" });
	expect(onClose).toHaveBeenCalledTimes(3);
});

it("只在内存的草稿：卸载后回来还在，各对象互不相干；有内容时刷新先问，发出后不问；会话结束即清", () => {
	const first = render(<Box id="a" />);
	write("发言", LONG);
	first.unmount();
	expect(asks()).toBe(true);
	const other = render(<Box id="b" />);
	expect(screen.getByLabelText("发言")).toHaveValue("");
	other.unmount();
	render(<Box id="a" />);
	expect(screen.getByLabelText("发言")).toHaveValue(LONG);
	fireEvent.click(screen.getByText("发出"));
	expect(asks()).toBe(false);
	write("发言", LONG);
	act(clearKeptDrafts);
	expect(screen.getByLabelText("发言")).toHaveValue("");
	expect(asks()).toBe(false);
});

it("排队消息编辑到一半：改过才问，取消编辑后不问", () => {
	const edit = {
		queueId: "q1",
		base: "原文",
		from: "原文",
		text: "原文",
		saving: false,
	};
	putQueueEdit("T-1", edit);
	expect(asks()).toBe(false);
	putQueueEdit("T-1", { ...edit, text: LONG });
	expect(asks()).toBe(true);
	dropQueueEdit("T-1", edit);
	expect(asks()).toBe(false);
});
