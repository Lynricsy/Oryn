/** 文件编辑器与离开确认：多行内容保存成功后不再问；保存进行中、保存失败、保存后又改动都仍要问。 */
import { EditorView } from "@codemirror/view";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { FileEntry, FileSource } from "../../lib/file-source";
import { installEditTracking, needsLeaveConfirm } from "../../lib/leave-page";
import { FileViewer } from "./FileViewer";

let off: () => void;
let settle: { ok: () => void; fail: () => void };
beforeEach(() => {
	off = installEditTracking();
});
afterEach(() => off());

const entry: FileEntry = {
	path: "config.yml",
	name: "config.yml",
	type: "file",
	size: 12,
	mtime: 0,
	mode: 420,
	text: true,
} as FileEntry;
const source = {
	id: "leave-confirm",
	caps: { mkdir: false, rename: false, upload: false, download: true },
	stat: async () => entry,
	readText: async () => ({ text: "a: 1\nb: 2\n", truncated: false }),
	write: () =>
		new Promise<FileEntry>((resolve, reject) => {
			settle = {
				ok: () => resolve(entry),
				fail: () => reject(new Error("写入失败")),
			};
		}),
} as unknown as FileSource;

/** 真的改编辑器内容，并像浏览器那样发出 input 事件 */
function type(text: string) {
	const el = document.querySelector<HTMLElement>(".cm-content");
	const view = el && EditorView.findFromDOM(el);
	if (!el || !view) throw new Error("编辑器没加载");
	act(() => view.dispatch({ changes: { from: 0, insert: text } }));
	fireEvent.input(el);
}
const save = () =>
	fireEvent.click(screen.getByRole("button", { name: "保存" }));

it("保存在途时把内容改回原文：写完之前仍要问，写完不问", async () => {
	render(<FileViewer source={source} path="undo.yml" />);
	await waitFor(
		() => expect(document.querySelector(".cm-content")).not.toBeNull(),
		{ timeout: 5000 },
	);
	const added = "c: 3\n";
	type(added);
	save();
	const el = document.querySelector<HTMLElement>(".cm-content") as HTMLElement;
	act(() =>
		EditorView.findFromDOM(el)?.dispatch({
			changes: { from: 0, to: added.length, insert: "" },
		}),
	);
	fireEvent.input(el);
	expect(needsLeaveConfirm()).toBe(true);
	await act(async () => settle.ok());
	await waitFor(() => expect(needsLeaveConfirm()).toBe(false));
}, 15_000);

it("只在确实有未保存内容时问", async () => {
	render(<FileViewer source={source} path="config.yml" />);
	await waitFor(
		() => expect(document.querySelector(".cm-content")).not.toBeNull(),
		{ timeout: 5000 },
	);
	expect(needsLeaveConfirm()).toBe(false);

	type("c: 3\nd: 4\n");
	expect(needsLeaveConfirm()).toBe(true);
	save();
	expect(needsLeaveConfirm()).toBe(true);
	await act(async () => settle.fail());
	expect(needsLeaveConfirm()).toBe(true);

	save();
	await act(async () => settle.ok());
	await waitFor(() => expect(needsLeaveConfirm()).toBe(false));

	// 保存在途时又改：存下的不是最新内容
	type("e: 5\n");
	save();
	type("f: 6\n");
	await act(async () => settle.ok());
	await vi.waitFor(() =>
		expect(screen.getByRole("button", { name: "保存" })).toBeEnabled(),
	);
	expect(needsLeaveConfirm()).toBe(true);
}, 15_000);
