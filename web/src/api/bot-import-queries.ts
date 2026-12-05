/**
 * Bot 模板与导入导出（M47）的查询与写入：内置模板、给旧助手的导出提示词、预览、按选择导入、导出。
 * - 预览只归一化、不写库，用 mutation（每次都是对一段新内容的一次性计算，不缓存）。
 * - 导入成功后让 `["bots"]` 前缀（列表、各 Bot 的身份、备忘、技能、电脑）与定时全部失效：导入建了 Bot、写了技能与暂停的定时
 *   （`bots.changed` 推送之外的兜底；技能与定时的变更没有逐个推送）。
 */
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "./client";
import { scheduleKeys } from "./schedule-queries";

export type BotPackage = Schemas["BotPackage"];
export type BotTemplate = Schemas["BotTemplate"];
export type BotImportPreview = Schemas["BotImportPreview"];
export type BotImportPreviewBot = Schemas["BotImportPreviewBot"];
export type BotImportSelection = Schemas["BotImportSelection"];
export type BotImportReport = Schemas["BotImportReport"];
export type BotImportReportBot = Schemas["BotImportReportBot"];

/** 不放在 `["bots"]` 前缀下：导入后整个前缀失效时不必重取模板与提示词。 */
export const botImportKeys = {
	templates: ["bot-import", "templates"] as const,
	prompt: (lang: "zh" | "en") => ["bot-import", "prompt", lang] as const,
};

/** 内置模板（服务端 embed，不会变）。 */
export function useBotTemplates() {
	return useQuery({
		queryKey: botImportKeys.templates,
		staleTime: Number.POSITIVE_INFINITY,
		queryFn: async () =>
			(await unwrap(api.GET("/api/v1/bots/templates"))).templates,
	});
}

/** 给旧助手的导出提示词（按语言）。 */
export function useBotImportPrompt(lang: "zh" | "en", enabled = true) {
	return useQuery({
		queryKey: botImportKeys.prompt(lang),
		enabled,
		staleTime: Number.POSITIVE_INFINITY,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/import/prompt", {
					params: { query: { lang } },
				}),
			),
	});
}

/** 预览一个包：请求体就是包本身（未经校验的 JSON，由服务端归一化）。 */
export function usePreviewBotImport() {
	return useMutation({
		mutationFn: (pkg: unknown) =>
			unwrap(
				api.POST("/api/v1/bots/import/preview", { body: pkg as BotPackage }),
			),
	});
}

/** 按选择导入；成功后 Bot 与定时相关的查询全部失效。 */
export function useImportBots() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: { package: unknown; selection: BotImportSelection }) =>
			unwrap(
				api.POST("/api/v1/bots/import", {
					body: {
						package: body.package as BotPackage,
						selection: body.selection,
					},
				}),
			),
		onSuccess: () => {
			void qc.invalidateQueries({ queryKey: ["bots"] });
			void qc.invalidateQueries({ queryKey: scheduleKeys.all });
		},
	});
}

/** 导出一个 Bot（`memory` = 带私有记忆的工作日志，只对专职 Bot 有意义）。 */
export function useExportBot(botId: string) {
	return useMutation({
		mutationFn: (memory: boolean) =>
			unwrap(
				api.GET("/api/v1/bots/{id}/export", {
					params: {
						path: { id: botId },
						query: memory ? { memory: "1" } : {},
					},
				}),
			),
	});
}
