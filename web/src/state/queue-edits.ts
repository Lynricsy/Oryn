/**
 * 排队消息编辑中的草稿：按线程保存在内存里，切到别的线程再回来能接着写。
 * 草稿记着开始编辑时那条消息的 id 与原文：id 在 Core 重启后会复用，原文对不上就不是同一条，不能把改动写进去。
 * 那条消息已发出、已删除或被别处改过时，草稿留着，由排队条说明并让主人取回文字。
 */

import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { holdsOnUnload } from "../lib/leave-page";
import type { RpcQueuedMessage } from "../omp/types";

export interface QueueEdit {
	queueId: string;
	/** 开始编辑时消息的完整原文 */
	base: string;
	/** 开始编辑时的正文 */
	from: string;
	/** 编辑中的正文 */
	text: string;
	/** 保存已发出：期间消息内容变成新的或先行离队，不算「原消息没了」 */
	saving: boolean;
}

const NONE: readonly QueueEdit[] = [];
const store = createStore<Readonly<Record<string, readonly QueueEdit[]>>>(
	() => ({}),
);

export function useQueueEdits(threadId: string): readonly QueueEdit[] {
	return useStore(store, (s) => s[threadId] ?? NONE);
}

function write(
	threadId: string,
	update: (edits: readonly QueueEdit[]) => readonly QueueEdit[],
): void {
	store.setState((s) => ({ ...s, [threadId]: update(s[threadId] ?? NONE) }));
}

const same = (a: QueueEdit, b: QueueEdit) =>
	a.queueId === b.queueId && a.base === b.base;

/** 新建或更新一条草稿。 */
export function putQueueEdit(threadId: string, edit: QueueEdit): void {
	write(threadId, (edits) =>
		edits.some((e) => same(e, edit))
			? edits.map((e) => (same(e, edit) ? edit : e))
			: [...edits, edit],
	);
}

export function dropQueueEdit(threadId: string, edit: QueueEdit): void {
	write(threadId, (edits) => edits.filter((e) => !same(e, edit)));
}

// 只在内存里
holdsOnUnload(() =>
	Object.values(store.getState()).some((edits) =>
		edits.some((e) => e.text !== e.from),
	),
);

/** 这条草稿此刻的内容（保存往返期间可能又改了）。 */
export function currentQueueEdit(
	threadId: string,
	edit: QueueEdit,
): QueueEdit | undefined {
	return store.getState()[threadId]?.find((e) => same(e, edit));
}

/** 草稿对应队列里的哪一条：id 与原文都对得上；id 变了而原文还在的（换了队列、重新编号）仍是它。没有就是原消息没了。 */
export function editedMessage<T extends RpcQueuedMessage>(
	edit: QueueEdit,
	items: readonly T[],
): T | undefined {
	return (
		items.find(
			(i) => i.id === edit.queueId && (i.text === edit.base || edit.saving),
		) ?? items.find((i) => i.editable && i.text === edit.base)
	);
}
