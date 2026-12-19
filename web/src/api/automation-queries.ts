/** 协调动作审计（M9）：协调者与 orb 内 agent 的操作记录，新的在前；系统后台作业总览（M55，只读）。 */
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type AutomationAction = Schemas["AutomationAction"];
export type SystemJob = Schemas["SystemJob"];

export const automationKeys = {
	all: ["automation", "actions"] as const,
	jobs: ["automation", "jobs"] as const,
	list: (thread: string | undefined, limit: number) =>
		["automation", "actions", { thread, limit }] as const,
};

/** 系统后台作业（研究、巡视、每日回顾、主人记忆），按服务端顺序。 */
export function useSystemJobs() {
	return useQuery({
		queryKey: automationKeys.jobs,
		queryFn: () => unwrap(api.GET("/api/v1/automation/jobs")),
	});
}

/** 「加载更多」靠增大 `limit` 重取；换页期间保留上一页，列表不闪空。 */
export function useAutomationActions({
	thread,
	limit,
}: {
	thread?: string;
	limit: number;
}) {
	return useQuery({
		queryKey: automationKeys.list(thread, limit),
		placeholderData: keepPreviousData,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/automation/actions", {
					params: { query: { ...(thread ? { thread } : {}), limit } },
				}),
			),
	});
}
