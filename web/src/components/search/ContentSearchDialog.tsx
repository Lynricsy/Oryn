/**
 * 项目内容搜索（T27 界面）：在线程的当前工作区（含未提交改动）或项目镜像的某个提交里搜文件内容。
 * - 输入停顿后自动搜，Enter 立即搜；改条件即取消上一个请求（见 `state/content-search`），进行中可手动取消。
 *   再次打开时接着上次的条件重搜，等结果期间上次的结果变淡显示。
 * - 结果按文件分组，点击或 Enter 在右栏（窄屏是 Files 标签）打开到那一行，盖着内容的侧栏抽屉随之收起；从终端打开的搜索带上来处，看完能回到日志。
 * - 提交里的结果打开的仍是当前工作区的文件：面板里与打开后的 Files 标签都说明；工作区没就绪时改到仓库页看那个提交的版本。
 * - 工作区没就绪时只提示，不请求、不唤醒 orb。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
	type KeyboardEvent,
	type ReactNode,
	useCallback,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { ApiError } from "../../api/client";
import { useRepoStatus } from "../../api/repo-queries";
import { isImeKeyEvent } from "../../lib/ime";
import { searchOrbFiles, searchProjectFiles } from "../../lib/search-api";
import { threadRootsQuery } from "../../lib/thread-files";
import { repoFileHref } from "../../pages/projects/repo/paths";
import {
	cancelSearch,
	closeContentSearch,
	contentSearchStore,
	EMPTY_FORM,
	editSearch,
	type SearchForm,
	startSearch,
	useThreadSearch,
} from "../../state/content-search";
import { useThread } from "../../state/stores";
import { terminalHub } from "../../state/terminals";
import { uiStore } from "../../state/ui";
import { shortRef } from "../files/FileOriginBar";
import { closeOnCompact } from "../layout/pane-parts";
import { useOrbOf } from "../thread/ThreadHeader";
import { Dialog, describeError, ErrorText } from "../ui/primitives";
import { LoadError } from "../ui/QueryState";
import { SearchFields } from "./SearchFields";
import { SearchResults } from "./SearchResults";
import { SearchStatus } from "./SearchStatus";

const DEBOUNCE_MS = 300;
/** 一次最多取的命中行数 */
const LIMIT = 200;

/** 有专门说法的错误码；其余显示服务端的说明 */
const ERRORS = {
	orb_not_ready: "contentSearch.errors.orbNotReady",
	rg_unavailable: "contentSearch.errors.rgUnavailable",
	repo_not_ready: "contentSearch.errors.repoNotReady",
	ref_not_found: "contentSearch.errors.refNotFound",
	invalid_path: "contentSearch.errors.invalidPath",
	path_not_found: "contentSearch.errors.pathNotFound",
	not_found: "contentSearch.errors.pathNotFound",
	search_timeout: "contentSearch.errors.timeout",
} as const;

const FORM_KEYS = Object.keys(EMPTY_FORM) as (keyof SearchForm)[];

/** 目录输入：允许写成 `./src/`，接口要 `src`。 */
function cleanDir(path: string): string {
	return path
		.trim()
		.replace(/^(?:\.?\/)+/, "")
		.replace(/\/+$/, "")
		.replace(/^\.$/, "");
}

export default function ContentSearchDialog({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const qc = useQueryClient();
	const listId = useId();
	const listRef = useRef<HTMLDivElement>(null);
	const { form, run } = useThreadSearch(threadId);
	const [active, setActive] = useState(0);
	const [openError, setOpenError] = useState<unknown>(null);
	const orb = useOrbOf(threadId);
	const orbId = orb?.id;
	const ready = orb?.state === "ready";
	const projectId = useThread(threadId, (s) => s.thread?.projectId);
	const roots = useQuery({
		...threadRootsQuery(orbId ?? "", threadId),
		enabled: ready,
	});
	const fromCommit = form.source === "commit";
	const repo = useRepoStatus(projectId ?? "", fromCommit && !!projectId);
	const baseRef = repo.data?.baseBranch ?? repo.data?.defaultBranch ?? "";
	const ref = form.commit.trim() || baseRef;

	const runnable =
		form.q.trim() !== "" && (fromCommit ? !!projectId && ref !== "" : ready);
	const settled =
		run !== null && FORM_KEYS.every((k) => run.form[k] === form[k]);
	const loading = settled && run.status === "loading";
	const waiting = runnable && !settled;

	const go = () => {
		const { q, regex, matchCase, mount } = form;
		const path = cleanDir(form.path);
		const common = {
			q,
			limit: LIMIT,
			...(regex ? { regex } : {}),
			...(matchCase ? { case: true } : {}),
			...(path ? { path } : {}),
		};
		setOpenError(null);
		void startSearch(threadId, (signal) =>
			fromCommit
				? searchProjectFiles(
						projectId ?? "",
						{ ...common, commit: ref },
						signal,
					)
				: searchOrbFiles(
						orbId ?? "",
						{ ...common, thread: threadId, ...(mount ? { mount } : {}) },
						signal,
					),
		);
	};
	const goRef = useRef(go);
	goRef.current = go;
	// 打开时立即按现有条件（终端选中的文字，或上次的查询）搜一次
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在打开时
	useEffect(() => {
		if (runnable) goRef.current();
	}, []);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 条件一变就重新计时
	useEffect(() => {
		if (!waiting) return;
		const id = setTimeout(() => goRef.current(), DEBOUNCE_MS);
		return () => clearTimeout(id);
	}, [waiting, form]);

	const result = run?.result;
	const resultForm = run?.resultForm ?? form;
	const flat = useMemo(
		() =>
			result?.files.flatMap((f) =>
				f.matches.map((m) => ({ path: f.path, line: m.line })),
			) ?? [],
		[result],
	);
	const fresh = settled && run.status === "done";
	// 工作区的结果要工作区就绪才打得开（打开文件会唤醒 orb）
	const blocked = !fresh || (resultForm.source === "workspace" && !ready);
	const activeIndex = Math.min(active, Math.max(flat.length - 1, 0));
	// biome-ignore lint/correctness/useExhaustiveDependencies: 换了结果回到第一条
	useEffect(() => setActive(0), [result]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 高亮项变化即滚到可见
	useEffect(() => {
		listRef.current
			?.querySelector<HTMLElement>("[aria-selected=true]")
			?.scrollIntoView?.({ block: "nearest" });
	}, [activeIndex, result]);

	const openMatch = async (path: string, line: number) => {
		const commit =
			resultForm.source === "commit"
				? resultForm.commit.trim() || baseRef
				: undefined;
		if (!ready || !orbId) {
			if (!commit || !projectId) return;
			closeContentSearch();
			closeOnCompact();
			navigate(repoFileHref(projectId, path, commit));
			return;
		}
		setOpenError(null);
		try {
			const r =
				roots.data ?? (await qc.fetchQuery(threadRootsQuery(orbId, threadId)));
			// 等待期间面板可能已被关掉
			const { open, origin: terminal } = contentSearchStore.getState();
			if (open !== threadId) return;
			const base =
				commit || !resultForm.mount
					? r.workdir
					: r.linked?.find((l) => l.mountName === resultForm.mount)?.path;
			if (!base) throw new Error(t("contentSearch.errors.mountGone"));
			closeContentSearch();
			if (terminal?.view)
				terminalHub.keepView(threadId, terminal.id, terminal.view);
			uiStore
				.getState()
				.openFile(
					threadId,
					`${base}/${path}`,
					line,
					terminal || commit ? { terminal, commit } : undefined,
				);
		} catch (e) {
			setOpenError(e);
		}
	};
	const openRef = useRef(openMatch);
	openRef.current = openMatch;
	const onOpen = useCallback(
		(path: string, line: number) => void openRef.current(path, line),
		[],
	);

	const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
		if (isImeKeyEvent(e.nativeEvent)) return;
		const last = flat.length - 1;
		if (e.key === "ArrowDown" && last >= 0) {
			e.preventDefault();
			setActive(activeIndex >= last ? 0 : activeIndex + 1);
		} else if (e.key === "ArrowUp" && last >= 0) {
			e.preventDefault();
			setActive(activeIndex <= 0 ? last : activeIndex - 1);
		} else if (e.key === "Enter") {
			e.preventDefault();
			const hit = flat[activeIndex];
			if (fresh && hit) {
				if (!blocked) onOpen(hit.path, hit.line);
			} else if (runnable && !loading) go();
		}
	};

	const errorText = (e: unknown) => {
		const key =
			e instanceof ApiError ? ERRORS[e.code as keyof typeof ERRORS] : undefined;
		return key ? t(key) : describeError(e, t);
	};
	// 读不到项目仓库的状态，就不知道缺省基线
	const repoFailed = fromCommit && !ref && repo.isError;
	let message: string | null = null;
	let failed = false;
	if (!fromCommit && !ready)
		message = t("contentSearch.notReady", {
			state: t(`orbState.${orb?.state ?? "deleted"}`),
		});
	else if (form.q.trim() === "") message = t("contentSearch.hint");
	else if (fromCommit && !ref && !repo.isPending && !repoFailed) {
		message = t("contentSearch.needCommit");
	} else if (settled && run.status === "error") {
		failed = true;
		message = errorText(run.error);
	} else if (settled && run.status === "canceled")
		message = t("contentSearch.canceled");
	else if (fresh && flat.length === 0) message = t("contentSearch.empty");

	return (
		<Dialog
			open
			wide
			title={t("contentSearch.title")}
			onClose={closeContentSearch}
		>
			<div className="flex h-[min(70dvh,40rem)] min-h-0 flex-col gap-2.5">
				<SearchFields
					form={form}
					onEdit={(p) => editSearch(threadId, p)}
					onKeyDown={onKeyDown}
					listId={listId}
					activeId={flat[activeIndex] ? `${listId}-${activeIndex}` : undefined}
					canCommit={projectId !== undefined}
					baseRef={baseRef}
					linked={roots.data?.linked ?? []}
					commitNote={t(
						ready
							? "contentSearch.commitNote"
							: "contentSearch.commitNoteOffline",
						{ ref: shortRef(ref) || t("contentSearch.commit") },
					)}
				/>
				<SearchStatus
					busy={loading || waiting}
					onCancel={loading ? () => cancelSearch(threadId) : undefined}
					count={fresh ? flat.length : 0}
					files={result?.files.length ?? 0}
					truncated={result?.truncated === true}
				/>
				<ErrorText error={openError} />
				{ready && <LoadError query={roots} />}
				{repoFailed && <LoadError query={repo} />}
				<div
					ref={listRef}
					id={listId}
					role="listbox"
					aria-label={t("contentSearch.results")}
					aria-busy={loading || waiting}
					className={`-mx-2 min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[var(--kb-inset)] ${fresh || message ? "" : "opacity-50"}`}
				>
					{message ? (
						<p
							role="status"
							className={`px-6 py-10 text-center text-sm ${failed ? "text-err" : "text-muted"}`}
						>
							{message}
						</p>
					) : (
						result && (
							<SearchResults
								result={result}
								hitLength={resultForm.regex ? 0 : resultForm.q.length}
								active={activeIndex}
								listId={listId}
								disabled={blocked}
								onOpen={onOpen}
								onActive={setActive}
							/>
						)
					)}
				</div>
			</div>
		</Dialog>
	);
}
