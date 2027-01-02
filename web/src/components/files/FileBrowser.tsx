/**
 * 通用文件浏览器：根切换器 + 文件树 + 预览 / 编辑 + 上传队列。
 * 线程 Files 面板（orb + agent 配置）与设置页的 agent 配置共用。
 * 容器宽 ≥720px 时左树右内容，否则列表 → 详情两级。
 * 刷新时机：展开目录、手动刷新、自己的变更之后、`refreshKey` 变化（由上层在 agent 活动后防抖触发）。
 * 来源不可写（`caps.write` 为 false，如停机 orb 的只读预览）时隐藏一切变更入口，文件以只读方式打开。
 * 目录请求按「来源 + 根」的代次与每个目录的请求序号校验，过期的结果（旧 orb、同目录更早的请求）一律丢弃。
 * 未保存的草稿在 `drafts` store 里，不随查看器卸载丢失；树上以圆点标出。
 * 给了 `artifactImporter` 时，该来源的 Office 文件可「转为 artifact」（树的菜单与查看器顶栏），完成后弹出带「打开」的提示。
 * 给了 `git` 时，该来源的树按当前根所在仓库的未提交改动加 Git 标记（随 `refreshKey` 与手动刷新重拉）。
 */
import {
	type AnimationEvent,
	Fragment,
	type ReactNode,
	useCallback,
	useEffect,
	useId,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Artifact } from "../../api/artifact-queries";
import { copyToClipboard } from "../../lib/clipboard";
import { confirmAction } from "../../lib/confirm";
import { confirmDiscard } from "../../lib/dialog-draft";
import {
	baseName,
	type FileEntry,
	type FileSource,
	isDirEntry,
	isWithin,
	joinPath,
	parentPath,
} from "../../lib/file-source";
import { isImeKeyEvent } from "../../lib/ime";
import { usePhone } from "../../lib/landscape";
import { showToast } from "../../state/toasts";
import { Icon } from "../ui/icons";
import { ManualCopy } from "../ui/ManualCopy";
import {
	Button,
	Dialog,
	EmptyState,
	ErrorText,
	IconButton,
	Menu,
	type MenuItem,
	Spinner,
	TextInput,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import {
	discardDraft,
	draftKey,
	dropDrafts,
	moveDrafts,
	useDraftPaths,
} from "./drafts";
import type { FinderKeys, FinderProps } from "./FileFinder";
import { FileOverlay } from "./FileOverlay";
import {
	type DirState,
	type FileAction,
	FileTree,
	filterTree,
} from "./FileTree";
import { FileViewer } from "./FileViewer";
import { copyFilePath, shareFile } from "./file-actions";
import { useGitMarks } from "./git-marks";
import {
	isOrbdOutdated,
	type RetryWait,
	useWidthAtLeast,
	withWakeRetry,
} from "./hooks";
import {
	batchFromDrop,
	batchFromFiles,
	UploadQueue,
	useUploads,
} from "./UploadQueue";

/** 左树右内容的最小容器宽度。 */
export const SPLIT_MIN_WIDTH = 720;
/** 占着整页的文件编辑：窄一点也左右分栏 */
const PAGE_SPLIT_MIN_WIDTH = 600;

interface Root {
	key: string;
	source: FileSource;
	label: string;
	/** 直接显示的名字（关联仓库的挂载名）；省略时显示 `label` 的译文 */
	name?: string;
	path: string;
}

interface SourceRoots {
	source: FileSource;
	roots: Root[];
	error: unknown;
}

interface Persisted {
	root?: string;
	selected?: string | null;
}

function readPersisted(storageKey: string): Persisted {
	try {
		return JSON.parse(
			localStorage.getItem(`oryn.files.${storageKey}`) ?? "{}",
		) as Persisted;
	} catch {
		return {};
	}
}

/** `path` 与 `top` 之间的各级目录，从外到内，不含两端。 */
function dirsAbove(path: string, top: string): string[] {
	const chain: string[] = [];
	for (
		let p = parentPath(path);
		p !== "" && p !== top && isWithin(p, top);
		p = parentPath(p)
	)
		chain.unshift(p);
	return chain;
}

type NameDialog = {
	kind: "newFile" | "newFolder" | "rename";
	entry: FileEntry | null;
	dir: string;
};

/** 名称输入校验：不得为空、不得含 `..` 段；仅新建文件允许 `/`（自动建父目录）。 */
function nameError(name: string, allowSlash: boolean): string | null {
	const n = name.trim();
	if (!n) return "files.dialog.nameRequired";
	if (!allowSlash && n.includes("/")) return "files.dialog.noSlash";
	if (n.split("/").some((seg) => seg === ".." || seg === "." || seg === ""))
		return "files.dialog.invalidName";
	return null;
}

/** 「发布为公开链接」：只对 `sourceId` 这个来源（orb）的文件开放；`run` 返回公开 URL。 */
export interface FilePublisher {
	sourceId: string;
	run(path: string): Promise<string>;
}

/** 「转为 artifact」：只对 `sourceId` 这个来源的 Office 文件开放；`run` 导入并回新 artifact，`open` 打开它。 */
export interface FileArtifactImporter {
	sourceId: string;
	run(path: string, name: string, size: number): Promise<Artifact>;
	open(a: Artifact): void;
}

export function FileBrowser({
	sources,
	storageKey,
	refreshKey = 0,
	publisher,
	artifactImporter,
	renderError,
	openFirst = false,
	overlay = false,
	openPath,
	onOpened,
	onDirtyChange,
	offline,
	finder,
	git,
}: {
	sources: FileSource[];
	storageKey: string;
	/** 这个来源（orb）的树显示 Git 标记：按线程请求 orb 的 git 状态 */
	git?: { sourceId: string; orbId: string; threadId: string };
	/** 变化时刷新已展开的目录 */
	refreshKey?: number;
	publisher?: FilePublisher;
	artifactImporter?: FileArtifactImporter;
	/** 来源取根失败时的自定义提示（如停机预览不可用时附带唤醒按钮）；返回 null 则用缺省的错误文案 */
	renderError?(error: unknown, retry: () => void): ReactNode;
	/** 左树右内容时，没有选中的文件就打开根目录里的第一个 */
	openFirst?: boolean;
	/** 占着整页：手机上点开的文件铺满整屏，有没保存的改动先问再退回，上次看的文件不自己弹出来；别的窄窗口早一点分栏 */
	overlay?: boolean;
	/** 外部请求打开的文件（绝对路径）；`n` 变化即重新处理一次；`line` 给出时以源码打开并跳到该行 */
	openPath?: { path: string; n: number; line?: number };
	/** 第 `n` 个 `openPath` 处理完毕（已打开，或不在任何根下而放弃）；被更新的请求取代时不回调 */
	onOpened?(n: number): void;
	/** 正显示的文件有没有未保存的改动；卸载时报 false。保持稳定（变化会重新报一次） */
	onDirtyChange?(dirty: boolean): void;
	/** 机器停着：这个来源只能看，搜索也只在读过的目录里找；`action` 是「唤醒」一类的动作 */
	offline?: { sourceId: string; action: ReactNode };
	/** 这个来源（orb）能搜整个仓库；没有时搜索框只筛已读到的目录 */
	finder?: { sourceId: string; render(p: FinderProps): ReactNode } | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const hostRef = useRef<HTMLDivElement>(null);
	const splitAt = overlay ? PAGE_SPLIT_MIN_WIDTH : SPLIT_MIN_WIDTH;
	const wide = useWidthAtLeast(hostRef, splitAt, splitAt);
	const phone = usePhone();
	const cover = overlay && phone;
	const split = wide && !cover;

	const [sourceRoots, setSourceRoots] = useState<SourceRoots[] | null>(null);
	const [wait, setWait] = useState<RetryWait | null>(null);
	const [persisted, setPersisted] = useState<Persisted>(() =>
		readPersisted(storageKey),
	);
	const [dirs, setDirs] = useState<Record<string, DirState>>({});
	const [expanded, setExpanded] = useState<Record<string, boolean>>({});
	const [dialog, setDialog] = useState<NameDialog | null>(null);
	const [name, setName] = useState("");
	const [opError, setOpError] = useState<unknown>(null);
	/** 操作成功后的一行提示（发布后「已复制公开链接」） */
	// 最近一次发布：公开链接，以及自动复制是否真的成功（失败时留下链接手动复制）
	const [published, setPublished] = useState<{
		url: string;
		copied: boolean;
	} | null>(null);
	const [busy, setBusy] = useState(false);
	const [rootsKey, setRootsKey] = useState(0);
	/** 外部请求要跳到的行：只对请求打开的那个文件生效，换了文件即作废 */
	const [jump, setJump] = useState<{
		path: string;
		line: number;
		n: number;
	} | null>(null);
	const fileInput = useRef<HTMLInputElement>(null);
	const nameId = useId();
	const uploadDir = useRef<string>("");
	const [query, setQuery] = useState("");
	const finderKeys = useRef<FinderKeys | null>(null);
	const finderJump = useRef(0);

	// biome-ignore lint/correctness/useExhaustiveDependencies: rootsKey 触发重试
	useEffect(() => {
		let cancelled = false;
		setSourceRoots(null);
		void Promise.all(
			sources.map(async (source): Promise<SourceRoots> => {
				try {
					const roots = await withWakeRetry(
						() => source.roots(),
						(w) => {
							if (!cancelled) setWait(w);
						},
					);
					return {
						source,
						roots: roots.map((r) => ({
							...r,
							source,
							key: `${source.id}|${r.path}`,
						})),
						error: null,
					};
				} catch (error) {
					return { source, roots: [], error };
				}
			}),
		).then((r) => {
			if (!cancelled) setSourceRoots(r);
		});
		return () => {
			cancelled = true;
		};
	}, [sources, rootsKey]);

	const allRoots = useMemo(
		() => sourceRoots?.flatMap((s) => s.roots) ?? [],
		[sourceRoots],
	);
	const root: Root | undefined =
		allRoots.find((r) => r.key === persisted.root) ?? allRoots[0];
	const selected =
		root && persisted.root === root.key ? (persisted.selected ?? null) : null;
	const failed = sourceRoots?.filter((s) => s.error) ?? [];

	const persist = useCallback(
		(p: Persisted) => {
			setPersisted(p);
			try {
				localStorage.setItem(`oryn.files.${storageKey}`, JSON.stringify(p));
			} catch {
				// 隐私模式等不可写时只保留在内存
			}
		},
		[storageKey],
	);

	const source = root?.source;
	const rootPath = root?.path;
	const draftPaths = useDraftPaths(source?.id);
	const dirty = selected !== null && draftPaths.includes(selected);
	useEffect(() => {
		if (!dirty) return;
		onDirtyChange?.(true);
		return () => onDirtyChange?.(false);
	}, [dirty, onDirtyChange]);
	// 手动刷新也重拉 Git 标记
	const [gitTick, setGitTick] = useState(0);
	const gitMarks = useGitMarks(
		git && source?.id === git.sourceId ? git : null,
		rootPath,
		refreshKey + gitTick,
	);

	// 「来源 + 根」的代次：换根时递增，之前发出的目录请求结果作废
	const generation = useRef(0);
	// 每个目录最近一次请求的序号：同目录的并发请求只认最后一个
	const dirRequests = useRef(new Map<string, number>());
	const requestSeq = useRef(0);

	const loadDir = useCallback(
		async (path: string) => {
			if (!source) return;
			const gen = generation.current;
			const n = ++requestSeq.current;
			dirRequests.current.set(path, n);
			const current = () =>
				gen === generation.current && dirRequests.current.get(path) === n;
			setDirs((d) =>
				d[path]?.status === "ok" ? d : { ...d, [path]: { status: "loading" } },
			);
			try {
				const entries = await withWakeRetry(
					() => source.list(path),
					(w) => {
						if (gen === generation.current) setWait(w);
					},
				);
				if (current())
					setDirs((d) => ({ ...d, [path]: { status: "ok", entries } }));
			} catch (error) {
				if (current())
					setDirs((d) => ({ ...d, [path]: { status: "error", error } }));
			}
		},
		[source],
	);

	// 换根：作废旧请求、清空树状态并加载根目录
	useEffect(() => {
		generation.current++;
		dirRequests.current.clear();
		setDirs({});
		setExpanded({});
		if (rootPath !== undefined) void loadDir(rootPath);
	}, [rootPath, loadDir]);

	// 外部请求打开文件：先切到包含它的根（取最深的一个），再逐级展开父目录并选中
	const openedN = useRef<number | null>(null);
	// 最新的请求序号：逐级加载目录是异步的，等待期间来了新请求就放弃旧的（不选中、不回调）
	const latestN = useRef(openPath?.n);
	latestN.current = openPath?.n;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在请求、根列表与当前根变化时处理
	useEffect(() => {
		if (!openPath || allRoots.length === 0 || openedN.current === openPath.n)
			return;
		const { path, n } = openPath;
		let owner: Root | undefined;
		// 路径为空的根（Agent 配置）是相对路径空间，不收绝对路径
		for (const r of allRoots)
			if (
				r.path !== "" &&
				isWithin(path, r.path) &&
				(!owner || r.path.length > owner.path.length)
			)
				owner = r;
		if (!owner) {
			openedN.current = n;
			onOpened?.(n);
			return;
		}
		setJump(
			openPath.line === undefined ? null : { path, line: openPath.line, n },
		);
		if (owner.key !== root?.key) {
			// 换根后 rootPath 变化，本 effect 重跑时走下面的分支
			persist({ root: owner.key, selected: path });
			return;
		}
		openedN.current = n;
		const top = owner.path;
		void (async () => {
			for (const p of dirsAbove(path, top)) {
				if (latestN.current !== n) return;
				expandTo(p);
				await loadDir(p);
			}
			if (latestN.current !== n) return;
			select(path);
			onOpened?.(n);
		})();
	}, [openPath?.n, allRoots, rootPath]);

	const expandedRef = useRef(expanded);
	expandedRef.current = expanded;
	const refreshAll = useCallback(() => {
		if (rootPath === undefined) return;
		setGitTick((n) => n + 1);
		void loadDir(rootPath);
		for (const [p, open] of Object.entries(expandedRef.current))
			if (open) void loadDir(p);
	}, [rootPath, loadDir]);

	const firstRefresh = useRef(true);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在 refreshKey 变化时刷新
	useEffect(() => {
		if (firstRefresh.current) {
			firstRefresh.current = false;
			return;
		}
		refreshAll();
	}, [refreshKey]);

	// 同一批上传多个文件到同一目录时合并刷新请求，避免每完成一个文件重拉一次目录（WU2-20）
	const uploadRefreshDirs = useRef(new Set<string>());
	const uploadRefreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
	useEffect(
		() => () => {
			if (uploadRefreshTimer.current !== null) {
				clearTimeout(uploadRefreshTimer.current);
				uploadRefreshTimer.current = null;
			}
			uploadRefreshDirs.current.clear();
		},
		[],
	);
	const uploads = useUploads((dir) => {
		uploadRefreshDirs.current.add(dir);
		if (uploadRefreshTimer.current !== null) return;
		uploadRefreshTimer.current = setTimeout(() => {
			uploadRefreshTimer.current = null;
			const dirs = [...uploadRefreshDirs.current];
			uploadRefreshDirs.current.clear();
			for (const d of dirs) void loadDir(d);
		}, 120);
	});

	// 整屏打开只跟主人的动作走：上次看的、左树右内容时自动打开的第一个都不算
	const [opened, setOpened] = useState(false);
	const select = (path: string | null, byOwner = true) => {
		if (!root) return;
		setOpened(path !== null && byOwner);
		// 函数式更新：外部打开请求的异步链里拿到的是旧闭包
		setJump((j) => (j && j.path !== path ? null : j));
		persist({ root: root.key, selected: path });
	};
	/** 列表和文件分两级时，点开、返回各放一段过渡；放完就摘掉，免得侧栏再露出来时重放 */
	const [move, setMove] = useState("");
	const go = (path: string | null) => {
		if (!split && !cover)
			setMove(path === null ? "rail-return" : "rail-page-in");
		select(path);
	};
	const onAnimationEnd = (e: AnimationEvent) => {
		if (e.target === e.currentTarget) setMove("");
	};

	const rootDir = rootPath === undefined ? undefined : dirs[rootPath];
	const first =
		openFirst && split && !selected && rootDir?.status === "ok"
			? rootDir.entries.find((e) => !isDirEntry(e))?.path
			: undefined;
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在该打开的文件变化时处理；与列表同一次提交，之后的点击不会被它顶掉
	useLayoutEffect(() => {
		if (first !== undefined) select(first, false);
	}, [first]);

	const back = async () => {
		if (!cover) return go(null);
		if (dirty && source && selected) {
			if (!(await confirmDiscard(t))) return;
			discardDraft(draftKey(source.id, selected));
		}
		// 选中的先留着：滑出去的这一下里还要画它
		setOpened(false);
	};

	const download = (path: string) => {
		const url = source?.downloadUrl(path);
		if (!url) return;
		const a = document.createElement("a");
		a.href = url;
		a.download = baseName(path);
		document.body.appendChild(a);
		a.click();
		a.remove();
	};

	const run = async (fn: () => Promise<void>) => {
		setBusy(true);
		setOpError(null);
		setPublished(null);
		try {
			await fn();
			return true;
		} catch (e) {
			setOpError(e);
			return false;
		} finally {
			setBusy(false);
		}
	};

	// 查看器里没有现成的条目时（只有路径）先 stat 取名字与大小
	const toArtifact = (path: string, entry?: FileEntry) => {
		if (!source || !artifactImporter) return;
		void run(async () => {
			const e = entry ?? (await source.stat(path));
			const a = await artifactImporter.run(path, e.name, e.size);
			showToast({
				text: t("files.toArtifactDone", { title: a.title }),
				action: {
					label: t("artifacts.menu.open"),
					run: () => artifactImporter.open(a),
				},
			});
		});
	};

	const onAction = (action: FileAction, entry: FileEntry | null) => {
		if (!source || rootPath === undefined) return;
		const dir = entry
			? isDirEntry(entry)
				? entry.path
				: parentPath(entry.path)
			: rootPath;
		switch (action) {
			case "newFile":
			case "newFolder":
				setName("");
				setDialog({ kind: action, entry: null, dir });
				return;
			case "rename":
				if (!entry) return;
				setName(entry.name);
				setDialog({ kind: "rename", entry, dir: parentPath(entry.path) });
				return;
			case "delete":
				if (entry) void doDelete(entry);
				return;
			case "download":
				if (entry) download(entry.path);
				return;
			case "share":
				if (entry) void run(() => shareFile(source, entry));
				return;
			case "copyPath":
				if (entry) void copyFilePath(entry.path, t);
				return;
			case "publish":
				if (!entry || !publisher) return;
				void run(async () => {
					const url = await publisher.run(entry.path);
					setPublished({ url, copied: await copyToClipboard(url) });
				});
				return;
			case "toArtifact":
				if (entry) toArtifact(entry.path, entry);
				return;
			case "upload":
				uploadDir.current = dir;
				fileInput.current?.click();
				return;
		}
	};

	const expandTo = (dir: string) => {
		if (rootPath === undefined || dir === rootPath) return;
		setExpanded((e) => ({ ...e, [dir]: true }));
	};

	/** 从外到内逐级展开并读取 */
	const openDirs = async (chain: readonly string[]) => {
		for (const p of chain) {
			expandTo(p);
			await loadDir(p);
		}
	};

	const submitName = async () => {
		if (!dialog || !source) return;
		const n = name.trim();
		const ok = await run(async () => {
			if (dialog.kind === "rename" && dialog.entry) {
				const to = joinPath(dialog.dir, n);
				if (to === dialog.entry.path) return;
				await source.rename(dialog.entry.path, to);
				moveDrafts(source.id, dialog.entry.path, to);
				if (selected && isWithin(selected, dialog.entry.path))
					select(to + selected.slice(dialog.entry.path.length));
				await loadDir(dialog.dir);
				return;
			}
			const target = joinPath(dialog.dir, n);
			if (dialog.kind === "newFolder") {
				await source.mkdir(target);
			} else {
				if (n.includes("/") && source.caps.mkdir)
					await source.mkdir(parentPath(target));
				await source.write(target, "", { overwrite: false });
				select(target);
			}
			await loadDir(dialog.dir);
			expandTo(dialog.dir);
			// 新建文件的路径带子目录时，逐级展开并加载到其所在目录
			await openDirs(dirsAbove(target, dialog.dir));
		});
		// 等的时候可能已经关掉它、开了另一个
		if (ok) setDialog((d) => (d === dialog ? null : d));
	};

	const doDelete = async (entry: FileEntry) => {
		const dir = isDirEntry(entry);
		if (
			!(await confirmAction({
				title: t(
					dir ? "files.dialog.deleteDirTitle" : "files.dialog.deleteTitle",
					{
						name: entry.name,
					},
				),
				body: t(
					dir ? "files.dialog.deleteDirBody" : "files.dialog.deleteBody",
					{
						path: entry.path,
					},
				),
				action: t("common.delete"),
				danger: true,
			}))
		)
			return;
		await run(async () => {
			if (!source) return;
			await source.remove(entry.path);
			dropDrafts(source.id, entry.path);
			const parent = parentPath(entry.path) || (rootPath ?? "");
			// 先从列表里去掉：重新读目录之前，openFirst 不能又选中刚删的文件
			setDirs((d) => {
				const dir = d[parent];
				return dir?.status === "ok"
					? {
							...d,
							[parent]: {
								...dir,
								entries: dir.entries.filter((e) => e.path !== entry.path),
							},
						}
					: d;
			});
			if (selected && isWithin(selected, entry.path)) select(null);
			await loadDir(parent);
		});
	};

	const dialogErr = dialog ? nameError(name, dialog.kind === "newFile") : null;

	const caps = source && {
		...source.caps,
		publish: publisher?.sourceId === source.id,
		toArtifact: artifactImporter?.sourceId === source.id,
	};
	const refresh: MenuItem = {
		key: "refresh",
		icon: "refresh",
		label: t("files.actions.refresh"),
		onSelect: refreshAll,
	};
	const add: MenuItem[] = [];
	if (caps?.write) {
		if (caps.upload)
			add.push({
				key: "upload",
				icon: "upload",
				label: t("files.actions.upload"),
				onSelect: () => onAction("upload", null),
			});
		add.push({
			key: "newFile",
			icon: "filePlus",
			label: t("files.actions.newFile"),
			onSelect: () => onAction("newFile", null),
		});
		if (caps.mkdir)
			add.push({
				key: "newFolder",
				icon: "folderPlus",
				label: t("files.actions.newFolder"),
				onSelect: () => onAction("newFolder", null),
			});
		add.push({ ...refresh, divider: true });
	}

	const rootName = (r: Root) => r.name ?? t(r.label as "files.roots.home");
	const q = query.trim();
	const stopped = offline !== undefined && offline.sourceId === source?.id;
	/** 停机时搜不到：只留一个空状态，不再摆横幅和另一个「唤醒」 */
	const offlineMiss =
		stopped &&
		q !== "" &&
		rootDir?.status === "ok" &&
		filterTree(rootPath ?? "", dirs, q)?.show.size === 0;
	const header = (
		<div className="@container shrink-0">
			<div className="flex items-center gap-1.5 px-2.5 py-2">
				{root && allRoots.length > 1 && (
					<Menu
						align="left"
						items={allRoots.map((r) => ({
							key: r.key,
							label: rootName(r),
							checked: r.key === root.key,
							title: r.path || undefined,
							onSelect: () => {
								setQuery("");
								persist({ root: r.key, selected: null });
							},
						}))}
						trigger={(p) => (
							<Button
								variant="soft"
								size="sm"
								icon="folder"
								className="max-w-40 shrink-0 pointer-coarse:h-10"
								aria-label={t("files.roots.switch", { name: rootName(root) })}
								title={root.path || undefined}
								{...p}
							>
								<span className="@max-[18rem]:hidden min-w-0 truncate">
									{rootName(root)}
								</span>
								<Icon name="chevronDown" size={11} aria-hidden />
							</Button>
						)}
					/>
				)}
				<label className="flex h-8 min-w-0 flex-1 items-center gap-1.5 rounded-md border border-border bg-raised pr-1 pl-2.5 text-faint transition-[border-color,box-shadow] duration-150 has-[input:focus]:border-accent has-[input:focus]:ring-3 has-[input:focus]:ring-accent/20 pointer-coarse:h-10">
					<Icon name="search" size={14} className="shrink-0" aria-hidden />
					<input
						type="search"
						aria-label={t("files.find.label")}
						placeholder={t("files.find.label")}
						spellCheck={false}
						autoCapitalize="off"
						autoCorrect="off"
						value={query}
						onChange={(e) => setQuery(e.target.value)}
						onKeyDown={(e) => {
							if (isImeKeyEvent(e.nativeEvent)) return;
							if (e.key === "Escape" && query) {
								e.stopPropagation();
								setQuery("");
							} else if (q) finderKeys.current?.(e);
						}}
						className="h-full min-w-0 flex-1 bg-transparent text-[13.5px] text-fg outline-none placeholder:text-faint focus-visible:outline-none pointer-coarse:text-base [&::-webkit-search-cancel-button]:hidden"
					/>
					{query && (
						<IconButton
							icon="close"
							box="xs"
							size={12}
							label={t("files.find.clear")}
							onClick={() => setQuery("")}
						/>
					)}
				</label>
				{!offlineMiss && offline?.action}
				{add.length > 0 ? (
					<Menu
						items={add}
						trigger={(p) => (
							<Button
								variant="soft"
								size="sm"
								icon="plus"
								aria-label={t("files.actions.add")}
								className="shrink-0 pointer-coarse:h-10"
								{...p}
							>
								<span className="@max-[18rem]:hidden">
									{t("files.actions.add")}
								</span>
							</Button>
						)}
					/>
				) : (
					source && (
						<IconButton
							icon="refresh"
							label={t("files.actions.refresh")}
							onClick={refreshAll}
						/>
					)
				)}
			</div>
		</div>
	);

	const empty = rootDir?.status === "ok" && rootDir.entries.length === 0 && !q;
	const tree =
		source && rootPath !== undefined && caps ? (
			<>
				{empty && (
					<EmptyState
						icon="folder"
						title={t("files.emptyRoot")}
						action={
							caps.write &&
							caps.upload && (
								<Button
									variant="accent"
									icon="upload"
									onClick={() => onAction("upload", null)}
								>
									{t("files.actions.upload")}
								</Button>
							)
						}
					/>
				)}
				<div hidden={empty} className="min-h-full">
					<FileTree
						rootPath={rootPath}
						dirs={dirs}
						expanded={expanded}
						selectedPath={cover ? null : selected}
						dirtyPaths={draftPaths}
						gitMarks={gitMarks}
						caps={caps}
						query={q}
						onToggle={(e) => {
							const open = !expanded[e.path];
							setExpanded((x) => ({ ...x, [e.path]: open }));
							if (open) void loadDir(e.path);
						}}
						onRetry={(dir) => void loadDir(dir)}
						onOpen={(e) => go(e.path)}
						onAction={onAction}
						onDropFiles={(dir, dt) => {
							void batchFromDrop(dt, dir).then(
								(batch) =>
									run(async () => {
										if (batch.dropped > 0)
											throw new Error(
												t("files.upload.tooMany", { n: batch.dropped }),
											);
										if (source) await uploads.enqueue(batch, source);
									}),
								setOpError,
							);
						}}
					/>
				</div>
			</>
		) : null;
	const list = offlineMiss ? (
		<EmptyState
			icon="search"
			title={t("files.offline.searched")}
			action={offline?.action}
		/>
	) : q &&
		rootPath !== undefined &&
		finder &&
		finder.sourceId === source?.id ? (
		finder.render({
			query: q,
			rootPath,
			fallback: tree,
			keys: finderKeys,
			onOpen: (path, line) => {
				setJump(
					line === undefined ? null : { path, line, n: ++finderJump.current },
				);
				go(path);
			},
			onReveal: (dir) => {
				setQuery("");
				void openDirs([...dirsAbove(dir, rootPath), dir]);
			},
		})
	) : (
		tree
	);

	const viewer =
		source && selected ? (
			<FileViewer
				key={`${source.id}|${selected}`}
				source={source}
				path={selected}
				jumpTo={jump?.path === selected ? jump : undefined}
				onBack={split ? undefined : () => void back()}
				onDownload={download}
				onToArtifact={
					artifactImporter?.sourceId === source.id
						? (p) => toArtifact(p)
						: undefined
				}
				rootPath={rootPath}
				readOnly={!source.caps.write}
				onSaved={() => void loadDir(parentPath(selected) || (rootPath ?? ""))}
			/>
		) : (
			<div className="flex h-full items-center justify-center">
				<EmptyState icon="fileText" title={t("files.pick")} />
			</div>
		);

	const waitText =
		wait === "indexing" ? t("files.offline.indexing") : t("files.waking");
	const retryRoots = () => setRootsKey((k) => k + 1);

	let body: ReactNode;
	if (!sourceRoots) {
		body = wait ? (
			<div className="flex items-center gap-2 p-3 text-muted text-sm">
				<Spinner />
				{waitText}
			</div>
		) : (
			<div className="p-3">
				<Skeleton variant="text" count={6} />
			</div>
		);
	} else if (!root) {
		const e = failed[0]?.error;
		body = isOrbdOutdated(e) ? (
			<EmptyState icon="alert" title={t("files.outdated")} />
		) : (
			(renderError?.(e, retryRoots) ?? (
				<div className="p-3">
					<LoadError
						query={{ error: e, isFetching: false, refetch: retryRoots }}
					/>
				</div>
			))
		);
	} else if (split) {
		body = (
			<div className="flex min-h-0 flex-1">
				<div className="w-[min(18rem,40%)] shrink-0 overflow-y-auto border-border border-r">
					{list}
				</div>
				<div className="min-w-0 flex-1">{viewer}</div>
			</div>
		);
	} else if (cover) {
		body = (
			<>
				<div className="min-h-0 flex-1 overflow-y-auto">{list}</div>
				<FileOverlay
					open={opened && selected !== null}
					label={baseName(selected ?? "")}
					onBack={() => void back()}
				>
					{viewer}
				</FileOverlay>
			</>
		);
	} else {
		body = selected ? (
			<div
				onAnimationEnd={onAnimationEnd}
				className={`min-h-0 flex-1 ${move === "rail-page-in" ? move : ""}`}
			>
				{viewer}
			</div>
		) : (
			<div
				onAnimationEnd={onAnimationEnd}
				className={`min-h-0 flex-1 overflow-y-auto ${move === "rail-return" ? move : ""}`}
			>
				{list}
			</div>
		);
	}

	return (
		<div ref={hostRef} className="flex h-full min-h-0 flex-col">
			{/* 列表与内容分两级时，看文件的那一级自带返回和标题，不再压着这一条 */}
			{(split || cover || !selected) && header}
			{(split || cover || !selected) && stopped && !offlineMiss && (
				<p className="mx-2.5 mb-1.5 rounded-md bg-raised px-3 py-1.5 text-muted text-xs">
					{q ? t("files.offline.searched") : t("files.offline.banner")}
				</p>
			)}
			{wait && sourceRoots && (
				<p className="flex shrink-0 items-center gap-1.5 bg-warn/8 px-3 py-1.5 text-warn text-xs">
					<Spinner size={12} />
					{waitText}
				</p>
			)}
			{failed.length > 0 && root && (
				<div className="shrink-0 px-3 py-1.5 text-xs">
					{failed.map((f) =>
						isOrbdOutdated(f.error) ? (
							<p
								key={f.source.id}
								className="flex items-center gap-1.5 text-warn"
							>
								<Icon name="alert" size={13} className="shrink-0" />
								{t("files.outdated")}
							</p>
						) : (
							<Fragment key={f.source.id}>
								{renderError?.(f.error, retryRoots) ?? (
									<LoadError
										query={{
											error: f.error,
											isFetching: false,
											refetch: retryRoots,
										}}
									/>
								)}
							</Fragment>
						),
					)}
				</div>
			)}
			{opError ? (
				<div className="shrink-0 px-3 py-1">
					<ErrorText error={opError} />
				</div>
			) : null}
			{published && (
				<div className="flex shrink-0 flex-col gap-1.5 bg-ok/10 py-1 pr-1 pl-3">
					<div
						role="status"
						className="flex items-center gap-2 text-ok-ink text-xs"
					>
						<Icon name="checkCircle" size={13} className="shrink-0 text-ok" />
						<span className="min-w-0 flex-1">
							{published.copied
								? t("publish.orbFileDone")
								: t("publish.orbFilePublished")}
						</span>
						<Button
							size="sm"
							variant="ghost"
							onClick={() => setPublished(null)}
						>
							{t("common.dismiss")}
						</Button>
					</div>
					{!published.copied && (
						<div className="pr-2 pb-1.5">
							<ManualCopy
								text={published.url}
								label={t("publish.urlLabel")}
								message={t("publish.copyFailed")}
							/>
						</div>
					)}
				</div>
			)}
			{body}
			<UploadQueue uploads={uploads} />
			<input
				ref={fileInput}
				type="file"
				multiple
				hidden
				data-testid="file-upload-input"
				onChange={(e) => {
					const files = e.target.files ? Array.from(e.target.files) : [];
					e.target.value = "";
					if (files.length === 0) return;
					if (!source) return;
					void run(() =>
						uploads.enqueue(
							batchFromFiles(files, uploadDir.current || (rootPath ?? "")),
							source,
						),
					);
				}}
			/>
			<Dialog
				open={dialog !== null}
				onClose={() => setDialog(null)}
				title={dialog ? t(`files.dialog.${dialog.kind}Title`) : ""}
				footer={
					<>
						<Button onClick={() => setDialog(null)}>
							{t("common.cancel")}
						</Button>
						<Button
							variant="primary"
							pending={busy}
							disabled={dialogErr !== null}
							onClick={() => void submitName()}
						>
							{dialog?.kind === "rename"
								? t("files.actions.rename")
								: t("common.create")}
						</Button>
					</>
				}
			>
				<form
					onSubmit={(e) => {
						e.preventDefault();
						if (!dialogErr) void submitName();
					}}
				>
					<label htmlFor={nameId} className="flex flex-col gap-1 text-sm">
						<span className="text-muted text-xs">
							{t("files.dialog.nameIn", { dir: dialog?.dir || "/" })}
						</span>
						<TextInput
							id={nameId}
							autoFocus
							aria-label={t("files.dialog.name")}
							className="font-mono"
							value={name}
							onChange={(e) => setName(e.target.value)}
						/>
					</label>
					{name.trim() && dialogErr && (
						<p className="mt-1 text-err text-xs">
							{t(dialogErr as "files.dialog.invalidName")}
						</p>
					)}
					<ErrorText error={opError} />
				</form>
			</Dialog>
		</div>
	);
}
