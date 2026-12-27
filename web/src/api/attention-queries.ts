/**
 * 跨 Bot「等你的 / 接下来」（M48，`GET assistant/attention?botId=`）：收件箱、Bot 主线右栏与助手分区入口共用一份查询。
 * 不轮询：`useRealtimeAttentionSync`（应用壳里调用一次）在这些时候让 `["attention"]` 前缀的查询全部失效——
 * WS `attention.changed`（卡片挂出 / 解决、派出的线程进出等你 / 在跑，服务端节流 1 秒）、`schedules.changed`、`github.changed`、
 * `bots.changed`、WS（重新）连上（以上监听者在连接建立时都会被调用），以及 `index.patch` 改了与聚合有关的线程字段
 * （状态、归档、种类、所属 / 派出的 Bot）时。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { markUnclear } from "../lib/attention";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { changedThreadIds, type IndexState, indexStore } from "../state/stores";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime, isRealtimeReconciling } from "./realtime-sync";

export const attentionKeys = {
	all: ["attention"] as const,
	/** botId 省略 = 全部 Bot */
	of: (botId?: string) => ["attention", botId ?? ""] as const,
};

const withUnclear = (d: Schemas["AssistantAttention"]) => ({
	...d,
	waiting: markUnclear(d.waiting),
});

/** 某个 Bot（省略 = 全部 Bot）的「等你的」「在跑」「接下来」。 */
export function useAttention(botId?: string, enabled = true) {
	return useQuery({
		queryKey: attentionKeys.of(botId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/assistant/attention", {
					params: { query: botId ? { botId } : {} },
				}),
			),
		select: withUnclear,
		// 新鲜度全靠推送失效；挂载多处（侧栏入口、收件箱、右栏）时不重复拉
		staleTime: 60_000,
	});
}

/** 对账用到的 realtime 订阅（测试可换成假的）。 */
export type AttentionSyncClient = Pick<
	RealtimeClient,
	| "onAttentionChanged"
	| "onSchedulesChanged"
	| "onGitHubChanged"
	| "onBotsChanged"
>;

/** 「等你的」与服务端对账（见文件头）。在调 `realtime.connect()` 的应用壳里调用一次。 */
export function useRealtimeAttentionSync(
	client: AttentionSyncClient = realtime,
	index: Pick<typeof indexStore, "subscribe"> = indexStore,
): void {
	const qc = useQueryClient();
	useEffect(() => {
		let reconciledThisTick = false;
		const invalidateFromWs = () => {
			if (isRealtimeReconciling(client)) {
				if (reconciledThisTick) return;
				reconciledThisTick = true;
				queueMicrotask(() => {
					reconciledThisTick = false;
				});
			}
			invalidateRealtime(qc, client, { queryKey: attentionKeys.all });
		};
		const offs = [
			client.onAttentionChanged(invalidateFromWs),
			client.onSchedulesChanged(invalidateFromWs),
			client.onGitHubChanged(invalidateFromWs),
			client.onBotsChanged(invalidateFromWs),
			index.subscribe((s: IndexState, prev: IndexState) => {
				if (s.threads === prev.threads) return;
				// 冷启动首次收到 WS `index` 快照（loaded: false -> true）只建立基线，不触发额外重拉
				if (!prev.loaded && s.loaded) return;
				for (const id of changedThreadIds(s, prev)) {
					const a = s.threads[id];
					const b = prev.threads[id];
					if (a === b) continue;
					if (
						!a ||
						!b ||
						a.state !== b.state ||
						a.archivedAt !== b.archivedAt ||
						a.kind !== b.kind ||
						a.botId !== b.botId ||
						a.originBotId !== b.originBotId
					) {
						void qc.invalidateQueries({ queryKey: attentionKeys.all });
						break;
					}
				}
			}),
		];
		return () => {
			for (const off of offs) off();
		};
	}, [client, index, qc]);
}
