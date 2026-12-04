/**
 * 多 Bot（M44）的查询与写入：Bot 列表与单个 Bot、新建、归档 / 取消归档、各 Bot 的主线备忘与技能、各 Bot 的主线。
 * - Bot 列表（`GET bots`）拉到时顺带把每个 Bot 写进 `identityKeys.bot(id)`：侧栏与设置页逐个读身份时不再各发一次请求。
 * - `bots.changed` 与每次（重新）连上时让列表失效（`useRealtimeBotsSync`）；身份变更另走 `assistant.identity.changed`。
 * - 备忘与技能都按 Bot 走 `bots/{id}/notes`、`bots/{id}/skills*`（主 Bot 也一样，旧的单例路径只是它的别名）。
 *   技能没有 WS 推送：删除成功后让该 Bot 的技能查询全部失效。
 */
import {
	keepPreviousData,
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { PRIMARY_BOT_ID } from "../lib/bots";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { indexStore } from "../state/stores";
import { api, type Schemas, type Thread, unwrap } from "./client";
import { fetchBot, identityKeys } from "./identity-queries";

export type Bot = Schemas["Bot"];
export type BotSkillSummary = Schemas["BotSkillSummary"];

/** 主线备忘的长度上限（Unicode 字符，同服务端）。 */
export const NOTES_LIMIT = 1500;

export const botKeys = {
	/** 前缀：两种列表一起失效 */
	lists: ["bots", "list"] as const,
	/** `archived` = 含已归档的专职 Bot */
	list: (archived: boolean) => ["bots", "list", archived] as const,
	notes: (botId: string) => ["bots", "notes", botId] as const,
	skills: (botId: string) => ["bots", "skills", botId] as const,
	/** `version` 省略 = 现行版本 */
	skill: (botId: string, name: string, version?: number) =>
		["bots", "skills", botId, name, version ?? "current"] as const,
};

/** 把列表里的每个 Bot 写进它自己的缓存（身份从那里读）。 */
function seedBots(qc: QueryClient, bots: readonly Bot[]): void {
	for (const b of bots) qc.setQueryData(identityKeys.bot(b.id), b);
}

/** Bot 列表：主 Bot 在前，专职 Bot 按创建先后；`archived` 时含已归档的。 */
export function useBots(archived = false, enabled = true) {
	const qc = useQueryClient();
	return useQuery({
		queryKey: botKeys.list(archived),
		enabled,
		queryFn: async () => {
			const res = await unwrap(
				api.GET("/api/v1/bots", {
					params: { query: archived ? { archived: true } : {} },
				}),
			);
			seedBots(qc, res.bots);
			return res;
		},
	});
}

/** 一个 Bot（含已归档的）。 */
export function useBot(id: string, enabled = true) {
	return useQuery({
		queryKey: identityKeys.bot(id),
		enabled,
		queryFn: () => fetchBot(id),
	});
}

/** 新建专职 Bot；成功后写进缓存、列表失效（`bots.changed` 推送之外的兜底）。结果可能带 `warning`（超过 20 个时）。 */
export function useCreateBot() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (body: Schemas["BotCreate"]) =>
			unwrap(api.POST("/api/v1/bots", { body })),
		onSuccess: (res) => {
			qc.setQueryData(identityKeys.bot(res.bot.id), res.bot);
			void qc.invalidateQueries({ queryKey: botKeys.lists });
		},
	});
}

/** 归档 / 取消归档一个专职 Bot（主线随之归档或恢复，它的定时暂停或恢复）。 */
export function useSetBotArchived() {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: ({ id, archived }: { id: string; archived: boolean }) =>
			archived
				? unwrap(
						api.POST("/api/v1/bots/{id}/archive", {
							params: { path: { id } },
						}),
					)
				: unwrap(
						api.POST("/api/v1/bots/{id}/unarchive", {
							params: { path: { id } },
						}),
					),
		onSuccess: (bot) => {
			qc.setQueryData(identityKeys.bot(bot.id), bot);
			void qc.invalidateQueries({ queryKey: botKeys.lists });
		},
	});
}

/** Bot 列表与服务端对账：收到 `bots.changed`、或 WS（重新）连上时让列表失效。在应用壳里调用一次。 */
export function useRealtimeBotsSync(
	client: Pick<RealtimeClient, "onBotsChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onBotsChanged(() => {
				void qc.invalidateQueries({ queryKey: botKeys.lists });
			}),
		[client, qc],
	);
}

/**
 * 确保并取回某个 Bot 的主线（没有则由服务端创建，服务端按 Bot 单飞）；结果并入线程索引。
 * 主 Bot 走 `GET assistant/main`，专职 Bot 走 `GET bots/{id}/main`。
 */
export async function ensureBotMain(botId: string): Promise<Thread> {
	const res =
		botId === PRIMARY_BOT_ID
			? await unwrap(api.GET("/api/v1/assistant/main"))
			: await unwrap(
					api.GET("/api/v1/bots/{id}/main", {
						params: { path: { id: botId } },
					}),
				);
	indexStore.getState().upsertThread(res.thread);
	return res.thread;
}

export function useBotNotes(botId: string, enabled = true) {
	return useQuery({
		queryKey: botKeys.notes(botId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/notes", {
					params: { path: { id: botId } },
				}),
			),
	});
}

/** 整体改写备忘；成功后写回缓存。 */
export function usePutBotNotes(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (text: string) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/notes", {
					params: { path: { id: botId } },
					body: { text },
				}),
			),
		onSuccess: (saved) => qc.setQueryData(botKeys.notes(botId), saved),
	});
}

/** 某个 Bot 的现行技能（已删除的不列）。 */
export function useBotSkills(botId: string) {
	return useQuery({
		queryKey: botKeys.skills(botId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/skills", {
					params: { path: { id: botId } },
				}),
			),
	});
}

/**
 * 某个技能的一版（正文 + 全部版本，新的在前）；`version` 省略 = 现行版本（已删除 → 404）。
 * 切换版本时先留着上一版（同一个观察者），版本选择器不闪掉。
 */
export function useBotSkill(botId: string, name: string, version?: number) {
	return useQuery({
		queryKey: botKeys.skill(botId, name, version),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/skills/{name}", {
					params: {
						path: { id: botId, name },
						query: version === undefined ? {} : { version },
					},
				}),
			),
		placeholderData: keepPreviousData,
	});
}

/** 删除技能（写一个墓碑版，历史仍可按版本读）；成功后该 Bot 的列表与详情全部失效。 */
export function useDeleteBotSkill(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: async (name: string) => {
			await unwrap(
				api.DELETE("/api/v1/bots/{id}/skills/{name}", {
					params: { path: { id: botId, name } },
				}),
			);
		},
		onSuccess: () => qc.invalidateQueries({ queryKey: botKeys.skills(botId) }),
	});
}
