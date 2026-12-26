/**
 * Bot 单独选的模型：`GET / PUT bots/{id}/model`。`model` 省略 = 跟随通用设置（`general`）；`unavailable` = 选的模型
 * 现在用不了，主线正用着通用设置的模型。没有专门的推送：写入后直接写回缓存，打开 Bot 详情时重新取。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

const keyOf = (botId: string) => ["bots", "model", botId] as const;

export function useBotModel(botId: string) {
	return useQuery({
		queryKey: keyOf(botId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/model", { params: { path: { id: botId } } }),
			),
	});
}

/** 单独选模型；`null` = 回到跟随通用设置。响应就是新的状态。 */
export function usePutBotModel(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (model: Schemas["ModelRef"] | null) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/model", {
					params: { path: { id: botId } },
					body: { model },
				}),
			),
		onSuccess: (saved) => qc.setQueryData(keyOf(botId), saved),
	});
}
