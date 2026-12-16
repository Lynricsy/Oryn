/**
 * Bot 的巡视与建议（M49）：`GET / PUT bots/{id}/patrol`、`PUT bots/{id}/patrol/suggest-limit`、
 * `POST bots/{id}/patrol/run`、`POST bots/{id}/suggestions/{sid}/start | dismiss`。
 * - 巡视按规则生成建议卡，不调模型；建议经 `GET assistant/attention` 的 `upcoming`（`kind: suggestion`）出现在
 *   右栏与收件箱的「接下来」里。建议变了服务端推 `attention.changed`（`useRealtimeAttentionSync` 已让 `["attention"]` 失效）。
 * - 巡视设置没有专门的推送：写入与处理建议后让该 Bot 的巡视查询失效，打开 Bot 详情时重新取。
 * - 开始 / 不要了只能从 open 转一次，重复或已过期 → 409 `suggestion_resolved`：调用方提示后刷新列表。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { attentionKeys } from "./attention-queries";
import { api, type Schemas, unwrap } from "./client";

export type BotPatrol = Schemas["BotPatrol"];
export type BotSuggestion = Schemas["BotSuggestion"];
export type BotSuggestionKind = Schemas["BotSuggestionKind"];
export type BotSuggestionStatus = Schemas["BotSuggestionStatus"];
export type SuggestionAction = "start" | "dismiss";

export const patrolKeys = {
	all: ["patrol"] as const,
	of: (botId: string) => ["patrol", botId] as const,
};

export function useBotPatrol(botId: string, enabled = true) {
	return useQuery({
		queryKey: patrolKeys.of(botId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/patrol", {
					params: { path: { id: botId } },
				}),
			),
	});
}

/** 开关巡视；`null` = 回到默认。响应就是新的巡视状态；关掉时开着的建议一并过期，「接下来」随之失效。 */
export function usePutBotPatrol(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (on: boolean | null) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/patrol", {
					params: { path: { id: botId } },
					body: { on },
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(patrolKeys.of(botId), saved);
			void qc.invalidateQueries({ queryKey: attentionKeys.all });
		},
	});
}

/** 设 Bot 自己提建议每 24 小时的上限（0–20，0 = 不许提）；`null` = 回到默认。不影响已有的建议。 */
export function usePutBotSuggestLimit(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ daily }: { daily: number | null }) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/patrol/suggest-limit", {
					params: { path: { id: botId } },
					body: { daily },
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(patrolKeys.of(botId), saved);
		},
	});
}

/** 现在看一眼：立即跑一轮（巡视关着 → 409 `patrol_off`）。 */
export function useRunBotPatrol(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.POST("/api/v1/bots/{id}/patrol/run", {
					params: { path: { id: botId } },
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(patrolKeys.of(botId), saved);
			void qc.invalidateQueries({ queryKey: attentionKeys.all });
		},
	});
}

/** 开始 / 不要一条建议；成功或失败（409 已处理）后都让「接下来」与该 Bot 的巡视记录失效。 */
export function useResolveSuggestion() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({
			botId,
			id,
			action,
		}: {
			botId: string;
			id: string;
			action: SuggestionAction;
		}) => {
			const params = { params: { path: { id: botId, sid: id } } };
			return unwrap(
				action === "start"
					? api.POST("/api/v1/bots/{id}/suggestions/{sid}/start", params)
					: api.POST("/api/v1/bots/{id}/suggestions/{sid}/dismiss", params),
			);
		},
		onSettled: (_data, _err, v) => {
			void qc.invalidateQueries({ queryKey: attentionKeys.all });
			void qc.invalidateQueries({ queryKey: patrolKeys.of(v.botId) });
		},
	});
}
