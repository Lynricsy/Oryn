/**
 * 没写完的行评论：评论框每改一次就写进本机 localStorage，不依赖评论框是否还开着——文件从改动列表消失、换范围 / 仓库 /
 * 线程、面板关闭、刷新页面之后都能接着写。保存成评论或主动放弃后删除。
 *
 * 与已保存的评论（`review-drafts`）分开存（一个线程一个键）：打字时不触发改动面板重渲染，也不会被当成评论交给 agent。
 * 每条记着自己属于哪个评审视图（`key`），保存时写回那个视图，与面板当时切到哪里无关。
 *
 * localStorage 写不进去时内容只在内存里：调用方按返回值提示，关闭页面前由浏览器询问。
 */

import { useMemo } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { holdsOnUnload } from "../lib/leave-page";
import {
	addReviewComment,
	getReviewDraft,
	newReviewId,
	type ReviewComment,
	updateReviewComment,
} from "./review-drafts";

export interface UnsavedComment
	extends Pick<
		ReviewComment,
		"id" | "path" | "side" | "line" | "quote" | "anchor" | "context" | "body"
	> {
	/** 所属评审视图（`reviewKey`） */
	key: string;
	/** 在改一条已保存的评论（`id` 即那条评论）；缺省 = 新评论 */
	edit?: true;
}

/** 打开评论框的请求：新评论还没有 id。 */
export type CommentTarget = Omit<UnsavedComment, "id" | "edit"> & {
	/** 要改的已保存评论 */
	editId?: string;
};

/** 改一条已保存评论的请求。 */
export function editTarget(key: string, c: ReviewComment): CommentTarget {
	const { id, path, side, line, quote, context, body } = c;
	return {
		key,
		editId: id,
		path,
		side,
		line,
		quote,
		...(context === undefined ? {} : { context }),
		body,
	};
}

const PREFIX = "oryn.review-unsaved.";
const NONE: readonly UnsavedComment[] = Object.freeze([]);

const cache = new Map<string, readonly UnsavedComment[]>();
/** 内容只在内存里的线程（上一次没写进 localStorage） */
const volatile = new Set<string>();
const version = createStore<{ n: number }>(() => ({ n: 0 }));
const bump = () => version.setState((s) => ({ n: s.n + 1 }));

function isUnsaved(v: unknown): v is UnsavedComment {
	const c = v as Partial<UnsavedComment> | null;
	return (
		typeof c === "object" &&
		c !== null &&
		[c.id, c.key, c.path, c.quote, c.body].every(
			(s) => typeof s === "string",
		) &&
		typeof c.line === "number" &&
		(c.side === "old" || c.side === "new")
	);
}

export function getUnsavedComments(
	threadId: string,
): readonly UnsavedComment[] {
	let list = cache.get(threadId);
	if (!list) {
		list = NONE;
		try {
			const v = JSON.parse(localStorage.getItem(PREFIX + threadId) ?? "[]");
			if (Array.isArray(v)) list = v.filter(isUnsaved);
		} catch {
			// 不可读或内容损坏时视为没有
		}
		cache.set(threadId, list);
	}
	return list;
}

holdsOnUnload(() => volatile.size > 0);

function onBeforeUnload(e: BeforeUnloadEvent) {
	e.preventDefault();
	// 旧版浏览器需要 returnValue 才弹确认
	e.returnValue = "";
}

/** 返回是否已写进 localStorage。 */
function write(threadId: string, list: readonly UnsavedComment[]): boolean {
	cache.set(threadId, list);
	let ok = true;
	try {
		if (list.length === 0) localStorage.removeItem(PREFIX + threadId);
		else localStorage.setItem(PREFIX + threadId, JSON.stringify(list));
	} catch {
		ok = list.length === 0;
	}
	if (ok) volatile.delete(threadId);
	else volatile.add(threadId);
	if (volatile.size > 0)
		window.addEventListener("beforeunload", onBeforeUnload);
	else window.removeEventListener("beforeunload", onBeforeUnload);
	bump();
	return ok;
}

/** 记下正在写的内容；返回是否已写进 localStorage（没写进时仍留在内存里）。 */
export function putUnsavedComment(
	threadId: string,
	comment: UnsavedComment,
): boolean {
	const list = getUnsavedComments(threadId);
	return write(
		threadId,
		list.some((c) => c.id === comment.id)
			? list.map((c) => (c.id === comment.id ? comment : c))
			: [...list, comment],
	);
}

export function dropUnsavedComment(threadId: string, id: string): void {
	const list = getUnsavedComments(threadId);
	if (list.some((c) => c.id === id))
		write(
			threadId,
			list.filter((c) => c.id !== id),
		);
}

/** 打开评论框时的内容：同一条评论、或同一处原文上有没写完的就接着写，否则按请求新开。 */
export function resumeComment(
	threadId: string,
	{ editId, ...target }: CommentTarget,
): UnsavedComment {
	const kept = getUnsavedComments(threadId).find((c) =>
		editId !== undefined
			? c.id === editId
			: !c.edit &&
				c.key === target.key &&
				c.path === target.path &&
				c.side === target.side &&
				c.line === target.line &&
				c.quote === target.quote,
	);
	if (kept) return kept;
	return editId !== undefined
		? { ...target, id: editId, edit: true }
		: { ...target, id: newReviewId() };
}

/** 已保存的正文：与它相同（新评论为空白）就不算改动过。 */
export function savedBodyOf(c: UnsavedComment): string {
	if (!c.edit) return "";
	return getReviewDraft(c.key).comments.find((x) => x.id === c.id)?.body ?? "";
}

/**
 * 保存成评论并删掉没写完的那份；要改的评论已被删除时存成新评论。没写进 localStorage 时返回 false，内容仍按没写完保留。
 * 先删后存：两份同时占着空间时，配额将满的情况下反而存不进去。
 */
export function saveUnsavedComment(
	threadId: string,
	comment: UnsavedComment,
): boolean {
	dropUnsavedComment(threadId, comment.id);
	const { key, edit: _edit, ...input } = comment;
	const saved = getReviewDraft(key).comments.some((c) => c.id === comment.id)
		? updateReviewComment(key, comment.id, { body: comment.body })
		: addReviewComment(key, input) !== null;
	if (!saved) putUnsavedComment(threadId, comment);
	return saved;
}

export function useUnsavedComments(
	threadId: string,
): readonly UnsavedComment[] {
	const n = useStore(version, (s) => s.n);
	// biome-ignore lint/correctness/useExhaustiveDependencies: n 是存储的版本号，变化时重新读取
	return useMemo(() => getUnsavedComments(threadId), [threadId, n]);
}

/** 没写完的条数，不含正开着的那条（`except`）；只在条数变化时触发渲染。 */
export function useUnsavedCount(threadId: string, except?: string): number {
	return useStore(
		version,
		() => getUnsavedComments(threadId).filter((c) => c.id !== except).length,
	);
}

/** 仅测试用：丢弃内存缓存（localStorage 由测试自己清理）。 */
export function resetUnsavedComments(): void {
	cache.clear();
	volatile.clear();
	window.removeEventListener("beforeunload", onBeforeUnload);
	bump();
}

if (typeof window !== "undefined")
	// 其它标签页改了：下次读取时重新从 localStorage 取；只在内存里的那份不能丢
	window.addEventListener("storage", (e) => {
		if (e.key !== null && !e.key.startsWith(PREFIX)) return;
		for (const threadId of [...cache.keys()])
			if (
				!volatile.has(threadId) &&
				(e.key === null || e.key === PREFIX + threadId)
			)
				cache.delete(threadId);
		bump();
	});
