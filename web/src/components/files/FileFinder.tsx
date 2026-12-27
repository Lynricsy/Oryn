/**
 * 文件面板搜索框的结果：在当前仓库里按文件名或按内容找。
 * - 文件名与「快速打开」同源（Core 的提及候选），整个仓库都搜得到；目录点了是在树里展开它。
 * - 内容搜当前工作区（含未提交改动）；正则、大小写、按提交搜在「更多条件」里（内容搜索弹窗）。
 * - 主目录这类不在仓库里的根、以及 orb 没就绪时，接口搜不了：用 `fallback`（在已读到的目录里筛）。
 * 焦点一直在搜索框里：上下键与回车由 `keys` 转过来。
 */
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import {
	type KeyboardEvent,
	type ReactNode,
	type RefObject,
	useEffect,
	useId,
	useImperativeHandle,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { mentionCandidatesQuery } from "../../api/mention-queries";
import { runAction, useAvailableActions } from "../../lib/actions";
import { isWithin } from "../../lib/file-source";
import { searchOrbFiles } from "../../lib/search-api";
import { splitLineSuffix, threadRootsQuery } from "../../lib/thread-files";
import { useDebounced } from "../../lib/use-debounced";
import { openContentSearch } from "../../state/content-search";
import { useThread } from "../../state/stores";
import { fileRows, fileToken } from "../palette/FilePalette";
import { SearchResults } from "../search/SearchResults";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { EmptyLine, LoadError, Skeleton } from "../ui/QueryState";
import { Segmented } from "../ui/Segmented";

const DEBOUNCE_MS = 200;
/** 内容搜索一次最多取的命中行数，同内容搜索弹窗 */
const LIMIT = 200;
const MODES = ["name", "text"] as const;
type Mode = (typeof MODES)[number];

export type FinderKeys = (e: KeyboardEvent<HTMLInputElement>) => void;

export interface FinderProps {
	/** 去掉首尾空白的查询，非空 */
	query: string;
	rootPath: string;
	/** 搜不了整个仓库时用：在已读到的目录里筛 */
	fallback: ReactNode;
	keys: RefObject<FinderKeys | null>;
	onOpen(path: string, line?: number): void;
	/** 点了目录：在树里展开它 */
	onReveal(dir: string): void;
}

export function FileFinder({
	threadId,
	orbId,
	query,
	rootPath,
	fallback,
	keys,
	onOpen,
	onReveal,
}: FinderProps & { threadId: string; orbId: string }): ReactNode {
	const { t } = useTranslation();
	const listId = useId();
	const listRef = useRef<HTMLDivElement>(null);
	const [mode, setMode] = useState<Mode>("name");
	const [active, setActive] = useState(0);
	const ready = useThread(threadId, (s) => s.orb?.state === "ready");
	const canMore = useAvailableActions().some((a) => a.id === "searchContent");
	const roots = useQuery({
		...threadRootsQuery(orbId, threadId),
		enabled: ready,
	});
	const linked = roots.data?.linked?.find((l) => l.path === rootPath);
	const inRepo = linked !== undefined || roots.data?.workdir === rootPath;

	const { path: name, line } = splitLineSuffix(query);
	const token = useDebounced(fileToken(name), DEBOUNCE_MS);
	const text = useDebounced(query, DEBOUNCE_MS);
	const names = useQuery({
		...mentionCandidatesQuery(threadId, token, "files"),
		enabled: ready && inRepo && mode === "name",
		placeholderData: keepPreviousData,
	});
	const texts = useQuery({
		queryKey: ["orb-search", orbId, threadId, linked?.mountName ?? "", text],
		queryFn: ({ signal }) =>
			searchOrbFiles(
				orbId,
				{
					q: text,
					limit: LIMIT,
					thread: threadId,
					...(linked ? { mount: linked.mountName } : {}),
				},
				signal,
			),
		enabled: ready && inRepo && mode === "text",
		placeholderData: keepPreviousData,
		// 工作区随时在变：不留旧结果
		gcTime: 0,
		retry: false,
	});
	const rows = useMemo(
		() =>
			names.data && roots.data
				? fileRows(names.data.items, roots.data).filter((r) =>
						isWithin(r.path, rootPath),
					)
				: [],
		[names.data, roots.data, rootPath],
	);
	const hits = useMemo(
		() =>
			texts.data?.files.flatMap((f) =>
				f.matches.map((m) => ({ path: f.path, line: m.line })),
			) ?? [],
		[texts.data],
	);
	const search = mode === "name" ? names : texts;
	const stale =
		(mode === "name" ? token !== fileToken(name) : text !== query) ||
		search.isPlaceholderData;
	const count = mode === "name" ? rows.length : hits.length;
	const at = Math.min(active, Math.max(count - 1, 0));

	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了查询或范围就回到第一项
	useEffect(() => setActive(0), [query, mode, rootPath]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 高亮项变化即滚到可见
	useEffect(() => {
		listRef.current
			?.querySelector("[aria-selected=true]")
			?.scrollIntoView?.({ block: "nearest" });
	}, [at, count]);

	const openHit = (path: string, at: number) =>
		onOpen(`${rootPath}/${path}`, at);
	const pick = (i: number) => {
		if (stale) return;
		if (mode === "text") {
			const hit = hits[i];
			if (hit) openHit(hit.path, hit.line);
			return;
		}
		const row = rows[i];
		if (!row) return;
		if (row.browse) onReveal(row.path);
		else onOpen(row.path, line ?? row.line);
	};
	useImperativeHandle(keys, () => (e) => {
		if (count === 0) return;
		if (e.key === "ArrowDown") setActive(at + 1 >= count ? 0 : at + 1);
		else if (e.key === "ArrowUp") setActive(at === 0 ? count - 1 : at - 1);
		else if (e.key === "Enter") pick(at);
		else return;
		e.preventDefault();
	});

	if (!ready || (roots.data && !inRepo))
		return (
			<>
				{canMore && (
					<div className="flex justify-end px-3 pb-1">
						<MoreButton
							label={t("actions.searchContent")}
							onClick={() => runAction("searchContent")}
						/>
					</div>
				)}
				{fallback}
			</>
		);
	const error = roots.error ?? search.error;
	return (
		<div className="flex flex-col gap-1 px-2 pb-6">
			<div className="flex min-h-8 flex-wrap items-center gap-x-2 gap-y-1 px-1">
				<div className="shrink-0">
					<Segmented
						label={t("files.find.by")}
						value={mode}
						options={MODES}
						attr="data-find-by"
						text={(m) => t(`files.find.${m}`)}
						onChange={setMode}
					/>
				</div>
				<span
					role="status"
					className="ml-auto shrink-0 text-faint text-xs tabular-nums"
				>
					{!stale && !error && count > 0
						? t(
								mode === "text" && texts.data?.truncated
									? "files.find.countMore"
									: "files.find.count",
								{ count },
							)
						: ""}
				</span>
				{mode === "text" && canMore && (
					<MoreButton
						label={t("files.find.more")}
						onClick={() => openContentSearch(threadId, { text: query })}
					/>
				)}
			</div>
			{error ? (
				<div className="px-1 py-1.5">
					<LoadError query={roots.error ? roots : search} />
				</div>
			) : !search.data ? (
				<Skeleton variant="rows" count={4} />
			) : (
				<div
					key={mode}
					ref={listRef}
					role="listbox"
					aria-label={t("files.find.results")}
					aria-busy={stale}
					className={`rail-drop transition-opacity duration-150 ${stale ? "opacity-60" : ""}`}
				>
					{count === 0 && !stale && (
						<div className="px-2">
							<EmptyLine>{t("files.find.empty", { q: query })}</EmptyLine>
						</div>
					)}
					{mode === "text"
						? texts.data && (
								<SearchResults
									result={texts.data}
									hitLength={text.length}
									active={at}
									listId={listId}
									disabled={stale}
									onOpen={openHit}
									onActive={setActive}
								/>
							)
						: rows.map((r, i) => (
								<button
									key={r.path}
									id={`${listId}-${i}`}
									type="button"
									role="option"
									tabIndex={-1}
									aria-selected={i === at}
									title={r.path}
									// 不抢搜索框的焦点
									onMouseDown={(e) => e.preventDefault()}
									onPointerMove={() => i !== at && setActive(i)}
									onClick={() => pick(i)}
									className={`flex min-h-8 w-full items-center gap-2 rounded-md px-2 text-left text-[13.5px] pointer-coarse:min-h-11 ${i === at ? "bg-hover" : ""}`}
								>
									<FileTypeIcon
										name={r.name}
										kind={r.browse ? "dir" : "file"}
										size={18}
									/>
									<span className="max-w-[70%] shrink-0 truncate text-fg">
										{r.name}
									</span>
									<span className="min-w-0 truncate text-faint text-xs">
										{r.dir}
									</span>
								</button>
							))}
				</div>
			)}
		</div>
	);
}

function MoreButton({
	label,
	onClick,
}: {
	label: string;
	onClick: () => void;
}): ReactNode {
	return (
		<button
			type="button"
			className="tap relative shrink-0 rounded-xs px-1 font-medium text-accent-ink text-xs hover:underline"
			onClick={onClick}
		>
			{label}
		</button>
	);
}
