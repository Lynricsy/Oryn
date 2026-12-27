/** 文件树键盘：WAI-ARIA tree（roving tabindex、方向键、Home / End、Enter / Space），行内「⋯」按钮的按键不冒泡到行。 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { installContextMenu } from "../../lib/context-menu/dispatch";
import { closeContextMenu } from "../../lib/context-menu/store";
import type { FileEntry } from "../../lib/file-source";
import { ContextMenuHost } from "../ui/ContextMenu";
import { actionsFor, type DirState, FileTree } from "./FileTree";
import { type GitMarks, gitMarksOf } from "./git-marks";

const file = (path: string): FileEntry => ({
	path,
	name: path.split("/").pop() ?? path,
	type: "file",
	size: 1,
	mtime: 0,
	mode: 420,
});
const dir = (path: string): FileEntry => ({
	...file(path),
	type: "dir",
	size: 0,
	mode: 493,
});

const DIRS: Record<string, DirState> = {
	"/r": {
		status: "ok",
		entries: [dir("/r/src"), file("/r/a.txt"), file("/r/b.txt")],
	},
	"/r/src": { status: "ok", entries: [file("/r/src/main.ts")] },
};

function Harness({
	dirtyPaths,
	gitMarks = null,
	onOpen,
	onToggle,
}: {
	dirtyPaths: string[];
	gitMarks?: GitMarks | null;
	onOpen: (path: string) => void;
	onToggle: (path: string) => void;
}) {
	const [query, setQuery] = useState("");
	const [expanded, setExpanded] = useState<Record<string, boolean>>({});
	return (
		<>
			<input
				type="search"
				value={query}
				onChange={(e) => setQuery(e.target.value)}
			/>
			<FileTree
				query={query}
				rootPath="/r"
				dirs={DIRS}
				expanded={expanded}
				selectedPath={null}
				dirtyPaths={dirtyPaths}
				gitMarks={gitMarks}
				caps={{
					write: true,
					mkdir: true,
					rename: true,
					upload: true,
					download: true,
				}}
				onToggle={(e) => {
					onToggle(e.path);
					setExpanded((x) => ({ ...x, [e.path]: !x[e.path] }));
				}}
				onRetry={() => {}}
				onOpen={(e) => onOpen(e.path)}
				onAction={() => {}}
				onDropFiles={() => {}}
			/>
		</>
	);
}

function setup(dirtyPaths: string[] = [], gitMarks: GitMarks | null = null) {
	const onOpen = vi.fn();
	const onToggle = vi.fn();
	render(
		<>
			<Harness
				dirtyPaths={dirtyPaths}
				gitMarks={gitMarks}
				onOpen={onOpen}
				onToggle={onToggle}
			/>
			<ContextMenuHost />
		</>,
	);
	return { onOpen, onToggle };
}

const type = (value: string) =>
	fireEvent.change(screen.getByRole("searchbox"), { target: { value } });
const item = (name: string) => screen.getByRole("treeitem", { name });
const focused = () => document.activeElement?.getAttribute("data-path");

describe("FileTree 键盘", () => {
	let off: () => void;
	beforeEach(() => {
		off = installContextMenu();
	});
	afterEach(() => {
		off();
		act(() => closeContextMenu());
	});

	it("整棵树只有一个 Tab 停靠点；↑↓ / Home / End 移动焦点并跟随 tabindex", () => {
		setup();
		const items = screen.getAllByRole("treeitem");
		expect(items.map((i) => i.tabIndex)).toEqual([0, -1, -1]);
		const actions = screen.getAllByRole("button", {
			name: /的操作$/,
		});
		expect(actions.map((b) => b.tabIndex)).toEqual([0, -1, -1]);

		item("src").focus();
		fireEvent.keyDown(item("src"), { key: "ArrowDown" });
		expect(focused()).toBe("/r/a.txt");
		expect(item("a.txt").tabIndex).toBe(0);
		expect(item("src").tabIndex).toBe(-1);
		fireEvent.keyDown(item("a.txt"), { key: "End" });
		expect(focused()).toBe("/r/b.txt");
		fireEvent.keyDown(item("b.txt"), { key: "Home" });
		expect(focused()).toBe("/r/src");
		fireEvent.keyDown(item("src"), { key: "ArrowUp" });
		expect(focused()).toBe("/r/src");
	});

	it("→ 展开目录、再按进入首个子项；← 回到父目录、再按收起；Enter / Space 打开文件", () => {
		const { onOpen, onToggle } = setup();
		item("src").focus();
		fireEvent.keyDown(item("src"), { key: "ArrowRight" });
		expect(onToggle).toHaveBeenLastCalledWith("/r/src");
		expect(item("src")).toHaveAttribute("aria-expanded", "true");
		fireEvent.keyDown(item("src"), { key: "ArrowRight" });
		expect(focused()).toBe("/r/src/main.ts");
		expect(item("main.ts")).toHaveAttribute("aria-level", "2");
		fireEvent.keyDown(item("main.ts"), { key: "Enter" });
		expect(onOpen).toHaveBeenLastCalledWith("/r/src/main.ts");
		fireEvent.keyDown(item("main.ts"), { key: "ArrowLeft" });
		expect(focused()).toBe("/r/src");
		fireEvent.keyDown(item("src"), { key: "ArrowLeft" });
		expect(item("src")).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByRole("treeitem", { name: "main.ts" })).toBeNull();

		item("a.txt").focus();
		fireEvent.keyDown(item("a.txt"), { key: " " });
		expect(onOpen).toHaveBeenLastCalledWith("/r/a.txt");
		fireEvent.keyDown(item("src"), { key: "Enter" });
		expect(onToggle).toHaveBeenCalledTimes(3);
	});

	it("「⋯」按钮上的 Enter / Space 只打开菜单，不打开 / 展开该行", () => {
		const { onOpen, onToggle } = setup();
		const more = screen.getByRole("button", {
			name: i18n.t("files.actions.more", { name: "src" }),
		});
		fireEvent.keyDown(more, { key: "Enter" });
		fireEvent.keyDown(more, { key: " " });
		expect(onToggle).not.toHaveBeenCalled();
		fireEvent.click(more);
		expect(onToggle).not.toHaveBeenCalled();
		expect(onOpen).not.toHaveBeenCalled();
		const menu = screen.getByRole("menu");
		expect(menu.contains(document.activeElement)).toBe(true);
		fireEvent.keyDown(document.activeElement as Element, { key: "Escape" });
		expect(screen.queryByRole("menu")).toBeNull();
		expect(focused()).toBe("/r/src");
	});

	it("Shift+F10 在行上打开操作菜单", () => {
		setup();
		item("a.txt").focus();
		fireEvent.keyDown(item("a.txt"), { key: "F10", shiftKey: true });
		const menu = screen.getByTestId("context-menu");
		expect(menu).toBeInTheDocument();
		expect(
			screen.getByRole("menuitem", { name: i18n.t("files.actions.rename") }),
		).toBeInTheDocument();
	});

	it("有草稿的文件及其所在目录带「未保存」标记", () => {
		setup(["/r/src/main.ts"]);
		const unsaved = i18n.t("files.unsaved");
		expect(
			item("src").querySelector(`[aria-label="${unsaved}"]`),
		).not.toBeNull();
		expect(item("a.txt").querySelector(`[aria-label="${unsaved}"]`)).toBeNull();
	});
});

describe("FileTree Git 标记与过滤", () => {
	const marks = gitMarksOf({
		repo: true,
		root: "/r",
		scope: "uncommitted",
		truncated: false,
		files: [
			{
				path: "a.txt",
				status: "renamed",
				oldPath: "old.txt",
				binary: false,
				staged: "none",
			},
			{ path: "b.txt", status: "untracked", binary: false, staged: "none" },
			{
				path: "src/main.ts",
				status: "conflicted",
				binary: false,
				staged: "none",
			},
			{ path: "gone.txt", status: "deleted", binary: false, staged: "none" },
		],
	});

	it("按 GitStatus 标出已改 / 未跟踪 / 冲突，收起的目录写里面改了几个；与未保存标记互不混用", () => {
		expect(marks?.files.has("/r/gone.txt")).toBe(false);
		setup(["/r/a.txt"], marks);
		const git = (name: string) =>
			item(name).querySelector("[data-git]")?.getAttribute("aria-label");
		expect(git("a.txt")).toBe(i18n.t("review.git.modified"));
		expect(git("b.txt")).toBe(i18n.t("review.git.untracked"));
		expect(git("src")).toBe(i18n.t("files.git.dirLabel", { count: 1 }));
		fireEvent.click(item("src"));
		expect(git("main.ts")).toBe(i18n.t("review.git.conflicted"));
		// 未保存草稿另有圆点，Git 标记只看 GitStatus
		const unsaved = i18n.t("files.unsaved");
		expect(
			item("a.txt").querySelector(`[aria-label="${unsaved}"]`),
		).not.toBeNull();
		expect(item("b.txt").querySelector(`[aria-label="${unsaved}"]`)).toBeNull();
	});

	it("文件名过滤：只留匹配项并展开其祖先；名称匹配的目录展开后显示全部子项；清空恢复", () => {
		setup();
		const names = () =>
			screen.getAllByRole("treeitem").map((i) => i.getAttribute("aria-label"));
		type("MAIN");
		expect(names()).toEqual(["src", "main.ts"]);
		type("src");
		expect(names()).toEqual(["src"]);
		fireEvent.click(item("src"));
		expect(names()).toEqual(["src", "main.ts"]);
		type("nothing");
		expect(screen.queryAllByRole("treeitem")).toEqual([]);
		expect(screen.getByText(i18n.t("review.filter.empty"))).toBeInTheDocument();
		type("");
		expect(names()).toEqual(["src", "main.ts", "a.txt", "b.txt"]);
	});
});

describe("actionsFor 发布", () => {
	const caps = {
		write: true,
		mkdir: true,
		rename: true,
		upload: true,
		download: true,
	};
	const file = {
		name: "a.txt",
		path: "/home/user/a.txt",
		type: "file",
		size: 1,
	} as FileEntry;
	const dir = { name: "d", path: "/home/user/d", type: "dir" } as FileEntry;
	it("只有开了 publish 的来源、且只对文件提供「发布为公开链接」", () => {
		expect(actionsFor(file, caps)).not.toContain("publish");
		expect(actionsFor(file, { ...caps, publish: true })).toContain("publish");
		expect(actionsFor(dir, { ...caps, publish: true })).not.toContain(
			"publish",
		);
	});

	it("不可写的来源只剩下载、分享、复制路径与发布；根上没有任何操作", () => {
		const ro = { ...caps, write: false, publish: true };
		expect(actionsFor(file, ro)).toEqual([
			"download",
			"share",
			"publish",
			"copyPath",
		]);
		// 超出壳暂存上限（64 MiB）的文件只给下载
		expect(
			actionsFor({ ...file, size: 64 * 1024 * 1024 + 1 }, ro),
		).not.toContain("share");
		expect(actionsFor(dir, ro)).toEqual(["copyPath"]);
		expect(actionsFor(null, ro)).toEqual([]);
	});

	it("开了 toArtifact 的来源只对 Office 文件（含旧版格式）提供「转为 artifact」", () => {
		const office = (name: string) =>
			({ name, path: `/home/user/${name}`, type: "file" }) as FileEntry;
		const on = { ...caps, toArtifact: true };
		expect(actionsFor(office("r.xlsx"), caps)).not.toContain("toArtifact");
		for (const name of ["r.docx", "r.PPTX", "r.pdf", "r.doc", "r.odp"])
			expect(actionsFor(office(name), on)).toContain("toArtifact");
		expect(actionsFor(file, on)).not.toContain("toArtifact");
		expect(
			actionsFor({ ...dir, name: "d.docx" } as FileEntry, on),
		).not.toContain("toArtifact");
	});
});
