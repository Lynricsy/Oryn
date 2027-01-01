/**
 * 文件树：目录懒加载（展开时由上层 `list`）；操作菜单由统一上下文菜单（`lib/context-menu`）提供，
 * 本文件只登记菜单项（右键 / 长按 / Shift+F10 由全局分发器处理）与行尾「⋯」。
 * 支持把文件拖到目录行（放进该目录）或空白处（放进当前根）。
 * 键盘按 WAI-ARIA tree 模式：整棵树一个 Tab 停靠点（roving tabindex），
 * ↑↓ 移动、→ 展开 / 进入首个子项、← 收起 / 回到父目录、Home / End 首尾、Enter / Space 打开或展开。
 * 给了 `query` 时在已加载的目录里找名称含关键字的项，自动展开其祖先；名称匹配的目录展开后显示全部子项。
 * Git 标记（已改 / 新增 / 未跟踪 / 冲突，见 `git-marks`）与「未保存」圆点是两种标记，互不混用。
 */
import {
	type DragEvent,
	type KeyboardEvent,
	type ReactNode,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	isLegacyOfficeName,
	officeTypeOfName,
} from "../../lib/artifacts/office/formats";
import { useContextTarget } from "../../lib/context-menu/registry";
import { openContextMenu } from "../../lib/context-menu/store";
import type { MenuGroup } from "../../lib/context-menu/types";
import { type FileEntry, isDirEntry, isWithin } from "../../lib/file-source";
import { formatBytes } from "../../lib/format";
import { SHARE_MAX_BYTES } from "../../lib/share-sheet";
import { Badge, type Tone } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon, type IconName } from "../ui/icons";
import { describeError, IconButton, Spinner } from "../ui/primitives";
import { EmptyLine, Skeleton } from "../ui/QueryState";
import type { GitMark, GitMarks } from "./git-marks";

export type DirState =
	| { status: "loading" }
	| { status: "error"; error: unknown }
	| { status: "ok"; entries: FileEntry[] };

export type FileAction =
	| "newFile"
	| "newFolder"
	| "upload"
	| "rename"
	| "delete"
	| "download"
	| "share"
	| "copyPath"
	| "publish"
	| "toArtifact";

export interface TreeCaps {
	/** 可写；为 false 时只剩下载、复制路径与发布，也不接受拖放上传 */
	write: boolean;
	mkdir: boolean;
	rename: boolean;
	upload: boolean;
	download: boolean;
	/** 文件可发布为公开链接（仅 orb 来源） */
	publish?: boolean;
	/** Office 文件可「转为 artifact」（仅提供了导入实现的来源） */
	toArtifact?: boolean;
}

/** 某个目标（`entry` 为空 = 当前根）可用的操作。 */
export function actionsFor(
	entry: FileEntry | null,
	caps: TreeCaps,
): FileAction[] {
	const dir = entry === null || isDirEntry(entry);
	const out: FileAction[] = [];
	if (dir && caps.write) {
		out.push("newFile");
		if (caps.mkdir) out.push("newFolder");
		if (caps.upload) out.push("upload");
	}
	if (entry) {
		if (caps.write && caps.rename) out.push("rename");
		if (!dir && caps.download) {
			out.push("download");
			// 超出壳暂存上限的文件只给下载（M52）
			if (entry.size <= SHARE_MAX_BYTES) out.push("share");
		}
		if (!dir && caps.publish) out.push("publish");
		if (
			!dir &&
			caps.toArtifact &&
			(officeTypeOfName(entry.name) !== null || isLegacyOfficeName(entry.name))
		)
			out.push("toArtifact");
		out.push("copyPath");
		if (caps.write) out.push("delete");
	}
	return out;
}

/** Git 标记的颜色：改过的与未跟踪的分得开，冲突最重。 */
const MARK_TONE: Record<GitMark, Tone> = {
	modified: "warn",
	added: "ok",
	untracked: "ok",
	conflicted: "err",
};

const ACTION_ICON: Record<FileAction, IconName> = {
	newFile: "filePlus",
	newFolder: "folderPlus",
	upload: "upload",
	rename: "edit",
	delete: "trash",
	download: "download",
	share: "systemShare",
	copyPath: "copy",
	publish: "globe",
	toArtifact: "fileText",
};

/** 目录列表上限（与 orbd 一致）；恰好达到时提示可能被截断。 */
const LIST_LIMIT = 5000;

interface VisibleItem {
	entry: FileEntry;
	depth: number;
	/** 所在目录 */
	parent: string;
	posinset: number;
	setsize: number;
}

/** 文件名过滤：要显示的项（名称含关键字的项及其祖先目录）与自动展开的目录（含匹配项的祖先）。 */
export interface TreeFilter {
	/** 小写的关键字 */
	query: string;
	show: ReadonlySet<string>;
	open: ReadonlySet<string>;
}

/** 在已加载的目录里过滤；关键字为空时为 null（不过滤）。 */
export function filterTree(
	rootPath: string,
	dirs: Record<string, DirState>,
	query: string,
): TreeFilter | null {
	const q = query.trim().toLowerCase();
	if (!q) return null;
	const show = new Set<string>();
	const open = new Set<string>();
	const walk = (dir: string): boolean => {
		const st = dirs[dir];
		if (st?.status !== "ok") return false;
		let any = false;
		for (const e of st.entries) {
			const inner = isDirEntry(e) && walk(e.path);
			if (inner) open.add(e.path);
			if (inner || e.name.toLowerCase().includes(q)) {
				show.add(e.path);
				any = true;
			}
		}
		return any;
	};
	walk(rootPath);
	return { query: q, show, open };
}

/** 某目录下显示的项：不过滤或在名称匹配的目录里（`free`）时全部显示。 */
function shownEntries(
	entries: FileEntry[],
	filter: TreeFilter | null,
	free: boolean,
): FileEntry[] {
	return free || !filter
		? entries
		: entries.filter((e) => filter.show.has(e.path));
}

/** 子目录里是否全部显示：已在自由区，或这个目录自己名称匹配。 */
function freeBelow(
	e: FileEntry,
	filter: TreeFilter | null,
	free: boolean,
): boolean {
	return (
		free || (filter !== null && e.name.toLowerCase().includes(filter.query))
	);
}

/** 当前可见（祖先均已展开且已加载）的树项，按显示顺序；有过滤时只含过滤后显示的项。 */
export function visibleItems(
	rootPath: string,
	dirs: Record<string, DirState>,
	expanded: Record<string, boolean>,
	filter: TreeFilter | null = null,
): VisibleItem[] {
	const out: VisibleItem[] = [];
	const walk = (dir: string, depth: number, free: boolean) => {
		const st = dirs[dir];
		if (st?.status !== "ok") return;
		const entries = shownEntries(st.entries, filter, free);
		entries.forEach((entry, i) => {
			out.push({
				entry,
				depth,
				parent: dir,
				posinset: i + 1,
				setsize: entries.length,
			});
			if (
				isDirEntry(entry) &&
				(expanded[entry.path] || filter?.open.has(entry.path))
			)
				walk(entry.path, depth + 1, freeBelow(entry, filter, free));
		});
	};
	walk(rootPath, 0, false);
	return out;
}

export function FileTree({
	rootPath,
	dirs,
	expanded,
	selectedPath,
	dirtyPaths = [],
	gitMarks = null,
	caps,
	query = "",
	onToggle,
	onRetry,
	onOpen,
	onAction,
	onDropFiles,
}: {
	rootPath: string;
	dirs: Record<string, DirState>;
	expanded: Record<string, boolean>;
	selectedPath: string | null;
	/** 有未保存草稿的文件；其所在目录也会标出 */
	dirtyPaths?: readonly string[];
	/** 当前根所在仓库的 Git 标记；没有（不在仓库、非 orb 来源）时为 null */
	gitMarks?: GitMarks | null;
	caps: TreeCaps;
	/** 只留名称含它的项（已加载的目录里） */
	query?: string;
	onToggle(entry: FileEntry): void;
	/** 目录没读到：重新读取它 */
	onRetry(dir: string): void;
	onOpen(entry: FileEntry): void;
	onAction(action: FileAction, entry: FileEntry | null): void;
	onDropFiles(dir: string, dt: DataTransfer): void;
}): ReactNode {
	const { t } = useTranslation();
	const [dropTarget, setDropTarget] = useState<string | null>(null);
	const [focusPath, setFocusPath] = useState<string | null>(null);
	const rows = useRef(new Map<string, HTMLDivElement>());
	const filter = useMemo(
		() => filterTree(rootPath, dirs, query),
		[rootPath, dirs, query],
	);

	const visible = useMemo(
		() => visibleItems(rootPath, dirs, expanded, filter),
		[rootPath, dirs, expanded, filter],
	);
	const index = useMemo(
		() => new Map(visible.map((v, i) => [v.entry.path, i])),
		[visible],
	);
	// roving tabindex：唯一可 Tab 进入的项 = 最近聚焦的项 → 已选中的项 → 第一项
	const tabbable =
		(focusPath !== null && index.has(focusPath) && focusPath) ||
		(selectedPath !== null && index.has(selectedPath) && selectedPath) ||
		visible[0]?.entry.path;

	const focusRow = (path: string | undefined) => {
		if (path === undefined) return;
		setFocusPath(path);
		rows.current.get(path)?.focus();
	};

	// 没有可用操作（只读来源的根）时不弹出空菜单
	const groupsFor = (entry: FileEntry | null): MenuGroup[] | null => {
		const actions = actionsFor(entry, caps);
		if (actions.length === 0) return null;
		return [
			{
				key: "file",
				items: actions.map((a) => ({
					key: a,
					icon: ACTION_ICON[a],
					label:
						a === "publish" ? t("publish.orbFile") : t(`files.actions.${a}`),
					danger: a === "delete",
					onSelect: () => {
						// 先把焦点还给行，后续对话框关闭时回到这里
						if (entry) focusRow(entry.path);
						onAction(a, entry);
					},
				})),
			},
		];
	};

	const treeRef = useContextTarget({
		items: (req) => {
			const row = req.target.closest('[role="treeitem"][data-path]');
			if (row) {
				const i = index.get(row.getAttribute("data-path") ?? "");
				const entry = i === undefined ? undefined : visible[i]?.entry;
				return entry ? groupsFor(entry) : null;
			}
			// 树里的空白处 = 当前根
			return req.target.getAttribute("role") === "tree"
				? groupsFor(null)
				: null;
		},
		panel: (req) => {
			const i = index.get(
				req.target
					.closest('[role="treeitem"][data-path]')
					?.getAttribute("data-path") ?? "",
			);
			const entry = i === undefined ? undefined : visible[i]?.entry;
			const dir = !entry || isDirEntry(entry);
			const path = entry?.path ?? rootPath;
			const at = path.lastIndexOf("/");
			const parent = path.slice(0, at) || "/";
			// 所在文件夹从根算起；就在根下的不写，根自己写全路径
			const where = entry
				? [
						dir ? "" : formatBytes(entry.size),
						parent === rootPath
							? ""
							: parent.startsWith(`${rootPath}/`)
								? parent.slice(rootPath.length + 1)
								: parent,
					]
						.filter(Boolean)
						.join(" · ")
				: path;
			return {
				title: path.slice(at + 1) || path,
				sub: where && <span className="truncate">{where}</span>,
				picture: (
					<span data-plain="">
						<FileTypeIcon
							name={entry?.name ?? path}
							kind={dir ? "dir" : entry.type === "symlink" ? "symlink" : "file"}
							size={24}
						/>
					</span>
				),
				tiles: dir
					? ["newFile", "newFolder", "upload", "rename"]
					: ["download", "share", "copyPath", "rename"],
			};
		},
	});

	const activate = (e: FileEntry) => (isDirEntry(e) ? onToggle(e) : onOpen(e));

	const onRowKeyDown = (ev: KeyboardEvent<HTMLDivElement>, e: FileEntry) => {
		// 行内按钮自己的按键不当作对行的操作
		if (ev.target !== ev.currentTarget) return;
		const i = index.get(e.path);
		if (i === undefined) return;
		const item = visible[i];
		const dir = isDirEntry(e);
		const open = dir && Boolean(expanded[e.path] || filter?.open.has(e.path));
		let handled = true;
		switch (ev.key) {
			case "ArrowDown":
				focusRow(visible[i + 1]?.entry.path);
				break;
			case "ArrowUp":
				focusRow(visible[i - 1]?.entry.path);
				break;
			case "Home":
				focusRow(visible[0]?.entry.path);
				break;
			case "End":
				focusRow(visible.at(-1)?.entry.path);
				break;
			case "ArrowRight":
				if (dir && !open) onToggle(e);
				else if (open && visible[i + 1]?.parent === e.path)
					focusRow(visible[i + 1]?.entry.path);
				break;
			case "ArrowLeft":
				if (open) onToggle(e);
				else if (item && item.parent !== rootPath) focusRow(item.parent);
				break;
			case "Enter":
			case " ":
				activate(e);
				break;
			default:
				handled = false;
		}
		if (handled) {
			ev.preventDefault();
			ev.stopPropagation();
		}
	};

	const dirty = (e: FileEntry) =>
		isDirEntry(e)
			? dirtyPaths.some((p) => p !== e.path && isWithin(p, e.path))
			: dirtyPaths.includes(e.path);

	const dropProps = (dir: string) =>
		caps.write && caps.upload
			? {
					onDragOver: (e: DragEvent) => {
						if (!e.dataTransfer.types.includes("Files")) return;
						e.preventDefault();
						e.stopPropagation();
						setDropTarget(dir);
					},
					onDragLeave: (e: DragEvent) => {
						e.stopPropagation();
						setDropTarget((d) => (d === dir ? null : d));
					},
					onDrop: (e: DragEvent) => {
						e.preventDefault();
						e.stopPropagation();
						setDropTarget(null);
						onDropFiles(dir, e.dataTransfer);
					},
				}
			: {};

	const renderDir = (path: string, depth: number, free = false): ReactNode => {
		const st = dirs[path];
		if (!st || st.status === "loading")
			return depth === 0 ? (
				<div className="px-2 py-1">
					<Skeleton variant="text" count={6} />
				</div>
			) : (
				<div className="py-1" style={{ paddingLeft: 10 + depth * 18 }}>
					<Spinner size={12} />
				</div>
			);
		if (st.status === "error")
			return (
				<div
					role="alert"
					className="flex items-start gap-2 py-1 pr-2 text-err text-xs"
					style={{ paddingLeft: 10 + depth * 18 }}
				>
					<span className="min-w-0 flex-1 break-words">
						{describeError(st.error, t)}
					</span>
					<button
						type="button"
						className="shrink-0 font-medium text-fg hover:underline"
						onClick={() => onRetry(path)}
					>
						{t("loadState.retry")}
					</button>
				</div>
			);
		const entries = shownEntries(st.entries, filter, free);
		if (entries.length === 0)
			return (
				<div style={{ paddingLeft: 10 + depth * 18 }}>
					<EmptyLine>
						{t(
							filter && depth === 0 ? "review.filter.empty" : "files.emptyDir",
						)}
					</EmptyLine>
				</div>
			);
		return (
			<>
				{entries.map((e) => renderEntry(e, depth, free))}
				{st.entries.length >= LIST_LIMIT && (
					<p
						className="py-1 text-warn text-xs"
						style={{ paddingLeft: 10 + depth * 18 }}
					>
						{t("files.listTruncated", { n: LIST_LIMIT })}
					</p>
				)}
			</>
		);
	};

	const renderEntry = (
		e: FileEntry,
		depth: number,
		free: boolean,
	): ReactNode => {
		const dir = isDirEntry(e);
		const open = dir && Boolean(expanded[e.path] || filter?.open.has(e.path));
		const mark = dir ? undefined : gitMarks?.files.get(e.path);
		const changed = dir && !open ? gitMarks?.dirs.get(e.path) : undefined;
		const selected = selectedPath === e.path;
		const item = visible[index.get(e.path) ?? -1];
		const tabIndex = tabbable === e.path ? 0 : -1;
		return (
			<div key={e.path} role="none">
				<div
					ref={(el) => {
						if (el) rows.current.set(e.path, el);
						else rows.current.delete(e.path);
					}}
					role="treeitem"
					// 名称只取文件名：行内按钮、大小等不进入树项的可访问名称
					aria-label={e.name}
					aria-expanded={dir ? Boolean(open) : undefined}
					aria-selected={selected}
					aria-level={depth + 1}
					aria-posinset={item?.posinset}
					aria-setsize={item?.setsize}
					tabIndex={tabIndex}
					data-path={e.path}
					className={`group flex min-h-8 cursor-pointer select-none items-center gap-1.5 rounded-md py-0.5 pr-1 text-[13.5px] pointer-coarse:min-h-[42px] pointer-coarse:text-[15px] transition-colors duration-150 ${selected ? "bg-hover font-medium text-fg" : "text-fg hover:bg-hover/60"} ${dropTarget === e.path ? "ring-1 ring-accent ring-inset" : ""}`}
					style={{ paddingLeft: 6 + depth * 18 }}
					onClick={() => {
						setFocusPath(e.path);
						activate(e);
					}}
					onFocus={() => setFocusPath(e.path)}
					onKeyDown={(ev) => onRowKeyDown(ev, e)}
					data-ctx-touch=""
					{...(dir ? dropProps(e.path) : {})}
				>
					<span className="flex w-3 shrink-0 justify-center text-faint">
						{dir && (
							<Icon name={open ? "chevronDown" : "chevronRight"} size={11} />
						)}
					</span>
					<FileTypeIcon
						name={e.name}
						kind={dir ? "dir" : e.type === "symlink" ? "symlink" : "file"}
						open={open}
						size={18}
					/>
					<span className="line-clamp-3 min-w-0 leading-[1.35] [overflow-wrap:anywhere]">
						{e.name}
						{e.type === "symlink" && (
							<span className="font-normal text-faint text-xs">{` → ${e.target ?? ""}`}</span>
						)}
					</span>
					{dirty(e) && (
						<span
							role="img"
							aria-label={t("files.unsaved")}
							title={t("files.unsaved")}
							className="mx-1 h-1.5 w-1.5 shrink-0 rounded-full bg-accent"
						/>
					)}
					{mark && (
						<span
							role="img"
							data-git={mark}
							aria-label={t(`review.git.${mark}`)}
							title={t(`review.git.${mark}`)}
							className="shrink-0"
						>
							<Badge tone={MARK_TONE[mark]}>{t(`files.git.${mark}`)}</Badge>
						</span>
					)}
					{changed !== undefined && (
						<span
							role="img"
							data-git="dir"
							aria-label={t("files.git.dirLabel", { count: changed })}
							title={t("files.git.dirLabel", { count: changed })}
							className="shrink-0"
						>
							<Badge tone="warn">
								{t("files.git.dir", { count: changed })}
							</Badge>
						</span>
					)}
					{!dir && (
						<span className="ml-auto shrink-0 pl-1 font-normal text-faint text-xs tabular-nums">
							{formatBytes(e.size)}
						</span>
					)}
					<IconButton
						icon="more"
						box="xs"
						data-dir={dir ? "" : undefined}
						tabIndex={tabIndex}
						label={t("files.actions.more", { name: e.name })}
						// 行悬停时已是 bg-hover，按钮再深一档才看得出
						className="data-dir:ml-auto opacity-0 hover:bg-active! focus-visible:opacity-100 group-hover:opacity-100 group-focus-visible:opacity-100 pointer-coarse:opacity-60"
						onClick={(ev) => {
							ev.stopPropagation();
							const r = ev.currentTarget.getBoundingClientRect();
							const groups = groupsFor(e);
							if (groups)
								openContextMenu({
									groups,
									x: r.right,
									y: r.bottom,
									trigger: "keyboard",
									restoreFocus: rows.current.get(e.path) ?? null,
								});
						}}
						// Enter / Space 只作用于按钮本身，不冒泡成对行的打开 / 展开
						onKeyDown={(ev) => ev.stopPropagation()}
					/>
				</div>
				{open && (
					// biome-ignore lint/a11y/useSemanticElements: WAI-ARIA tree 的子项分组，不是表单字段集
					<div role="group" className={filter ? undefined : "rail-drop"}>
						{renderDir(e.path, depth + 1, freeBelow(e, filter, free))}
					</div>
				)}
			</div>
		);
	};

	return (
		<div
			ref={treeRef}
			role="tree"
			aria-label={rootPath || "/"}
			className={`focus-inset min-h-full p-1 pb-8 ${dropTarget === rootPath ? "bg-accent/5 ring-1 ring-accent ring-inset" : ""}`}
			{...dropProps(rootPath)}
		>
			{renderDir(rootPath, 0)}
		</div>
	);
}
