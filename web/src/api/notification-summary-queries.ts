/**
 * 通知摘要：`GET / PUT /api/v1/settings/notification-summary`，缺省关闭、超时 8 秒。
 * 开启后线程完成通知在去抖期间请模型（`model`；不选时 default 角色）按思考档位（`thinkingLevel`；不选时模型缺省）
 * 把最后一条回复总结成一两句再推送；超时或失败时用直接转换的纯文本。
 * 写入是乐观的：先改缓存，失败时回滚。
 */
import {
	type UseMutationResult,
	type UseQueryResult,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { mergePatch, type Patch } from "../lib/patch";
import { api, type Schemas, unwrap } from "./client";

export type NotificationSummarySettings =
	Schemas["NotificationSummarySettings"];

export const notificationSummaryKey = [
	"settings",
	"notification-summary",
] as const;

/** 超时的取值范围（秒），与服务端校验一致。 */
export const SUMMARY_TIMEOUT_MIN = 1;
export const SUMMARY_TIMEOUT_MAX = 60;

/** 可选的思考档位，与服务端校验（`gate.ThinkingLevelSupported`）一致；auto、persistent 是会话层的概念，这里没有。 */
export const SUMMARY_THINKING_LEVELS = [
	"off",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
] as const satisfies readonly string[];

const SETTINGS_STALE_MS = 5 * 60_000;

export function useNotificationSummarySettings(): UseQueryResult<NotificationSummarySettings> {
	return useQuery({
		queryKey: notificationSummaryKey,
		queryFn: () => unwrap(api.GET("/api/v1/settings/notification-summary")),
		staleTime: SETTINGS_STALE_MS,
	});
}

/** 改其中几项（null = 不设）：接口整体替换，提交前先取最新值合并；乐观写入，失败回滚。 */
export function useSetNotificationSummary(): UseMutationResult<
	NotificationSummarySettings,
	Error,
	Patch<NotificationSummarySettings>,
	{ prev: NotificationSummarySettings | undefined }
> {
	const qc = useQueryClient();
	const queryKey = notificationSummaryKey;
	return useMutation({
		mutationFn: async (patch) => {
			const latest = await unwrap(
				api.GET("/api/v1/settings/notification-summary"),
			);
			return unwrap(
				api.PUT("/api/v1/settings/notification-summary", {
					body: mergePatch(latest, patch),
				}),
			);
		},
		onMutate: async (patch) => {
			await qc.cancelQueries({ queryKey });
			const prev = qc.getQueryData<NotificationSummarySettings>(queryKey);
			if (prev) qc.setQueryData(queryKey, mergePatch(prev, patch));
			return { prev };
		},
		onError: (_e, _next, context) => {
			if (context?.prev) qc.setQueryData(queryKey, context.prev);
		},
		onSuccess: (saved) => qc.setQueryData(queryKey, saved),
	});
}
