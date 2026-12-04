/**
 * agent 崩溃后自动续跑（issue #9）：全局开关 `GET / PUT /api/v1/settings/agent-auto-resume`，缺省开启；
 * 项目可用 `Project.agentAutoResume` 覆盖（省略 = 继承全局）。写入是乐观的：先改缓存，失败时回滚。
 */
import {
	type UseMutationResult,
	type UseQueryResult,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type AgentAutoResumeSettings = Schemas["AgentAutoResumeSettings"];

export const agentAutoResumeSettingsKey = [
	"settings",
	"agent-auto-resume",
] as const;

const SETTINGS_STALE_MS = 5 * 60_000;

export function useAgentAutoResumeSettings(): UseQueryResult<AgentAutoResumeSettings> {
	return useQuery({
		queryKey: agentAutoResumeSettingsKey,
		queryFn: () => unwrap(api.GET("/api/v1/settings/agent-auto-resume")),
		staleTime: SETTINGS_STALE_MS,
	});
}

export function useSetAgentAutoResume(): UseMutationResult<
	AgentAutoResumeSettings,
	Error,
	boolean,
	{ prev: AgentAutoResumeSettings | undefined }
> {
	const qc = useQueryClient();
	const queryKey = agentAutoResumeSettingsKey;
	return useMutation({
		mutationFn: (enabled: boolean) =>
			unwrap(
				api.PUT("/api/v1/settings/agent-auto-resume", { body: { enabled } }),
			),
		onMutate: async (enabled) => {
			await qc.cancelQueries({ queryKey });
			const prev = qc.getQueryData<AgentAutoResumeSettings>(queryKey);
			qc.setQueryData<AgentAutoResumeSettings>(queryKey, { enabled });
			return { prev };
		},
		onError: (_e, _enabled, context) => {
			if (context?.prev) qc.setQueryData(queryKey, context.prev);
		},
		onSuccess: (saved) => qc.setQueryData(queryKey, saved),
	});
}
