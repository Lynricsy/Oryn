/**
 * 提交之后评论框已经收起或换到别的元素、而提交失败的评论，按 artifact 留在这里：由查看器列出来（`UnsentComments.tsx`），
 * 可以重发、复制或放弃。放在组件外，离开查看器再回来还在。
 */

import { useStore } from "zustand";
import { createStore, type StoreApi } from "zustand/vanilla";
import type { ArtifactCommentAnchor } from "../../api/artifact-queries";
import { holdsOnUnload } from "../../lib/leave-page";

export interface UnsentComment {
	id: number;
	anchor: ArtifactCommentAnchor;
	body: string;
	error: unknown;
	/** 正在重发。 */
	sending: boolean;
}

const stores = new Map<string, StoreApi<readonly UnsentComment[]>>();
/** 正在列出它们的查看器个数。 */
const viewers = new Map<string, number>();
let seq = 0;

// 查看器关掉之后也还留着，但只在内存里
holdsOnUnload(() => [...stores.values()].some((s) => s.getState().length > 0));

function storeOf(artifactId: string): StoreApi<readonly UnsentComment[]> {
	let s = stores.get(artifactId);
	if (!s) {
		s = createStore<readonly UnsentComment[]>(() => []);
		stores.set(artifactId, s);
	}
	return s;
}

/** 留下一条没发出的评论；返回有没有查看器正列着它（没有时调用方另外提示）。 */
export function keepUnsentComment(
	artifactId: string,
	comment: Pick<UnsentComment, "anchor" | "body" | "error">,
): boolean {
	const store = storeOf(artifactId);
	store.setState(
		[...store.getState(), { ...comment, id: ++seq, sending: false }],
		true,
	);
	return (viewers.get(artifactId) ?? 0) > 0;
}

export function patchUnsentComment(
	artifactId: string,
	id: number,
	patch: Partial<Pick<UnsentComment, "error" | "sending">>,
): void {
	const store = storeOf(artifactId);
	store.setState(
		store.getState().map((x) => (x.id === id ? { ...x, ...patch } : x)),
		true,
	);
}

export function dropUnsentComment(artifactId: string, id: number): void {
	const store = storeOf(artifactId);
	store.setState(
		store.getState().filter((x) => x.id !== id),
		true,
	);
}

export function useUnsentComments(
	artifactId: string,
): readonly UnsentComment[] {
	return useStore(storeOf(artifactId));
}

/** 查看器登记自己正列着这个 artifact 没发出的评论，返回注销函数。 */
export function watchUnsentComments(artifactId: string): () => void {
	viewers.set(artifactId, (viewers.get(artifactId) ?? 0) + 1);
	return () => {
		viewers.set(artifactId, (viewers.get(artifactId) ?? 1) - 1);
	};
}

export function resetUnsentCommentsForTest(): void {
	stores.clear();
}
