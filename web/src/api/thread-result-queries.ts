/**
 * 做完的活：每条线程最近一次做完的结论与改动。摘要一次取回全部未看的；全文点开才取。
 * 变化经 WS `thread_result.changed` 推送，合并一秒内的再失效；WS 每次重新连上时失效一次。变了的那一条先从缓存里拿掉：
 * 又做完一轮时，不让上一轮的结论在重取之前顶上来。同一轮里只是补上改动的，页面接着显示已经看到的（`sameRound`）。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { ApiError, api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type ThreadResult = Schemas["ThreadResult"];
export type ThreadResultDetail = Schemas["ThreadResultDetail"];

const KEY = ["thread-results"] as const;
const NONE: ReadonlyMap<string, ThreadResult> = new Map();

/** 几条线程差不多同时做完时只重取一次。 */
const SETTLE_MS = 1000;

const noneIf404 = (e: unknown): null => {
	if (e instanceof ApiError && e.status === 404) return null;
	throw e;
};

/**
 * 未看的线程各做了什么，按线程 id；没读到或没有记录的不在里面。
 * 控制面还没有这个接口时 `supported` 为假，收件箱照旧版的样子显示。
 */
export function useThreadResults(): {
	results: ReadonlyMap<string, ThreadResult>;
	supported: boolean;
	/** 第一次还没取到：先别画，不然取到时每条会长高一截。取失败过就不等了 */
	pending: boolean;
} {
	const { data, isPending, failureCount } = useQuery({
		queryKey: KEY,
		queryFn: () => unwrap(api.GET("/api/v1/thread-results")).catch(noneIf404),
	});
	return useMemo(
		() => ({
			results: data
				? new Map(data.results.map((r) => [r.threadId, r] as const))
				: NONE,
			supported: data !== null,
			pending: isPending && failureCount === 0,
		}),
		[data, isPending, failureCount],
	);
}

/** 一条线程的完整结论与改过的文件；什么都没留下时是 null。 */
export function useThreadResult(threadId: string) {
	return useQuery({
		queryKey: [...KEY, threadId],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/result", {
					params: { path: { id: threadId } },
				}),
			).catch(noneIf404),
	});
}

export function useRealtimeThreadResultsSync(
	client: Pick<RealtimeClient, "onThreadResultChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const off = client.onThreadResultChanged((threadId) => {
			if (threadId !== null)
				qc.setQueryData<Schemas["ThreadResultList"] | null>(KEY, (list) =>
					list?.results.some((r) => r.threadId === threadId)
						? {
								...list,
								results: list.results.filter((r) => r.threadId !== threadId),
							}
						: list,
				);
			timer ??= setTimeout(() => {
				timer = undefined;
				invalidateRealtime(qc, client, { queryKey: KEY });
			}, SETTLE_MS);
		});
		return () => {
			clearTimeout(timer);
			off();
		};
	}, [client, qc]);
}
