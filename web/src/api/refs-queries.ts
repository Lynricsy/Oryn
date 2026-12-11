/**
 * 助手正文里 `oryn://` 控制面引用的解析（M51）：`POST /api/v1/threads/{id}/refs/resolve`，按**该线程**的可见性规则。
 * 一条消息里往往有好几个引用、整段转录一次挂载更多：同一线程在同一轮事件循环里请求的引用合并成一次请求
 * （每次最多 100 个，超出分批），结果按 ref 缓存在 TanStack Query 里（`["thread-refs", threadId, ref]`），
 * 同一引用在多条消息里出现只解析一次。
 * 只给主人（分享页不调用：只读页只显示 agent 写的文字）。
 */
import { type UseQueryResult, useQuery } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type ThreadRef = Schemas["ThreadRef"];

/** 接口一次最多解析的引用数。 */
const MAX_PER_REQUEST = 100;

export const threadRefKey = (threadId: string, ref: string) =>
	["thread-refs", threadId, ref] as const;

interface Pending {
	refs: Map<
		string,
		{ resolve(r: ThreadRef): void; reject(e: unknown): void }[]
	>;
	timer: ReturnType<typeof setTimeout>;
}

/** 线程 → 本轮待发的引用（发出时清空）。 */
const pending = new Map<string, Pending>();

async function flush(threadId: string): Promise<void> {
	const batch = pending.get(threadId);
	pending.delete(threadId);
	if (!batch) return;
	const all = [...batch.refs.keys()];
	for (let i = 0; i < all.length; i += MAX_PER_REQUEST) {
		const refs = all.slice(i, i + MAX_PER_REQUEST);
		try {
			const r = await unwrap(
				api.POST("/api/v1/threads/{id}/refs/resolve", {
					params: { path: { id: threadId } },
					body: { refs },
				}),
			);
			refs.forEach((ref, k) => {
				const got = r.refs[k];
				// 与请求按位置一一对应；缺了的按不可用处理
				for (const w of batch.refs.get(ref) ?? [])
					w.resolve(got ?? { ref, kind: "", status: "unavailable" });
			});
		} catch (e) {
			for (const ref of refs)
				for (const w of batch.refs.get(ref) ?? []) w.reject(e);
		}
	}
}

/** 解析一个引用；同一线程同一轮里的请求合并发出。 */
export function resolveThreadRef(
	threadId: string,
	ref: string,
): Promise<ThreadRef> {
	return new Promise((resolve, reject) => {
		let batch = pending.get(threadId);
		if (!batch) {
			batch = {
				refs: new Map(),
				timer: setTimeout(() => void flush(threadId), 0),
			};
			pending.set(threadId, batch);
		}
		const waiters = batch.refs.get(ref) ?? [];
		waiters.push({ resolve, reject });
		batch.refs.set(ref, waiters);
	});
}

/** 一个 `oryn://` 引用的解析结果；`enabled` 为假（分享页、流式中的段）时不发请求。 */
export function useThreadRef(
	threadId: string,
	ref: string,
	enabled: boolean,
): UseQueryResult<ThreadRef> {
	return useQuery({
		queryKey: threadRefKey(threadId, ref),
		queryFn: () => resolveThreadRef(threadId, ref),
		staleTime: 60_000,
		enabled,
	});
}
