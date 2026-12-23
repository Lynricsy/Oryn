/**
 * Bot 的每日回顾（M54）：`GET / PUT bots/{id}/recap`、`POST bots/{id}/recap/run`。
 * - 回顾到点由控制面汇总这个 Bot 在时间窗内的工作，有活动才投进主线写成回顾；没有活动记 `skipped`、不调模型。
 * - 没有专门的推送：设置或运行变化时服务端推无载荷的 `attention.changed`（巡视也用它），`useRealtimeRecapSync`
 *   （应用壳里调用一次）据此让回顾查询失效；回顾卡上建议的状态取自巡视的近期建议，同一推送也让巡视查询失效。
 *   重连时同样失效。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import { patrolKeys } from "./patrol-queries";
import { invalidateRealtime } from "./realtime-sync";

export type BotRecap = Schemas["BotRecap"];
export type BotRecapInput = Schemas["BotRecapInput"];
export type BotRecapRun = Schemas["BotRecapRun"];
export type BotRecapRunStatus = Schemas["BotRecapRunStatus"];
export type RecapContent = Schemas["RecapContent"];

export const recapKeys = {
	all: ["recap"] as const,
	of: (botId: string) => ["recap", botId] as const,
};

const fetchRecap = (botId: string) =>
	unwrap(
		api.GET("/api/v1/bots/{id}/recap", { params: { path: { id: botId } } }),
	);

export function useBotRecap(botId: string, enabled = true) {
	return useQuery({
		queryKey: recapKeys.of(botId),
		enabled,
		queryFn: () => fetchRecap(botId),
		// 新鲜度全靠推送失效；右栏与设置卡同时挂着时不重复拉
		staleTime: 60_000,
	});
}

/**
 * 改开关、时间、哪几天或时区里的几项：接口整体替换，其余用提交前取到的最新值。
 * 响应就是新的回顾设置（含重算的下次到点）。
 */
export function usePutBotRecap(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (patch: Partial<BotRecapInput>) => {
			const { enabled, minute, days, timezone } = await fetchRecap(botId);
			return unwrap(
				api.PUT("/api/v1/bots/{id}/recap", {
					params: { path: { id: botId } },
					body: { enabled, minute, days, timezone, ...patch },
				}),
			);
		},
		onSuccess: (saved) => qc.setQueryData(recapKeys.of(botId), saved),
	});
}

/** 现在回顾一次：返回这次运行（没有活动时是 `skipped`、`no_activity`）；之后运行记录随之失效。 */
export function useRunBotRecap(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/bots/{id}/recap/run", {
					params: { path: { id: botId } },
				}),
			),
		onSettled: () => qc.invalidateQueries({ queryKey: recapKeys.of(botId) }),
	});
}

/** 对账用到的 realtime 订阅（测试可换成假的）。 */
export type RecapSyncClient = Pick<RealtimeClient, "onAttentionChanged">;

/** 回顾与服务端对账（见文件头）。在调 `realtime.connect()` 的应用壳里调用一次。 */
export function useRealtimeRecapSync(client: RecapSyncClient = realtime): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onAttentionChanged(() => {
				invalidateRealtime(qc, client, { queryKey: recapKeys.all });
				invalidateRealtime(qc, client, { queryKey: patrolKeys.all });
			}),
		[client, qc],
	);
}
