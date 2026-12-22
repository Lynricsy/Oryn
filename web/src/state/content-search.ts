/**
 * 项目内容搜索的状态（按线程，不持久化）：表单、最近一次结果与打开时的来处。关掉再打开还是上次的查询与结果。
 * 同一线程只有一个请求在途：改了条件、点取消或关掉面板就中止它；中止后才到的响应一律丢弃，不会盖住新结果。
 */
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { ContentSearchResult } from "../lib/search-api";
import type { FileOrigin } from "./ui";

export interface SearchForm {
	q: string;
	regex: boolean;
	matchCase: boolean;
	/** 只搜这个子目录（相对仓库根）；空串 = 整个仓库 */
	path: string;
	/** `workspace`：当前工作区（含未提交改动）；`commit`：项目镜像的某个提交 */
	source: "workspace" | "commit";
	/** 工作区搜哪个仓库：关联仓库的挂载名，空串 = 主仓库 */
	mount: string;
	/** 分支、标签或提交；空串 = 项目的基线分支 */
	commit: string;
}

export const EMPTY_FORM: SearchForm = {
	q: "",
	regex: false,
	matchCase: false,
	path: "",
	source: "workspace",
	mount: "",
	commit: "",
};

export interface SearchRun {
	/** 这次搜索用的条件；`result` 在 `loading` 时是上一次的 */
	form: SearchForm;
	status: "loading" | "done" | "error" | "canceled";
	result?: ContentSearchResult;
	/** `result` 对应的条件 */
	resultForm?: SearchForm;
	error?: unknown;
}

interface ThreadSearch {
	form: SearchForm;
	run: SearchRun | null;
}

interface ContentSearchState {
	/** 打开着的搜索面板属于哪个线程 */
	open: string | null;
	/** 从终端打开时：看完源码要回到的位置 */
	origin: FileOrigin["terminal"];
	/** 当前线程页能不能搜索（菜单与按钮据此决定给不给入口） */
	available: string | null;
	threads: Record<string, ThreadSearch>;
}

export const contentSearchStore = createStore<ContentSearchState>(() => ({
	open: null,
	origin: undefined,
	available: null,
	threads: {},
}));

const EMPTY: ThreadSearch = { form: EMPTY_FORM, run: null };
const inflight = new Map<string, AbortController>();

export function threadSearch(threadId: string): ThreadSearch {
	return contentSearchStore.getState().threads[threadId] ?? EMPTY;
}

function patch(threadId: string, p: Partial<ThreadSearch>) {
	contentSearchStore.setState((s) => ({
		threads: {
			...s.threads,
			[threadId]: { ...(s.threads[threadId] ?? EMPTY), ...p },
		},
	}));
}

function abort(threadId: string) {
	inflight.get(threadId)?.abort();
	inflight.delete(threadId);
}

function settledRun(run: SearchRun | null): SearchRun | null {
	return run?.result && run.resultForm
		? {
				form: run.resultForm,
				status: "done",
				result: run.result,
				resultForm: run.resultForm,
			}
		: null;
}

/** 选中的文字 → 查询词：第一条非空行，去掉首尾空白（接口只收单行）。 */
export function selectionQuery(text: string): string {
	const line = text.split(/[\r\n]+/).find((l) => l.trim()) ?? "";
	return [...line.replaceAll("\0", "").trim()].slice(0, 500).join("");
}

/**
 * 打开搜索面板。给了 `text`（终端里选中的文字）时预填它，按普通文本搜当前工作区；不给则接着上次的条件。
 */
export function openContentSearch(
	threadId: string,
	opts: { text?: string; terminal?: FileOrigin["terminal"] } = {},
): void {
	const q = opts.text === undefined ? "" : selectionQuery(opts.text);
	if (q) {
		abort(threadId);
		patch(threadId, {
			form: {
				...threadSearch(threadId).form,
				q,
				regex: false,
				source: "workspace",
				path: "",
			},
			run: null,
		});
	}
	contentSearchStore.setState({ open: threadId, origin: opts.terminal });
}

export function closeContentSearch(): void {
	const { open } = contentSearchStore.getState();
	if (open && inflight.has(open)) {
		abort(open);
		// 再打开时按当前条件重新搜
		patch(open, { run: settledRun(threadSearch(open).run) });
	}
	contentSearchStore.setState({ open: null, origin: undefined });
}

/** 改条件：在途的请求立即取消，退回上一次完成的结果。 */
export function editSearch(threadId: string, form: Partial<SearchForm>): void {
	const cur = threadSearch(threadId);
	const running = inflight.has(threadId);
	abort(threadId);
	patch(threadId, {
		form: { ...cur.form, ...form },
		...(running ? { run: settledRun(cur.run) } : {}),
	});
}

/** 用户取消：不留半新半旧的结果。 */
export function cancelSearch(threadId: string): void {
	const { form } = threadSearch(threadId);
	abort(threadId);
	patch(threadId, { run: { form, status: "canceled" } });
}

/** 以当前条件搜索；上一个请求先取消。 */
export async function startSearch(
	threadId: string,
	send: (signal: AbortSignal) => Promise<ContentSearchResult>,
): Promise<void> {
	abort(threadId);
	const ctl = new AbortController();
	inflight.set(threadId, ctl);
	const { form, run: prev } = threadSearch(threadId);
	patch(threadId, {
		run: {
			form,
			status: "loading",
			result: prev?.result,
			resultForm: prev?.resultForm,
		},
	});
	let run: SearchRun;
	try {
		run = {
			form,
			status: "done",
			result: await send(ctl.signal),
			resultForm: form,
		};
	} catch (error) {
		run = { form, status: "error", error };
	}
	// 已被取消或被更新的搜索取代
	if (inflight.get(threadId) !== ctl) return;
	inflight.delete(threadId);
	patch(threadId, { run });
}

export function useContentSearch<T>(selector: (s: ContentSearchState) => T): T {
	return useStore(contentSearchStore, selector);
}

export function useThreadSearch(threadId: string): ThreadSearch {
	return useContentSearch((s) => s.threads[threadId] ?? EMPTY);
}
