/**
 * Bot 的备忘旧版与私有工作日志（M49）：
 * - 备忘旧版：`GET bots/{id}/notes/versions`（最近 10 次被覆盖前的文本，新的在前）、`POST bots/{id}/notes/restore`
 *   （恢复一版；当前文本也存成一版，所以恢复可以再撤）。恢复成功后把新备忘写回 `botKeys.notes`、旧版列表失效。
 *   备忘没有推送：打开历史时重新取。
 * - 私有日志（只有专职 Bot 有）：`GET bots/{id}/journal?offset=&limit=`（≤ 20，新的在前）、`DELETE bots/{id}/journal/{docId}`
 *   （删了不可恢复）。主 Bot → 400 `primary_bot_no_private_memory`，记忆未启用 → 409 `bot_memory_unavailable`。
 */
import {
	keepPreviousData,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { botKeys } from "./bot-queries";
import { api, type Schemas, unwrap } from "./client";

export type BotNotesVersion = Schemas["BotNotesVersion"];
export type BotJournalEntry = Schemas["BotJournalEntry"];

/** 日志每页条数（服务端上限 20）。 */
export const JOURNAL_PAGE = 10;

export const botMemoryKeys = {
	notesVersions: (botId: string) => ["bots", "notes-versions", botId] as const,
	/** 前缀：某个 Bot 的日志全部页 */
	journal: (botId: string) => ["bots", "journal", botId] as const,
	journalPage: (botId: string, offset: number) =>
		["bots", "journal", botId, offset] as const,
};

export function useBotNotesVersions(botId: string, enabled = true) {
	return useQuery({
		queryKey: botMemoryKeys.notesVersions(botId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/notes/versions", {
					params: { path: { id: botId } },
				}),
			),
	});
}

export function useRestoreBotNotes(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (versionId: number) =>
			unwrap(
				api.POST("/api/v1/bots/{id}/notes/restore", {
					params: { path: { id: botId } },
					body: { versionId },
				}),
			),
		onSuccess: async (saved) => {
			await qc.cancelQueries({ queryKey: botKeys.notes(botId) });
			qc.setQueryData(botKeys.notes(botId), saved);
			void qc.invalidateQueries({
				queryKey: botMemoryKeys.notesVersions(botId),
			});
		},
	});
}

export function useBotJournal(botId: string, offset: number, enabled = true) {
	return useQuery({
		queryKey: botMemoryKeys.journalPage(botId, offset),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/journal", {
					params: {
						path: { id: botId },
						query: { offset, limit: JOURNAL_PAGE },
					},
				}),
			),
		// 翻页时先留着上一页，卡片不闪成转圈
		placeholderData: keepPreviousData,
		retry: false,
	});
}

export function useDeleteBotJournal(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (docId: string) => {
			await unwrap(
				api.DELETE("/api/v1/bots/{id}/journal/{docId}", {
					params: { path: { id: botId, docId } },
				}),
			);
		},
		onSuccess: () =>
			qc.invalidateQueries({ queryKey: botMemoryKeys.journal(botId) }),
	});
}
