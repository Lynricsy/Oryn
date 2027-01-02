import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Artifact } from "../../api/artifact-queries";
import { ApiError } from "../../api/client";
import i18n from "../../i18n";
import { closeContextMenu } from "../../lib/context-menu/store";
import {
	agentConfigSource,
	baseName,
	type FileEntry,
	type FileSource,
	parentPath,
} from "../../lib/file-source";
import { dismissToast, toastsStore } from "../../state/toasts";
import { answerConfirm } from "../../test/confirm";
import { ConfirmHost } from "../ui/ConfirmHost";
import { ContextMenuHost } from "../ui/ContextMenu";
import { draftStore } from "./drafts";
import { FileBrowser } from "./FileBrowser";

// 文件操作菜单走统一上下文菜单：每个用例都并列渲染它的宿主
beforeEach(() => {
	render(<ContextMenuHost />);
});
afterEach(() => {
	act(() => closeContextMenu());
});

// 编辑器换成 textarea：这里测浏览器的流程，CodeMirror 本身另有测试；
// Ctrl/⌘+S 照 CodeEditor 的 Mod-s 键位直接调 onSave（不经保存按钮）
vi.mock("../editor/CodeEditor", () => ({
	default: ({
		value,
		path,
		readOnly,
		onChange,
		onSave,
		jumpTo,
	}: {
		value: string;
		path: string;
		readOnly?: boolean;
		onChange?(v: string): void;
		onSave?(): void;
		jumpTo?: { line: number };
	}) => (
		<textarea
			aria-label={`editor:${path}`}
			data-jump={jumpTo?.line}
			value={value}
			readOnly={readOnly}
			onChange={(e) => onChange?.(e.target.value)}
			onKeyDown={(e) => {
				if (e.key === "s" && (e.ctrlKey || e.metaKey)) onSave?.();
			}}
		/>
	),
}));

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);

/** 内存文件来源：根 `/r`，etag = 版本号。 */
function memorySource() {
	const files = new Map<string, { text: string; v: number }>();
	const dirs = new Set<string>(["/r"]);
	const entryOf = (path: string): FileEntry => {
		const f = files.get(path);
		if (f)
			return {
				path,
				name: baseName(path),
				type: "file",
				size: f.text.length,
				mtime: f.v,
				mode: 420,
				etag: `"${f.v}"`,
				mime: "text/plain",
				text: true,
			};
		if (dirs.has(path))
			return {
				path,
				name: baseName(path),
				type: "dir",
				size: 0,
				mtime: 0,
				mode: 493,
			};
		throw new ApiError(404, "not_found", path);
	};
	const src: FileSource = {
		id: "mem",
		caps: {
			write: true,
			mkdir: true,
			rename: true,
			upload: true,
			download: false,
		},
		roots: async () => [{ label: "files.roots.workspace", path: "/r" }],
		list: async (dir) =>
			[...dirs, ...files.keys()]
				.filter((p) => p !== dir && parentPath(p) === dir)
				.sort()
				.map(entryOf),
		stat: async (p) => entryOf(p),
		readText: async (p) => {
			const f = files.get(p);
			if (!f) throw new ApiError(404, "not_found", p);
			return { text: f.text, etag: `"${f.v}"`, truncated: false };
		},
		readBlob: async (p) => new Blob([files.get(p)?.text ?? ""]),
		write: async (p, body, opts = {}) => {
			const cur = files.get(p);
			if (cur && opts.overwrite === false) throw new ApiError(409, "exists", p);
			if (opts.etag && (!cur || `"${cur.v}"` !== opts.etag))
				throw new ApiError(412, "modified", p);
			const text = typeof body === "string" ? body : await body.text();
			files.set(p, { text, v: (cur?.v ?? 0) + 1 });
			return entryOf(p);
		},
		mkdir: async (p) => {
			dirs.add(p);
		},
		rename: async (from, to) => {
			const f = files.get(from);
			if (!f) throw new ApiError(404, "not_found", from);
			files.delete(from);
			files.set(to, f);
		},
		remove: async (p) => {
			files.delete(p);
			dirs.delete(p);
		},
		downloadUrl: () => null,
	};
	return { src, files, dirs };
}

let mem: ReturnType<typeof memorySource>;

function setup() {
	render(<FileBrowser sources={[mem.src]} storageKey="test" />);
}

async function openMenu(name: string) {
	fireEvent.click(
		await screen.findByRole("button", {
			name: t("files.actions.more", { name }),
		}),
	);
	return screen.getByRole("menu");
}

/** 点「添加」里的一项 */
function add(key: string): void {
	fireEvent.click(screen.getByRole("button", { name: t("files.actions.add") }));
	fireEvent.click(screen.getByRole("menuitem", { name: t(key) }));
}

describe("FileBrowser", () => {
	beforeEach(() => {
		localStorage.clear();
		draftStore.setState({ drafts: {} });
		mem = memorySource();
		mem.files.set("/r/a.txt", { text: "alpha", v: 1 });
	});

	it("没有文件：说一句并给「上传」；有了文件就不显示", async () => {
		mem.files.clear();
		setup();
		expect(await screen.findByText(t("files.emptyRoot"))).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: t("files.actions.upload") }),
		).toBeInTheDocument();
		mem.files.set("/r/a.txt", { text: "alpha", v: 1 });
		add("files.actions.refresh");
		await screen.findByText("a.txt");
		expect(screen.queryByText(t("files.emptyRoot"))).toBeNull();
	});

	it("搜文件：没有仓库搜索的来源只筛已读到的目录；Esc 清空", async () => {
		mem.files.set("/r/b.txt", { text: "b", v: 1 });
		setup();
		await screen.findByText("a.txt");
		const box = screen.getByRole("searchbox");
		fireEvent.change(box, { target: { value: "B.T" } });
		expect(screen.queryByText("a.txt")).toBeNull();
		expect(screen.getByRole("treeitem")).toHaveAccessibleName("b.txt");
		fireEvent.keyDown(box, { key: "Escape" });
		expect(screen.getByText("a.txt")).toBeInTheDocument();
	});

	it("openFirst：没选过文件时打开根目录里第一个，选过的不被顶掉", async () => {
		mem.files.set("/r/b.txt", { text: "second", v: 1 });
		const open = () =>
			render(<FileBrowser sources={[mem.src]} storageKey="test" openFirst />);
		const view = open();
		await screen.findByLabelText("editor:/r/a.txt");
		fireEvent.click(screen.getByText("b.txt"));
		await screen.findByLabelText("editor:/r/b.txt");
		view.unmount();
		open();
		await screen.findByLabelText("editor:/r/b.txt");
		expect(screen.queryByLabelText("editor:/r/a.txt")).toBeNull();
	});

	it("openFirst：删掉正在看的第一个文件后改开下一个，不回到已删的", async () => {
		mem.files.set("/r/b.txt", { text: "second", v: 1 });
		const read = vi.spyOn(mem.src, "readText");
		render(<FileBrowser sources={[mem.src]} storageKey="test" openFirst />);
		await screen.findByLabelText("editor:/r/a.txt");
		read.mockClear();
		fireEvent.click(
			within(await openMenu("a.txt")).getByRole("menuitem", {
				name: t("files.actions.delete"),
			}),
		);
		await answerConfirm(true);
		await screen.findByLabelText("editor:/r/b.txt");
		expect(read.mock.calls.some(([p]) => p === "/r/a.txt")).toBe(false);
	});

	it("新建文件：写入空文件（overwrite=false）并在编辑器中打开", async () => {
		const write = vi.spyOn(mem.src, "write");
		setup();
		await screen.findByText("a.txt");
		add("files.actions.newFile");
		const dialog = screen.getByRole("dialog");
		fireEvent.change(within(dialog).getByRole("textbox"), {
			target: { value: "notes.md" },
		});
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("common.create") }),
		);
		// 查树项：文件已打开时查看器头部也会显示文件名
		expect(
			await screen.findByRole("treeitem", { name: "notes.md" }),
		).toBeInTheDocument();
		expect(write).toHaveBeenCalledWith("/r/notes.md", "", { overwrite: false });
		expect(await screen.findByLabelText("editor:/r/notes.md")).toHaveValue("");
		expect(screen.queryByRole("dialog")).toBeNull();
	});

	it("新建文件重名：显示 exists 错误，不覆盖已有内容", async () => {
		setup();
		await screen.findByText("a.txt");
		add("files.actions.newFile");
		const dialog = screen.getByRole("dialog");
		fireEvent.change(within(dialog).getByRole("textbox"), {
			target: { value: "a.txt" },
		});
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("common.create") }),
		);
		expect(await within(dialog).findByRole("alert")).toBeInTheDocument();
		expect(mem.files.get("/r/a.txt")?.text).toBe("alpha");
	});

	it("名称含 .. 时禁止提交", async () => {
		setup();
		await screen.findByText("a.txt");
		add("files.actions.newFolder");
		const dialog = screen.getByRole("dialog");
		fireEvent.change(within(dialog).getByRole("textbox"), {
			target: { value: "../x" },
		});
		expect(
			within(dialog).getByRole("button", { name: t("common.create") }),
		).toBeDisabled();
	});

	it("重命名：菜单 → 输入新名 → 树里只剩新名，已打开的文件跟随新路径", async () => {
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		await screen.findByLabelText("editor:/r/a.txt");
		const menu = await openMenu("a.txt");
		fireEvent.click(
			within(menu).getByRole("menuitem", { name: t("files.actions.rename") }),
		);
		const dialog = screen.getByRole("dialog");
		const input = within(dialog).getByRole("textbox");
		expect(input).toHaveValue("a.txt");
		fireEvent.change(input, { target: { value: "b.txt" } });
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("files.actions.rename") }),
		);
		expect(
			await screen.findByRole("treeitem", { name: "b.txt" }),
		).toBeInTheDocument();
		expect(screen.queryByRole("treeitem", { name: "a.txt" })).toBeNull();
		expect(mem.files.has("/r/b.txt")).toBe(true);
		expect(await screen.findByLabelText("editor:/r/b.txt")).toHaveValue(
			"alpha",
		);
	});

	it("删除：确认后删除并关闭已打开的文件；失败写在列表上方，文件还在", async () => {
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		await screen.findByLabelText("editor:/r/a.txt");
		const pickDelete = async () =>
			fireEvent.click(
				within(await openMenu("a.txt")).getByRole("menuitem", {
					name: t("files.actions.delete"),
				}),
			);
		const remove = vi
			.spyOn(mem.src, "remove")
			.mockRejectedValueOnce(new Error("磁盘只读"));
		await pickDelete();
		expect(remove).not.toHaveBeenCalled();
		expect(await answerConfirm(true)).toMatchObject({
			title: "删除文件「a.txt」？",
			danger: true,
		});
		expect(await screen.findByText(/磁盘只读/)).toBeInTheDocument();
		expect(mem.files.has("/r/a.txt")).toBe(true);

		await pickDelete();
		await answerConfirm(true);
		await waitFor(() => expect(screen.queryByText("a.txt")).toBeNull());
		expect(mem.files.has("/r/a.txt")).toBe(false);
		expect(screen.queryByLabelText("editor:/r/a.txt")).toBeNull();
		expect(screen.getByText(t("files.pick"))).toBeInTheDocument();
	});

	it("保存带 etag；被他人修改（412）→ 覆盖", async () => {
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		const editor = await screen.findByLabelText("editor:/r/a.txt");
		fireEvent.change(editor, { target: { value: "mine" } });
		mem.files.set("/r/a.txt", { text: "theirs", v: 7 });
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		const dialog = await screen.findByRole("dialog", {
			name: t("files.conflict.title"),
		});
		expect(mem.files.get("/r/a.txt")?.text).toBe("theirs");
		fireEvent.click(
			within(dialog).getByRole("button", {
				name: t("files.conflict.overwrite"),
			}),
		);
		await waitFor(() => expect(mem.files.get("/r/a.txt")?.text).toBe("mine"));
		expect(screen.queryByRole("dialog")).toBeNull();
		// 覆盖后拿到新 etag：再改再存不再冲突
		fireEvent.change(screen.getByLabelText("editor:/r/a.txt"), {
			target: { value: "mine 2" },
		});
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		await waitFor(() => expect(mem.files.get("/r/a.txt")?.text).toBe("mine 2"));
	});

	it("412 → 重新加载：丢弃草稿并显示最新内容", async () => {
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		fireEvent.change(await screen.findByLabelText("editor:/r/a.txt"), {
			target: { value: "mine" },
		});
		mem.files.set("/r/a.txt", { text: "theirs", v: 7 });
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		const dialog = await screen.findByRole("dialog", {
			name: t("files.conflict.title"),
		});
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("files.conflict.reload") }),
		);
		await waitFor(() =>
			expect(screen.getByLabelText("editor:/r/a.txt")).toHaveValue("theirs"),
		);
		expect(mem.files.get("/r/a.txt")?.text).toBe("theirs");
	});

	it("在途保存期间再按 Ctrl+S：不再发写请求，不弹冲突框（审查 WU2-05）", async () => {
		// 写请求停在闸门上，模拟第一笔保存还在途
		let release: () => void = () => {};
		const gate = new Promise<void>((r) => {
			release = r;
		});
		const write = mem.src.write;
		const etags: (string | undefined)[] = [];
		mem.src.write = async (p, body, opts = {}) => {
			etags.push(opts.etag);
			await gate;
			return write(p, body, opts);
		};
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		const editor = await screen.findByLabelText("editor:/r/a.txt");
		fireEvent.change(editor, { target: { value: "mine" } });
		fireEvent.keyDown(editor, { key: "s", ctrlKey: true });
		fireEvent.keyDown(editor, { key: "s", ctrlKey: true });
		await act(async () => {
			release();
			await gate;
		});
		await waitFor(() => expect(mem.files.get("/r/a.txt")?.text).toBe("mine"));
		expect(etags).toEqual(['"1"']);
		expect(
			screen.queryByRole("dialog", { name: t("files.conflict.title") }),
		).toBeNull();
	});

	it("上传重名：先 overwrite=false，收到 409 后询问，选「替换」再覆盖写入", async () => {
		const write = vi.spyOn(mem.src, "write");
		setup();
		await screen.findByText("a.txt");
		const input = screen.getByTestId("file-upload-input");
		fireEvent.change(input, {
			target: {
				files: [new File(["new bytes"], "a.txt"), new File(["c"], "c.txt")],
			},
		});
		const dialog = await screen.findByRole("dialog", {
			name: t("files.upload.conflictTitle"),
		});
		// 不冲突的文件照常写入；冲突的文件在作答前保持原样
		await waitFor(() => expect(mem.files.get("/r/c.txt")?.text).toBe("c"));
		expect(mem.files.get("/r/a.txt")?.text).toBe("alpha");
		fireEvent.click(
			within(dialog).getByRole("button", { name: t("files.upload.replace") }),
		);
		await waitFor(() =>
			expect(mem.files.get("/r/a.txt")?.text).toBe("new bytes"),
		);
		const aWrites = write.mock.calls.filter((c) => c[0] === "/r/a.txt");
		expect(aWrites.map((c) => c[2]?.overwrite)).toEqual([false, true]);
	});

	it("超过 512MiB 的文件在客户端直接拒绝，不发请求", async () => {
		const write = vi.spyOn(mem.src, "write");
		setup();
		await screen.findByText("a.txt");
		const huge = new File(["x"], "huge.bin");
		Object.defineProperty(huge, "size", { value: 512 * 1024 * 1024 + 1 });
		fireEvent.change(screen.getByTestId("file-upload-input"), {
			target: { files: [huge] },
		});
		expect(
			await screen.findByText(t("files.upload.status.rejected")),
		).toBeInTheDocument();
		expect(write).not.toHaveBeenCalled();
	});

	it("文件夹懒加载：展开时才 list", async () => {
		mem.dirs.add("/r/sub");
		mem.files.set("/r/sub/deep.txt", { text: "d", v: 1 });
		const list = vi.spyOn(mem.src, "list");
		setup();
		fireEvent.click(await screen.findByText("sub"));
		expect(await screen.findByText("deep.txt")).toBeInTheDocument();
		expect(list.mock.calls.map((c) => c[0])).toEqual(["/r", "/r/sub"]);
	});

	it("外部请求打开文件（openPath）：逐级展开父目录、打开文件后回调 onOpened；路径不在任何根下只回调", async () => {
		mem.dirs.add("/r/sub");
		mem.dirs.add("/r/sub/inner");
		mem.files.set("/r/sub/inner/deep.txt", { text: "deep", v: 1 });
		const onOpened = vi.fn();
		const { rerender } = render(
			<FileBrowser
				sources={[mem.src]}
				storageKey="test"
				openPath={{ path: "/r/sub/inner/deep.txt", n: 1 }}
				onOpened={onOpened}
			/>,
		);
		expect(
			await screen.findByLabelText("editor:/r/sub/inner/deep.txt"),
		).toHaveValue("deep");
		expect(
			screen.getByRole("treeitem", { name: "deep.txt" }),
		).toBeInTheDocument();
		expect(onOpened).toHaveBeenCalledTimes(1);
		rerender(
			<FileBrowser
				sources={[mem.src]}
				storageKey="test"
				openPath={{ path: "/elsewhere/x.txt", n: 2 }}
				onOpened={onOpened}
			/>,
		);
		await waitFor(() => expect(onOpened).toHaveBeenCalledTimes(2));
		// 不在任何根下：当前打开的文件不变
		expect(
			await screen.findByLabelText("editor:/r/sub/inner/deep.txt"),
		).toBeInTheDocument();
	});

	it("外部请求带行号：有预览的文件也以源码打开并把行号交给编辑器；手动换文件后不再跳", async () => {
		mem.files.set("/r/doc.md", { text: "# 标题\n\n正文", v: 1 });
		mem.files.set("/r/other.md", { text: "# 另一篇", v: 1 });
		render(
			<FileBrowser
				sources={[mem.src]}
				storageKey="test"
				openPath={{ path: "/r/doc.md", n: 1, line: 3 }}
			/>,
		);
		const editor = await screen.findByLabelText("editor:/r/doc.md");
		expect(editor).toHaveAttribute("data-jump", "3");
		fireEvent.click(screen.getByRole("treeitem", { name: "other.md" }));
		await waitFor(() =>
			expect(screen.queryByLabelText("editor:/r/other.md")).toBeNull(),
		);
	});

	it("外部请求打开文件：慢请求 A 加载目录期间来了请求 B，A 不再覆盖 B 的选择也不回调", async () => {
		mem.dirs.add("/r/slow");
		mem.files.set("/r/slow/a.txt", { text: "A", v: 1 });
		mem.files.set("/r/b.txt", { text: "B", v: 1 });
		let release: () => void = () => {};
		const gate = new Promise<void>((r) => {
			release = r;
		});
		const list = mem.src.list.bind(mem.src);
		mem.src.list = async (p) => {
			if (p === "/r/slow") await gate;
			return list(p);
		};
		const onOpened = vi.fn();
		const { rerender } = render(
			<FileBrowser
				sources={[mem.src]}
				storageKey="test"
				openPath={{ path: "/r/slow/a.txt", n: 1 }}
				onOpened={onOpened}
			/>,
		);
		await screen.findByRole("treeitem", { name: "slow" });
		rerender(
			<FileBrowser
				sources={[mem.src]}
				storageKey="test"
				openPath={{ path: "/r/b.txt", n: 2 }}
				onOpened={onOpened}
			/>,
		);
		expect(await screen.findByLabelText("editor:/r/b.txt")).toHaveValue("B");
		await act(async () => {
			release();
			await gate;
		});
		await screen.findByRole("treeitem", { name: "a.txt" });
		expect(screen.getByLabelText("editor:/r/b.txt")).toBeInTheDocument();
		expect(screen.queryByLabelText("editor:/r/slow/a.txt")).toBeNull();
		expect(onOpened.mock.calls).toEqual([[2]]);
	});
});

/** 清空微任务队列（过期请求的后续 await 链跑完），不依赖计时器。 */
async function flushMicrotasks() {
	await act(async () => {
		for (let i = 0; i < 20; i++) await Promise.resolve();
	});
}

/** 手动控制的结果（tsconfig 的 lib 不含 Promise.withResolvers）。 */
function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

describe("FileBrowser 未保存草稿", () => {
	beforeEach(() => {
		localStorage.clear();
		draftStore.setState({ drafts: {} });
		mem = memorySource();
		mem.files.set("/r/a.txt", { text: "alpha", v: 1 });
		mem.files.set("/r/b.txt", { text: "beta", v: 1 });
	});

	const unsaved = () => t("files.unsaved");

	it("换文件再回来：草稿仍在、带未保存标记、可保存；树上也标出", async () => {
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		fireEvent.change(await screen.findByLabelText("editor:/r/a.txt"), {
			target: { value: "UNSAVED DRAFT" },
		});
		fireEvent.click(screen.getByText("b.txt"));
		expect(await screen.findByLabelText("editor:/r/b.txt")).toHaveValue("beta");
		const row = screen.getByRole("treeitem", { name: "a.txt" });
		expect(
			within(row).getByRole("img", { name: unsaved() }),
		).toBeInTheDocument();

		fireEvent.click(screen.getByText("a.txt"));
		expect(await screen.findByLabelText("editor:/r/a.txt")).toHaveValue(
			"UNSAVED DRAFT",
		);
		const save = screen.getByRole("button", { name: t("common.save") });
		expect(save).toBeEnabled();
		fireEvent.click(save);
		await waitFor(() =>
			expect(mem.files.get("/r/a.txt")?.text).toBe("UNSAVED DRAFT"),
		);
		await waitFor(() => expect(save).toBeDisabled());
		expect(screen.queryAllByRole("img", { name: unsaved() })).toHaveLength(0);
	});

	it("面板卸载（关面板 / 换标签 / 换线程）再挂载：草稿仍在；页面卸载前浏览器会询问", async () => {
		const unloadEvent = () => {
			const e = new Event("beforeunload", { cancelable: true });
			window.dispatchEvent(e);
			return e.defaultPrevented;
		};
		const view = render(<FileBrowser sources={[mem.src]} storageKey="k" />);
		fireEvent.click(await screen.findByText("a.txt"));
		fireEvent.change(await screen.findByLabelText("editor:/r/a.txt"), {
			target: { value: "keep me" },
		});
		expect(unloadEvent()).toBe(true);
		view.unmount();
		expect(unloadEvent()).toBe(true);

		render(<FileBrowser sources={[mem.src]} storageKey="k" />);
		expect(await screen.findByLabelText("editor:/r/a.txt")).toHaveValue(
			"keep me",
		);
		// 用户明确放弃后恢复磁盘内容，不再拦截关闭
		fireEvent.click(
			screen.getByRole("button", { name: t("files.viewer.discard") }),
		);
		await waitFor(() =>
			expect(screen.getByLabelText("editor:/r/a.txt")).toHaveValue("alpha"),
		);
		expect(unloadEvent()).toBe(false);
	});

	it("保存进行中继续输入：保存完成后保留较新的输入，仍可再存且不冲突", async () => {
		const realWrite = mem.src.write;
		// 第一次写入先挂起：直到测试放行才返回
		const gate = deferred<void>();
		const write = vi
			.spyOn(mem.src, "write")
			.mockImplementationOnce(async (p, body, opts) => {
				await gate.promise;
				return realWrite(p, body, opts);
			});
		setup();
		fireEvent.click(await screen.findByText("a.txt"));
		const editor = await screen.findByLabelText("editor:/r/a.txt");
		fireEvent.change(editor, { target: { value: "version submitted" } });
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		fireEvent.change(editor, { target: { value: "newer unsaved changes" } });
		gate.resolve();
		await waitFor(() =>
			expect(mem.files.get("/r/a.txt")?.text).toBe("version submitted"),
		);
		await waitFor(() =>
			expect(
				screen.getByRole("button", { name: t("common.save") }),
			).toBeEnabled(),
		);
		expect(screen.getByLabelText("editor:/r/a.txt")).toHaveValue(
			"newer unsaved changes",
		);
		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		await waitFor(() =>
			expect(mem.files.get("/r/a.txt")?.text).toBe("newer unsaved changes"),
		);
		expect(screen.queryByRole("dialog")).toBeNull();
		expect(write).toHaveBeenCalledTimes(2);
	});
});

describe("FileBrowser 过期的目录应答", () => {
	it("换来源后，旧来源迟到的同路径列表不覆盖当前树", async () => {
		const a = memorySource();
		a.files.set("/r/A.txt", { text: "a", v: 1 });
		const b = memorySource();
		b.files.set("/r/B.txt", { text: "b", v: 1 });
		const srcA: FileSource = { ...a.src, id: "orb:A" };
		const srcB: FileSource = { ...b.src, id: "orb:B" };
		const late = deferred<FileEntry[]>();
		const realList = a.src.list;
		srcA.list = async (dir) => {
			const entries = await realList(dir);
			await late.promise;
			return entries;
		};
		const { rerender } = render(
			<FileBrowser sources={[srcA]} storageKey="stale" />,
		);
		await screen.findByRole("tree");
		rerender(<FileBrowser sources={[srcB]} storageKey="stale" />);
		expect(await screen.findByText("B.txt")).toBeInTheDocument();
		late.resolve([]);
		await flushMicrotasks();
		expect(screen.queryByText("A.txt")).toBeNull();
		expect(screen.getByText("B.txt")).toBeInTheDocument();
	});

	it("同一目录的并发请求只认最后一个", async () => {
		const first = deferred<void>();
		const realList = mem.src.list;
		let calls = 0;
		mem.src.list = async (dir) => {
			const n = ++calls;
			const entries = await realList(dir);
			if (n === 1) await first.promise;
			return entries;
		};
		setup();
		// 第一次加载挂起；刷新发出第二次请求并先返回新列表
		await screen.findByRole("tree");
		mem.files.set("/r/new.txt", { text: "n", v: 1 });
		add("files.actions.refresh");
		expect(await screen.findByText("new.txt")).toBeInTheDocument();
		mem.files.delete("/r/new.txt");
		first.resolve();
		await flushMicrotasks();
		expect(screen.getByText("new.txt")).toBeInTheDocument();
	});

	describe("发布为公开链接", () => {
		const PUBLIC_URL =
			"https://oryn.example/f/0123456789abcdef0123456789abcdef";
		const publish = async (writeText: unknown) => {
			Object.defineProperty(navigator, "clipboard", {
				value: writeText === undefined ? undefined : { writeText },
				configurable: true,
			});
			const run = vi.fn(async () => PUBLIC_URL);
			render(
				<>
					<FileBrowser
						sources={[mem.src]}
						storageKey="test"
						publisher={{ sourceId: "mem", run }}
					/>
					<ConfirmHost />
				</>,
			);
			const menu = await openMenu("a.txt");
			fireEvent.click(
				within(menu).getByRole("menuitem", { name: t("publish.orbFile") }),
			);
			const ok = await screen.findByTestId("confirm-ok");
			expect(run).not.toHaveBeenCalled();
			await waitFor(() => expect(ok).toBeEnabled());
			fireEvent.click(ok);
			await waitFor(() => expect(run).toHaveBeenCalledWith("/r/a.txt"));
		};

		it("复制成功才说已复制", async () => {
			const writeText = vi.fn(async () => {});
			await publish(writeText);
			expect(
				await screen.findByText(t("publish.orbFileDone")),
			).toBeInTheDocument();
			expect(writeText).toHaveBeenCalledWith(PUBLIC_URL);
			expect(screen.queryByText(t("publish.copyFailed"))).toBeNull();
		});

		it("复制被拒绝：说已发布但没复制，留下可选中的完整链接", async () => {
			await publish(
				vi.fn(async () => {
					throw new DOMException("denied", "NotAllowedError");
				}),
			);
			expect(
				await screen.findByText(t("publish.orbFilePublished")),
			).toBeInTheDocument();
			expect(screen.queryByText(t("publish.orbFileDone"))).toBeNull();
			expect(screen.getByText(t("publish.copyFailed"))).toBeInTheDocument();
			expect(
				screen.getByRole("textbox", { name: t("publish.urlLabel") }),
			).toHaveValue(PUBLIC_URL);
		});

		it("Clipboard API 不可用（普通 HTTP）：同样留下链接", async () => {
			await publish(undefined);
			expect(
				await screen.findByRole("textbox", { name: t("publish.urlLabel") }),
			).toHaveValue(PUBLIC_URL);
			expect(screen.queryByText(t("publish.orbFileDone"))).toBeNull();
		});
	});
});

describe("FileBrowser 只读来源（停机 orb 的预览）", () => {
	beforeEach(() => {
		localStorage.clear();
		draftStore.setState({ drafts: {} });
		mem = memorySource();
		mem.files.set("/r/a.txt", { text: "alpha", v: 1 });
		mem.dirs.add("/r/sub");
	});

	const readOnlySource = (): FileSource => ({
		...mem.src,
		caps: {
			write: false,
			mkdir: false,
			rename: false,
			upload: false,
			download: true,
		},
		downloadUrl: (p) => `/dl${p}`,
	});

	it("隐藏新建 / 上传 / 重命名 / 删除，不接受拖放；文件以只读打开，没有保存", async () => {
		const src = readOnlySource();
		const write = vi.spyOn(src, "write");
		render(<FileBrowser sources={[src]} storageKey="ro" />);
		await screen.findByText("a.txt");
		expect(
			screen.queryByRole("button", { name: t("files.actions.add") }),
		).toBeNull();
		expect(
			screen.getByRole("button", { name: t("files.actions.refresh") }),
		).toBeInTheDocument();

		const menu = await openMenu("a.txt");
		const items = within(menu)
			.getAllByRole("menuitem")
			.map((el) => el.textContent);
		expect(items).toEqual([
			t("files.actions.download"),
			t("files.actions.share"),
			t("files.actions.copyPath"),
		]);
		fireEvent.keyDown(menu, { key: "Escape" });

		// 拖放上传：只读时不拦截 dragover（默认行为未被阻止）
		expect(
			fireEvent.dragOver(screen.getByRole("tree"), {
				dataTransfer: { types: ["Files"] },
			}),
		).toBe(true);

		fireEvent.click(screen.getByText("a.txt"));
		const editor = await screen.findByLabelText("editor:/r/a.txt");
		expect(editor).toHaveValue("alpha");
		expect(editor).toHaveAttribute("readonly");
		expect(screen.queryByRole("button", { name: t("common.save") })).toBeNull();
		expect(write).not.toHaveBeenCalled();
	});

	it("索引构建中（503 offline_indexing）：提示正在读取索引，按 Retry-After 重试后显示目录", async () => {
		const src = readOnlySource();
		const realRoots = src.roots;
		let calls = 0;
		src.roots = async () => {
			if (++calls < 3)
				throw new ApiError(
					503,
					"offline_indexing",
					"indexing: 12 entries scanned",
					0.1,
				);
			return realRoots();
		};
		render(<FileBrowser sources={[src]} storageKey="ro-idx" />);
		expect(
			await screen.findByText(t("files.offline.indexing")),
		).toBeInTheDocument();
		expect(screen.queryByText(t("files.waking"))).toBeNull();
		expect(await screen.findByText("a.txt")).toBeInTheDocument();
		expect(calls).toBe(3);
		expect(screen.queryByText(t("files.offline.indexing"))).toBeNull();
	});
});

describe("FileBrowser 转为 artifact", () => {
	beforeEach(() => {
		localStorage.clear();
		draftStore.setState({ drafts: {} });
		mem = memorySource();
		mem.files.set("/r/a.txt", { text: "alpha", v: 1 });
		mem.files.set("/r/report.xlsx", { text: "PK", v: 1 });
	});
	afterEach(() => {
		for (const x of toastsStore.getState().toasts) dismissToast(x.id);
	});

	it("只对 Office 文件给出；完成后弹出带「打开」的提示", async () => {
		const artifact = { id: "art_X", title: "report" } as Artifact;
		const run = vi.fn(async () => artifact);
		const open = vi.fn();
		render(
			<FileBrowser
				sources={[mem.src]}
				storageKey="to-artifact"
				artifactImporter={{ sourceId: "mem", run, open }}
			/>,
		);
		const plain = await openMenu("a.txt");
		expect(
			within(plain).queryByRole("menuitem", {
				name: t("files.actions.toArtifact"),
			}),
		).toBeNull();
		act(() => closeContextMenu());
		const menu = await openMenu("report.xlsx");
		fireEvent.click(
			within(menu).getByRole("menuitem", {
				name: t("files.actions.toArtifact"),
			}),
		);
		await waitFor(() =>
			expect(run).toHaveBeenCalledWith("/r/report.xlsx", "report.xlsx", 2),
		);
		await waitFor(() =>
			expect(toastsStore.getState().toasts.at(-1)?.text).toBe(
				t("files.toArtifactDone", { title: "report" }),
			),
		);
		act(() => toastsStore.getState().toasts.at(-1)?.action?.run());
		expect(open).toHaveBeenCalledWith(artifact);
	});

	it("其它来源的文件没有这个动作", async () => {
		render(
			<FileBrowser
				sources={[mem.src]}
				storageKey="to-artifact-other"
				artifactImporter={{
					sourceId: "orb:other",
					run: vi.fn(),
					open: vi.fn(),
				}}
			/>,
		);
		const menu = await openMenu("report.xlsx");
		expect(
			within(menu).queryByRole("menuitem", {
				name: t("files.actions.toArtifact"),
			}),
		).toBeNull();
	});
});

describe("FileBrowser 中央配置的并发编辑（WL3-03）", () => {
	let disk: string;
	let version: number;
	beforeEach(() => {
		localStorage.clear();
		draftStore.setState({ drafts: {} });
		disk = "a: 1\nb: 1\n";
		version = 1;
		// 假服务端，行为同 /api/v1/agent-config/files：GET 带 ETag，PUT 带 If-Match 且不符 → 412 modified、不写入
		vi.stubGlobal(
			"fetch",
			vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
				const req =
					input instanceof Request
						? input
						: new Request(new URL(String(input), "http://x"), init);
				const url = new URL(req.url);
				const etag = () => `"v${version}"`;
				const file = () => ({
					path: "config.yml",
					size: disk.length,
					mode: 420,
					sha256: `v${version}`,
					updatedAt: version,
				});
				if (url.pathname === "/api/v1/agent-config/files")
					return Response.json({ files: [file()] });
				if (req.method === "GET")
					return new Response(disk, { headers: { ETag: etag() } });
				if (req.method === "PUT") {
					const im = req.headers.get("If-Match");
					if (im !== null && im !== etag())
						return Response.json(
							{ code: "modified", message: "config.yml" },
							{ status: 412 },
						);
					disk = await req.text();
					version++;
					return Response.json(
						{ file: file(), extractedSecrets: [], warnings: [] },
						{ headers: { ETag: etag() } },
					);
				}
				return new Response(null, { status: 204 });
			}),
		);
	});
	afterEach(() => vi.unstubAllGlobals());

	it("标签页 A 打开后标签页 B 保存：A 保存弹出冲突框，B 的修改保留", async () => {
		render(<FileBrowser sources={[agentConfigSource()]} storageKey="wl3-03" />);
		fireEvent.click(await screen.findByText("config.yml"));
		const editor = await screen.findByLabelText("editor:config.yml");
		await waitFor(() => expect(editor).toHaveValue("a: 1\nb: 1\n"));
		fireEvent.change(editor, { target: { value: "a: 9\nb: 1\n" } });

		// 标签页 B：另一个配置源实例读出后保存
		const b = agentConfigSource();
		const r = await b.readText("config.yml");
		await b.write("config.yml", "a: 1\nb: 2\n", { etag: r.etag });

		fireEvent.click(screen.getByRole("button", { name: t("common.save") }));
		expect(
			await screen.findByRole("dialog", { name: t("files.conflict.title") }),
		).toBeInTheDocument();
		expect(disk).toBe("a: 1\nb: 2\n");
	});
});
