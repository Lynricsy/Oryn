/**
 * 快速打开（命令面板的文件模式）：在线程的主仓库与关联仓库里按文件名找文件。
 * - 候选与输入框的 `@` 文件提及同源（Core `get_mention_candidates`，锁定文件类），保持 Core 的相关度顺序，文件在前、目录在后；
 *   每项标明属于主仓库还是哪个关联仓库。末尾可带 `:行`。选中目录是继续在里面找，不打开。
 * - 用方向键移动后，右栏临时预览高亮的文件（盖在原内容上，不改右栏的标签、开关与已选文件）；Enter 或点击才固定打开，
 *   Esc 或点遮罩收起预览、右栏恢复原样。右栏正显示有未保存改动的文件时不预览；窄屏没有右栏，也不预览。
 * - 候选只有属于当前查询时才可选（同 `@` 菜单）。orb 未就绪时只提示，不请求、不唤醒。
 */
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import {
	type KeyboardEvent,
	type ReactNode,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { mentionCandidatesQuery } from "../../api/mention-queries";
import {
	candidateValue,
	isDirectoryCandidate,
	type MentionCandidate,
	mentionCategory,
	shortcutScope,
} from "../../lib/mentions";
import { fold, matchFields, queryTerms } from "../../lib/palette-match";
import {
	absoluteInRoots,
	type FileOwner,
	locateFile,
	splitLineSuffix,
	type ThreadRoots,
	threadRootsQuery,
} from "../../lib/thread-files";
import { useDebounced } from "../../lib/use-debounced";
import { hasSidePanel, uiStore, useUi } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { LoadError, Skeleton } from "../ui/QueryState";
import { Highlighted, PaletteFrame } from "./PaletteFrame";
import { closePalette } from "./palette-state";

const DEBOUNCE_MS = 120;
/** 高亮停留多久才预览：按住方向键一路移过去时不逐个读文件 */
const PREVIEW_DELAY_MS = 120;

export interface FileRow {
	/** 绝对路径 */
	path: string;
	/** 继续在目录里找时的查询文字（以 `/` 结尾）；文件没有 */
	browse?: string;
	name: string;
	/** 所在目录（根内相对路径），在根目录下时为空串 */
	dir: string;
	owner: FileOwner;
	line?: number;
}

/** 候选 → 行：只留文件类，换算成绝对路径并认出所属仓库；文件在前、目录在后，各自保持 Core 的顺序。 */
export function fileRows(
	items: readonly MentionCandidate[],
	roots: ThreadRoots,
): FileRow[] {
	const files: FileRow[] = [];
	const dirs: FileRow[] = [];
	const seen = new Set<string>();
	for (const c of items) {
		if (mentionCategory(c.group) !== "files" || shortcutScope(c)) continue;
		const isDir = isDirectoryCandidate(c);
		const value = candidateValue(c).replace(/^@/, "").replace(/^"|"$/g, "");
		const { path: rel, line } = isDir
			? { path: value }
			: splitLineSuffix(value);
		const path = absoluteInRoots(rel, roots.workdir, roots);
		const at = path ? locateFile(path, roots) : null;
		if (!path || !at?.rel || seen.has(path)) continue;
		seen.add(path);
		const slash = at.rel.lastIndexOf("/");
		(isDir ? dirs : files).push({
			path,
			...(isDir ? { browse: value } : {}),
			name: at.rel.slice(slash + 1),
			dir: slash > 0 ? at.rel.slice(0, slash) : "",
			owner: at.owner,
			...(line ? { line } : {}),
		});
	}
	return [...files, ...dirs];
}

/** 输入 → Core 的提及 token：带空格、冒号等的查询用引号写法，免得被当成别的作用域。 */
export function fileToken(query: string): string {
	return /^[\w./~@+-]*$/.test(query)
		? `@${query}`
		: `@"${query.replaceAll('"', "")}`;
}

export function FilePalette({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const inputRef = useRef<HTMLInputElement>(null);
	const listRef = useRef<HTMLDivElement>(null);
	const listId = useId();
	const [q, setQ] = useState("");
	const [active, setActive] = useState(0);
	/** 用方向键挑过：之后预览一直跟着高亮项 */
	const [moved, setMoved] = useState(false);
	const orb = useOrbOf(threadId);
	const ready = orb?.state === "ready";
	const panelWidth = useUi((s) => s.panelWidth);
	const dirty = useUi((s) => s.fileDirty[threadId] === true);
	const [side] = useState(hasSidePanel);

	const { path: text, line } = splitLineSuffix(q.trim());
	const token = fileToken(text);
	const debounced = useDebounced(token, DEBOUNCE_MS);
	const core = useQuery({
		...mentionCandidatesQuery(
			threadId,
			debounced,
			debounced === "@" ? undefined : "files",
		),
		enabled: ready,
		placeholderData: keepPreviousData,
	});
	const roots = useQuery({
		...threadRootsQuery(orb?.id ?? "", threadId),
		enabled: ready,
	});
	const items = core.data?.items;
	const rows = useMemo(
		() => (ready && items && roots.data ? fileRows(items, roots.data) : []),
		[ready, items, roots.data],
	);
	const error = ready ? (core.error ?? roots.error) : null;
	const pending =
		ready &&
		!error &&
		(debounced !== token || core.isPlaceholderData || !items || !roots.data);
	const activeIndex = Math.min(active, Math.max(rows.length - 1, 0));
	const current = pending ? undefined : rows[activeIndex];
	const terms = useMemo(() => queryTerms(text), [text]);

	// biome-ignore lint/correctness/useExhaustiveDependencies: 查询变化时回到第一项
	useEffect(() => setActive(0), [q]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 高亮项变化即滚到可见
	useEffect(() => {
		listRef.current
			?.querySelector<HTMLElement>("[aria-selected=true]")
			?.scrollIntoView?.({ block: "nearest" });
	}, [activeIndex, rows]);

	// 预览跟随高亮的文件；等新结果时留着上一个，高亮的是目录或没有结果时收起
	const target = current && !current.browse ? current.path : undefined;
	const targetLine = line ?? current?.line;
	useEffect(() => {
		if (!moved || pending) return;
		if (!target) {
			uiStore.getState().previewFile(null);
			return;
		}
		const id = setTimeout(
			() =>
				uiStore.getState().previewFile({
					threadId,
					path: target,
					...(targetLine ? { line: targetLine } : {}),
				}),
			PREVIEW_DELAY_MS,
		);
		return () => clearTimeout(id);
	}, [moved, pending, target, targetLine, threadId]);
	// 固定打开时 `openFile` 已收起预览；其余关法都在这里恢复右栏
	useEffect(() => () => uiStore.getState().previewFile(null), []);

	const activate = (row: FileRow | undefined) => {
		if (!row || pending) return;
		if (row.browse) {
			setQ(row.browse);
			inputRef.current?.focus();
			return;
		}
		closePalette(false);
		uiStore.getState().setSidebar(false);
		uiStore.getState().openFile(threadId, row.path, line ?? row.line);
	};

	const move = (to: number) => {
		setActive(to);
		setMoved(true);
	};
	const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
		const last = rows.length - 1;
		switch (e.key) {
			case "ArrowDown":
				e.preventDefault();
				move(activeIndex >= last ? 0 : activeIndex + 1);
				break;
			case "ArrowUp":
				e.preventDefault();
				move(activeIndex <= 0 ? Math.max(last, 0) : activeIndex - 1);
				break;
			case "Enter":
				e.preventDefault();
				activate(current);
				break;
			case "Escape":
				e.preventDefault();
				e.stopPropagation();
				closePalette();
				break;
		}
	};

	const ownerLabel = (o: FileOwner) =>
		o.kind === "linked"
			? o.name
			: t(o.kind === "main" ? "quickOpen.main" : "files.roots.home");
	let note: ReactNode = null;
	if (!ready)
		note = t("quickOpen.notReady", {
			state: t(`orbState.${orb?.state ?? "deleted"}`),
		});
	else if (!error && !pending && rows.length === 0) note = t("quickOpen.empty");

	return (
		<PaletteFrame
			title={t("quickOpen.title")}
			placeholder={t("quickOpen.placeholder")}
			icon="fileText"
			query={q}
			maxLength={400}
			onQuery={setQ}
			onKeyDown={onKeyDown}
			inputRef={inputRef}
			listRef={listRef}
			listId={listId}
			activeId={rows[activeIndex] ? `${listId}-${activeIndex}` : undefined}
			escHint={t("palette.hints.close")}
			besideWidth={side ? panelWidth : 0}
		>
			{side && dirty && moved && (
				<p
					role="status"
					className="flex items-start gap-1.5 px-2.5 py-1.5 text-muted text-xs"
				>
					<Icon name="info" size={13} className="mt-0.5 shrink-0" />
					{t("quickOpen.dirtyNoPreview")}
				</p>
			)}
			{pending && rows.length === 0 && (
				<div className="px-2.5">
					<Skeleton variant="rows" count={4} />
				</div>
			)}
			{error && (
				<div className="flex flex-col gap-2 px-2.5 py-1.5">
					<LoadError query={core} onRetry={() => inputRef.current?.focus()} />
					<LoadError query={roots} onRetry={() => inputRef.current?.focus()} />
				</div>
			)}
			{note && (
				<p role="status" className="px-2.5 py-6 text-center text-faint text-sm">
					{note}
				</p>
			)}
			<div className={pending ? "opacity-60" : undefined}>
				{rows.map((row, i) => {
					const selected = i === activeIndex;
					const hit = matchFields(terms, [fold(row.name), fold(row.dir)]);
					return (
						<button
							key={row.path}
							id={`${listId}-${i}`}
							type="button"
							role="option"
							tabIndex={-1}
							aria-selected={selected}
							title={row.path}
							// 不抢输入框的焦点；指针移动（而非 enter）才改高亮
							onMouseDown={(e) => e.preventDefault()}
							onPointerMove={() => {
								if (!selected) setActive(i);
							}}
							onClick={() => activate(row)}
							className={`flex min-h-10 w-full items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-left text-sm transition-colors duration-100 ${selected ? "bg-hover" : ""}`}
						>
							<span className="grid w-4 shrink-0 place-items-center">
								{row.browse ? (
									<Icon name="folder" size={15} className="text-muted" />
								) : (
									<FileTypeIcon name={row.name} size={15} />
								)}
							</span>
							<span className="flex min-w-0 flex-1 items-baseline gap-2">
								<span className="max-w-full shrink-0 truncate text-fg">
									<Highlighted text={row.name} ranges={hit?.ranges[0]} />
									{row.browse && "/"}
								</span>
								<span className="min-w-0 truncate text-muted text-xs">
									<Highlighted text={row.dir} ranges={hit?.ranges[1]} />
								</span>
							</span>
							<span
								className={`flex max-w-[40%] shrink-0 items-center gap-1 text-xs ${row.owner.kind === "linked" ? "text-accent-ink" : "text-faint"}`}
							>
								{row.owner.kind === "linked" && (
									<Icon name="link" size={11} className="shrink-0" />
								)}
								<span className="truncate">{ownerLabel(row.owner)}</span>
							</span>
						</button>
					);
				})}
			</div>
		</PaletteFrame>
	);
}
