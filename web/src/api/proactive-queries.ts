/**
 * 主动消息（M55）的 REST：设置（三个每日推送上限与主动偏好，只改传入的字段，信封里带过去 24 小时的用量）与偏好文字的历史版本。
 * 写入成功后应答的信封直接写回缓存，并让版本列表失效（文字变了会多出一版）。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";

export type ProactiveSettings = Schemas["ProactiveSettings"];
export type ProactiveSettingsPatch = Schemas["ProactiveSettingsPatch"];
export type ProactiveSettingsEnvelope = Schemas["ProactiveSettingsEnvelope"];
export type ProactivePrefsVersion = Schemas["ProactivePrefsVersion"];

/** 主动偏好的长度上限（Unicode 字符，同服务端）。 */
export const PROACTIVE_PREFS_LIMIT = 1500;
/** 普通、紧急主动推送每日上限的最大值（同服务端）。 */
export const PROACTIVE_DAILY_MAX = 50;
/** 对话跟进每日上限的最大值（同服务端）。 */
export const PROACTIVE_FOLLOWUP_MAX = 10;

export const proactiveKeys = {
	all: ["proactive"] as const,
	settings: ["proactive", "settings"] as const,
	versions: ["proactive", "versions"] as const,
};

export function useProactiveSettings() {
	return useQuery({
		queryKey: proactiveKeys.settings,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/proactive")),
	});
}

/** 只改传入的字段（PATCH）。 */
export function usePatchProactiveSettings() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: ProactiveSettingsPatch) =>
			unwrap(api.PATCH("/api/v1/assistant/proactive", { body })),
		onSuccess: (saved) => {
			qc.setQueryData(proactiveKeys.settings, saved);
			void qc.invalidateQueries({ queryKey: proactiveKeys.versions });
		},
	});
}

/** 偏好文字被覆盖前的最近 10 版（新的在前）；历史对话框打开时才取。 */
export function useProactivePrefsVersions(enabled: boolean) {
	return useQuery({
		queryKey: proactiveKeys.versions,
		enabled,
		queryFn: () => unwrap(api.GET("/api/v1/assistant/proactive/versions")),
	});
}
