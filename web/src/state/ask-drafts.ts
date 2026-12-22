/**
 * 单条提问（input / editor / 只有一个问题的 ask）写到一半的回答：按线程 + 请求 id 保存在内存里，切到别的线程再回来能接着写。
 * 请求 id 由 Core 生成、不重复，草稿只会回到它自己的那条提问上。提问已在别处作答、被撤回或过期时草稿留着，
 * 由 `LostAnswers` 说明并让主人取回文字。密码类输入不进这里。
 */
import { useCallback } from "react";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";

export interface AskDraft {
	reqId: string;
	/** 提问的标题，提问没了之后用来说明是哪一条 */
	title: string;
	/** 提问自带的预填内容 */
	from: string;
	/** 自己写的文字 */
	text: string;
	/** 选中的选项 */
	selected: readonly string[];
}

const NONE: readonly AskDraft[] = [];
const store = createStore<Readonly<Record<string, readonly AskDraft[]>>>(
	() => ({}),
);

export function useAskDrafts(threadId: string): readonly AskDraft[] {
	return useStore(store, (s) => s[threadId] ?? NONE);
}

export function dropAskDraft(threadId: string, reqId: string): void {
	const list = store.getState()[threadId];
	if (list?.some((d) => d.reqId === reqId))
		store.setState({ [threadId]: list.filter((d) => d.reqId !== reqId) });
}

export type AskAnswer = Pick<AskDraft, "text" | "selected">;

/** 一条提问的草稿与更新函数；没写过时是预填内容、不选任何项。 */
export function useAskDraft(
	threadId: string,
	{ reqId, title, from = "" }: { reqId: string; title: string; from?: string },
): [AskAnswer, (answer: AskAnswer) => void] {
	const saved = useAskDrafts(threadId).find((d) => d.reqId === reqId);
	const update = useCallback(
		(answer: AskAnswer) => {
			const rest = (store.getState()[threadId] ?? NONE).filter(
				(d) => d.reqId !== reqId,
			);
			store.setState({
				[threadId]: [...rest, { reqId, title, from, ...answer }],
			});
		},
		[threadId, reqId, title, from],
	);
	return [saved ?? { text: from, selected: [] }, update];
}
