/**
 * 做完的活：每条线程最近一次做完的结论与改动。摘要一次取回全部未看的；全文点开才取。
 * 变化经 WS `thread_result.changed` 推送，合并一秒内的再失效；WS 每次重新连上时失效一次。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type ThreadResult = Schemas["ThreadResult"];
export type ThreadResultDetail = Schemas["ThreadResultDetail"];

const KEY = ["thread-results"] as const;
const NONE: ReadonlyMap<string, ThreadResult> = new Map();

/** 几条线程差不多同时做完时只重取一次。 */
const SETTLE_MS = 1000;

/** 未看的线程各做了什么，按线程 id；没读到或没有记录的不在里面。 */
export function useThreadResults(): ReadonlyMap<string, ThreadResult> {
	const { data } = useQuery({
		queryKey: KEY,
		queryFn: () => unwrap(api.GET("/api/v1/thread-results")),
	});
	return useMemo(
		() =>
			data ? new Map(data.results.map((r) => [r.threadId, r] as const)) : NONE,
		[data],
	);
}

/** 一条线程的完整结论与改过的文件。 */
export function useThreadResult(threadId: string) {
	return useQuery({
		queryKey: [...KEY, threadId],
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/threads/{id}/result", {
					params: { path: { id: threadId } },
				}),
			),
	});
}

export function useRealtimeThreadResultsSync(
	client: Pick<RealtimeClient, "onThreadResultChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(() => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		const off = client.onThreadResultChanged(() => {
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
