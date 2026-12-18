/**
 * Bot 的顾问开关：`GET / PUT bots/{id}/advisor`。
 * - 顾问是 omp 的 advisor：第二个模型旁听每个回合并插入建议。`on` 是生效值：主人给这个 Bot 设过就按设的（`custom`），
 *   否则跟随全局 `config.yml` 的 `advisor.enabled`（`global`）。`null` = 回到跟随全局。
 * - 没有专门的推送：写入后直接写回缓存；全局 config.yml 在别处改了，打开 Bot 详情时重新取。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type BotAdvisor = Schemas["BotAdvisor"];

export const advisorKeys = {
	of: (botId: string) => ["bots", "advisor", botId] as const,
};

export function useBotAdvisor(botId: string) {
	return useQuery({
		queryKey: advisorKeys.of(botId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/advisor", {
					params: { path: { id: botId } },
				}),
			),
	});
}

/** 开关顾问；`null` = 回到跟随全局。响应就是新的开关状态。 */
export function usePutBotAdvisor(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (on: boolean | null) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/advisor", {
					params: { path: { id: botId } },
					body: { on },
				}),
			),
		onSuccess: (saved) => qc.setQueryData(advisorKeys.of(botId), saved),
	});
}
