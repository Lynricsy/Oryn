/**
 * 输入区草稿：按线程存在组件外（本地只在内存）。输入坞跨 compact 断点、切线程都会重新挂载 Composer，
 * 文字、错误行、光标位置、可同步的附件不能跟着组件 state 一起丢；各线程各自保留，发送成功后由输入区清空。
 * 正文、占位表与附件另经 `state/composer-sync.ts` 跨设备同步（`subscribeComposerContent` 通知它内容变了）。
 * 另记哪些线程的输入区正挂着：异步命令应答落地时据此判断用户是否还在这个线程（重新挂载不算离开）。
 */

import { type RefObject, useEffect } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import type { AttachmentItem } from "../components/composer/attachments";
import type { ArtifactSelectionRef } from "../lib/artifacts/prompt";
import { inert } from "../lib/ask-secret";
import type { AssistantFile, Attachment } from "../lib/attachments";
import type { SyncedAttachment } from "../lib/composer-sync-state";
import { EMPTY_TOKENS, type TokenTable } from "../lib/composer-tokens";
import type { ImageContent } from "../omp/types";
import { recordDraftChange, resetDraftHistory } from "./draft-history";
import { resetHomeChoice } from "./home-choice";
import { resetLiveAttachments } from "./live-attachments";
import { uiStore } from "./ui";

/** 与线程 ID（T-…）分开的首页槽位，也是 composer.draft 消息中首页的标识。 */
export const HOME_COMPOSER = "home";

export interface ComposerDraft {
	text: string;
	/** 输入框里占位（折叠的粘贴、密钥、附件、提及）的表：显示文本 → 发送时展开成什么（`lib/composer-tokens.ts`） */
	tokens: TokenTable;
	/**
	 * 附件条上可同步的条目：已上传的、助手对话里只内联的图片，以及没传完、没传上的（只有名字，标 `local`）。随附件列表更新；
	 * 远端草稿落地时由同步模块写入（经 `sync` 恢复操作交给附件列表）
	 */
	attachments: readonly SyncedAttachment[];
	/** 上一次提交失败的错误（输入区的错误行）；下一次提交时清掉 */
	error: unknown;
	/** 输入区卸载时的选区与焦点，重新挂载后尽力恢复 */
	selection: { start: number; end: number; focused: boolean } | null;
	/** 已并入草稿的 set_editor_text（按对象身份）：重新挂载时不再并入一遍 */
	editorText: unknown;
	/**
	 * 正在发送、尚未应答的那份草稿（正文 + 附件 key）。跨断点重新挂载后输入区实例换了，但发送仍在途：
	 * 存在组件外，重新挂载后再按 Enter 不会把同一份草稿再发一遍。按对象身份清除，旧实例的应答也能清掉它。
	 * agent 未就绪时发出的消息转成转录里的「发送中」气泡、草稿当即清空，在途标记随之清掉（草稿已不在输入区）
	 */
	inFlight: InFlightDraft | null;
	/**
	 * 引用回复（转录里选中 agent 输出后点「引用回复」）：已规整的引用原文，输入区上方显示成可移除的引用条，
	 * 发送普通消息时拼成 Markdown 引用块放在正文前面（`lib/quote.ts`）。按对象身份区分每次引用，同一段再引用一次也会重新聚焦
	 */
	quote: ComposerQuote | null;
	/**
	 * 右面板查看器在选择模式下选中的 artifact 元素（M14 3.5）：输入区上方显示成可移除的引用条，发送普通消息时用
	 * `selectionPrompt` 把它接在正文后面。清除选中、切走 artifact、关掉面板时由面板置空；按对象身份区分每次选中
	 */
	artifactSelection: ArtifactSelectionRef | null;
	/**
	 * 待并入正文的一段文字（右键菜单的「引用到输入框」）：输入区挂着时接到正文末尾（与原文空一行）后置空。
	 * 按对象身份区分每次插入
	 */
	insert: ComposerInsert | null;
}

export interface ComposerQuote {
	text: string;
}

export interface ComposerInsert {
	text: string;
}

/** 发出的正文在输入框开头占几个字 `end`；等待期间主人动过那一段就是 `edited`，不再认它。 */
export interface SentSpan {
	end: number;
	edited?: boolean;
}

export interface InFlightDraft extends SentSpan {
	text: string;
	/** 发送时输入框里的原文（`text` 还含引用等） */
	body: string;
	keys: readonly string[];
	/** 等待期间别的设备改了这份草稿（与自己接着打字分开）：首页据此不发 */
	replaced?: boolean;
}

/** 正文是 `text` 时，已发的那份看着还在输入区里：现在就发会把它再发一遍。 */
export function sentStillShown(sent: InFlightDraft, text: string): boolean {
	if (sent.body === "") return sent.text !== "" || sent.keys.length > 0;
	return sent.end > 0 && (!sent.edited || text.startsWith(sent.body));
}

/** 正文从 `prev` 变成 `next` 时核对那一段还在不在；删光之后写的都是新的。 */
export function followSent(sent: SentSpan, prev: string, next: string): void {
	if (next === "") Object.assign(sent, { end: 0, edited: false });
	else if (!next.startsWith(prev.slice(0, sent.end))) sent.edited = true;
}

/** 去掉已经发出的那一段；动过的原样返回。 */
export function withoutSent({ end, edited }: SentSpan, text: string): string {
	return edited || end === 0 ? text : text.slice(end).trimStart();
}

/** 只比文字认不出「全选后粘贴开头相同的内容」：改动之前看选区，碰到那一段就算动过；位置不可靠的改动一律算。 */
export function useSentEdits(
	ref: RefObject<HTMLTextAreaElement | null>,
	current: () => SentSpan | null,
): void {
	useEffect(() => {
		const check = (e: InputEvent) => {
			const el = ref.current;
			const sent = current();
			if (!el || e.target !== el || !sent?.end) return;
			if (
				el.selectionStart < sent.end ||
				/^history|Drag|Drop|Replacement/.test(e.inputType)
			)
				sent.edited = true;
		};
		document.addEventListener("beforeinput", check, true);
		return () => document.removeEventListener("beforeinput", check, true);
	});
}

/** 这份草稿是否就是在途的那份：正文相同，附件是在途那批的子集（附件列表在输入区内，重新挂载后会清空）。 */
export function isInFlightDraft(
	pending: InFlightDraft | null,
	text: string,
	keys: readonly string[],
): boolean {
	return (
		pending !== null &&
		pending.text === text &&
		keys.every((k) => pending.keys.includes(k))
	);
}

const NO_ATTACHMENTS: readonly SyncedAttachment[] = [];

const EMPTY: ComposerDraft = {
	text: "",
	tokens: EMPTY_TOKENS,
	attachments: NO_ATTACHMENTS,
	error: null,
	selection: null,
	editorText: null,
	inFlight: null,
	quote: null,
	artifactSelection: null,
	insert: null,
};

const drafts = createStore<Record<string, ComposerDraft>>(() => ({}));

/** 线程 → 正挂着的输入区个数（重新挂载时新旧两份可能在同一次提交里先后进出）。 */
const mounted = new Map<string, number>();

export function getComposerDraft(threadId: string): ComposerDraft {
	return drafts.getState()[threadId] ?? EMPTY;
}

function isEmptyDraft(d: ComposerDraft): boolean {
	return (
		d.text === "" &&
		d.tokens.length === 0 &&
		d.attachments.length === 0 &&
		d.error === null &&
		d.selection === null &&
		d.editorText === null &&
		d.inFlight === null &&
		d.quote === null &&
		d.artifactSelection === null &&
		d.insert === null
	);
}

export function patchComposerDraft(
	threadId: string,
	patch: Partial<ComposerDraft>,
	rewrite = false,
	/** 撤销与重做本身、换成别的设备的版本不记成一步 */
	undoable = true,
): void {
	const prev = getComposerDraft(threadId);
	if (prev.inFlight && patch.text !== undefined) {
		if (rewrite) prev.inFlight.edited = true;
		followSent(prev.inFlight, prev.text, patch.text);
	}
	const next = { ...prev, ...patch };
	if (undoable && (next.text !== prev.text || next.tokens !== prev.tokens))
		recordDraftChange(threadId, prev, next);
	// 所有字段回到初始空态时直接回收该线程槽位，避免跨线程切换长期累积空记录（WA1-10）
	if (isEmptyDraft(next)) {
		const cur = drafts.getState();
		if (!(threadId in cur)) return;
		const rest = { ...cur };
		delete rest[threadId];
		drafts.setState(rest, true);
		return;
	}
	drafts.setState({ [threadId]: next });
}

/**
 * 订阅「某线程草稿的正文、占位表或附件变了」（跨设备同步据此安排保存）。返回取消订阅。
 */
export function subscribeComposerContent(
	cb: (threadId: string) => void,
): () => void {
	return drafts.subscribe((next, prev) => {
		const ids = new Set([...Object.keys(next), ...Object.keys(prev)]);
		for (const id of ids) {
			const a = next[id] ?? EMPTY;
			const b = prev[id] ?? EMPTY;
			if (
				a.text !== b.text ||
				a.tokens !== b.tokens ||
				a.attachments !== b.attachments
			)
				cb(id);
		}
	});
}

export function useComposerDraft<T>(
	threadId: string,
	selector: (d: ComposerDraft) => T,
): T {
	return useStore(drafts, (s) => selector(s[threadId] ?? EMPTY));
}

/** 输入区挂载时登记，返回注销函数（直接作 effect 的清理函数）。 */
export function claimComposer(threadId: string): () => void {
	mounted.set(threadId, (mounted.get(threadId) ?? 0) + 1);
	return () => {
		const n = (mounted.get(threadId) ?? 1) - 1;
		if (n > 0) mounted.set(threadId, n);
		else mounted.delete(threadId);
	};
}

/** 这个线程的输入区眼下是否挂着（用户仍在这个线程）。 */
export function composerMounted(threadId: string): boolean {
	return mounted.has(threadId);
}

/** 仅测试用：清空所有草稿、首页的选择、待加入的附件、待处理的附件恢复与挂载登记。 */
export function resetComposerDrafts(): void {
	drafts.setState({}, true);
	pendingFiles.setState({}, true);
	pendingRestores.setState({}, true);
	mounted.clear();
	resetLiveAttachments();
	resetDraftHistory();
	resetHomeChoice();
}

/**
 * 把一段文字放进线程输入区（接在草稿末尾），并切到对话标签让输入区挂上。
 * 多是引用 agent 写的内容，其中的密钥引用改成普通文字；`own`：里面有主人自己写的文字，原样放进去（引文由调用方处理）。
 */
export function insertIntoComposer(
	threadId: string,
	text: string,
	{ own = false }: { own?: boolean } = {},
): void {
	patchComposerDraft(threadId, {
		insert: { text: own ? text : inert(text) },
	});
	uiStore.getState().setThreadTab("agent");
}

/** 待加入输入区附件列表的文件（附件列表在输入区组件里，挂上后由它取走）。 */
const pendingFiles = createStore<Record<string, File[]>>(() => ({}));
const NO_FILES: File[] = [];

export function enqueueComposerFiles(threadId: string, files: File[]): void {
	const prev = pendingFiles.getState()[threadId] ?? [];
	pendingFiles.setState({ [threadId]: [...prev, ...files] });
}

export function useComposerPendingFiles(threadId: string): File[] {
	return useStore(pendingFiles, (s) => s[threadId] ?? NO_FILES);
}

/** 取出并清空这个线程待加入的文件。 */
export function takeComposerFiles(threadId: string): File[] {
	const files = pendingFiles.getState()[threadId] ?? [];
	if (files.length > 0) pendingFiles.setState({ [threadId]: [] });
	return files;
}

/**
 * 回退（rewind）带回的一项附件：旧消息上已绑定到本线程的附件（`attachment`，直接复用 id，不重传），
 * 和 / 或它的内联图片副本（`image`，取自 Core 的 `editorImages`）。系统分享进来、已上传到助手文件库的文件是 `libraryFile`。
 */
export interface RestoredAttachment {
	name: string;
	size: number;
	attachment?: Attachment;
	libraryFile?: AssistantFile;
	image?: ImageContent;
	/** 没有附件的图片：可能就是它的附件，放回时登记来源 */
	near?: readonly string[];
	/** 发出的正文里指代它的写法（如 `[Image #1]`）：放回时换成它的占位 */
	ref?: string;
}

/**
 * 输入区附件列表的恢复操作：`add` 加入一次回退带回的附件（以 `tag` 标记这一批）；`drop` 撤销那次回退时去掉这一批；
 * `unsent` 放回发送失败的那批条目（原样、按 key 去重，仍属本草稿）。失败回执可能在输入区卸载（切线程、跨断点）后才到，
 * 所以经这里交给当前或下一次挂上的输入区。附件列表在输入区组件里，挂上后按顺序取走。
 * `add` 带 `shared`：系统分享进来、尚未绑定的上传（M52）——不插附件占位，移除时同普通上传一样删掉。
 * `sync`：附件条对齐到这份可同步列表（重新挂载放回、远端草稿落地、冲突副本插入 / 替换）：缺的按 key 加入，
 * 已同步过但不在列表里的摘出（不删除上传），上传中与出错的本机条目不动。
 */
export type ComposerRestoreOp =
	| { kind: "add"; tag: string; items: RestoredAttachment[]; shared?: boolean }
	| { kind: "drop"; tag: string }
	| { kind: "unsent"; items: readonly AttachmentItem[] }
	| { kind: "sync"; items: readonly SyncedAttachment[] };

const pendingRestores = createStore<Record<string, ComposerRestoreOp[]>>(
	() => ({}),
);
const NO_RESTORES: ComposerRestoreOp[] = [];

export function enqueueComposerRestore(
	threadId: string,
	op: ComposerRestoreOp,
): void {
	const all = pendingRestores.getState()[threadId] ?? [];
	// 对齐到整份列表，接连几次只有最后一次算数
	const prev =
		op.kind === "sync" && all.at(-1)?.kind === "sync" ? all.slice(0, -1) : all;
	pendingRestores.setState({ [threadId]: [...prev, op] });
}

export function useComposerPendingRestores(
	threadId: string,
): ComposerRestoreOp[] {
	return useStore(pendingRestores, (s) => s[threadId] ?? NO_RESTORES);
}

/** 取出并清空这个线程待处理的附件恢复操作。 */
export function takeComposerRestores(threadId: string): ComposerRestoreOp[] {
	const ops = pendingRestores.getState()[threadId] ?? [];
	if (ops.length > 0) pendingRestores.setState({ [threadId]: [] });
	return ops;
}
