/**
 * 多 Bot（M44）的查询与写入：Bot 列表与单个 Bot、新建、归档 / 取消归档、各 Bot 的主线备忘与技能、各 Bot 的主线与电脑。
 * - Bot 列表（`GET bots`）拉到时顺带把每个 Bot 写进 `identityKeys.bot(id)`：侧栏与设置页逐个读身份时不再各发一次请求。
 * - `bots.changed` 与每次（重新）连上时让列表失效（`useRealtimeBotsSync`）；身份变更另走 `assistant.identity.changed`。
 * - 备忘与技能都按 Bot 走 `bots/{id}/notes`、`bots/{id}/skills*`（主 Bot 也一样，旧的单例路径只是它的别名）。
 *   技能没有 WS 推送：删除成功后让该 Bot 的技能查询全部失效。
 * - 电脑同样按 Bot 走 `bots/{id}/computer*`（`/assistant/computer*` 只是主 Bot 的别名）：动作与改绑的响应体就是新的状态，
 *   直接写回缓存；改绑另让该 Bot 与列表失效（`Bot.computerBinding` 随之变）。
 * - 屏借用的浏览器 Profile（M45）：`PUT | DELETE bots/{id}/computer/profile`，响应同样是新的电脑状态；另让 Profile 列表
 *   （持有者变了）与 orb 列表（屏的桌面镜像变了）失效。
 * - 能碰到什么（M48，`GET bots/{id}/reach`）：只读汇总，没有专门的推送；`bots.changed`、改绑与借还 Profile 后失效，
 *   其余（联网、MCP、守门人、GitHub、SSH、密钥在各自设置页改）靠打开页面时重新取。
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
import { qk } from "./queries";
import { invalidateRealtime } from "./realtime-sync";

export type Bot = Schemas["Bot"];
export type BotSkillSummary = Schemas["BotSkillSummary"];
/** 某个 Bot 的电脑（形状同旧的助手电脑）。 */
export type BotComputer = Schemas["AssistantComputer"];
/** 电脑绑定的三种选择（`own` 写回时是独立电脑的 orb id）。 */
export type ComputerBindingChoice =
	Schemas["BotComputerBindingInput"]["binding"];
export type ComputerAction = "wake" | "pause" | "reset";
/** 给 Bot 的屏借用的 Profile 与方式（M45）；`null` = 归还。 */
export type BotComputerProfileChoice =
	| Schemas["BotComputerProfileInput"]
	| null;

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
	/** 前缀：全部 Bot 的电脑（共享电脑的状态由几个 Bot 共用） */
	computers: ["bots", "computer"] as const,
	computer: (botId: string) => ["bots", "computer", botId] as const,
	/** 前缀：全部 Bot 的「能碰到什么」 */
	reaches: ["bots", "reach"] as const,
	reach: (botId: string) => ["bots", "reach", botId] as const,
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
		staleTime: 30_000,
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
		staleTime: 30_000,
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
		// 选着的角色在别处删掉了：让选角色的列表跟上
		onError: () =>
			void qc.invalidateQueries({ queryKey: identityKeys.characters }),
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
				invalidateRealtime(qc, client, { queryKey: botKeys.lists });
				invalidateRealtime(qc, client, { queryKey: botKeys.reaches });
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

/** 整体改写备忘；成功后写回缓存（先取消在途的读取，免得保存前读到的旧值晚到盖回来）。 */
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
		onSuccess: async (saved) => {
			await qc.cancelQueries({ queryKey: botKeys.notes(botId) });
			qc.setQueryData(botKeys.notes(botId), saved);
		},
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

/** `Bot.computerBinding`（`shared` / `none` / orb id）→ 绑定的种类。 */
export function bindingChoice(binding: string): ComputerBindingChoice {
	return binding === "shared" || binding === "none" ? binding : "own";
}

/** 某个 Bot 的电脑状态；有过渡态（唤醒、冻结中）时每 2 秒轮询一次，稳定后停。 */
export function useBotComputer(botId: string, enabled = true) {
	return useQuery({
		queryKey: botKeys.computer(botId),
		enabled,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/computer", {
					params: { path: { id: botId } },
				}),
			),
		refetchInterval: (q) => {
			const s = q.state.data?.state;
			return s &&
				s !== "ready" &&
				s !== "frozen" &&
				s !== "stopped" &&
				s !== "failed" &&
				s !== "deleted"
				? 2000
				: false;
		},
	});
}

/** 唤醒（共享电脑没有则创建，等到就绪）、暂停（冻结）、重置（共享电脑删除、下次用到时重建；独立电脑删除并立即新建一台）。 */
export function useBotComputerAction(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (action: ComputerAction) => {
			const params = { params: { path: { id: botId } } };
			switch (action) {
				case "wake":
					return unwrap(api.POST("/api/v1/bots/{id}/computer/wake", params));
				case "pause":
					return unwrap(api.POST("/api/v1/bots/{id}/computer/pause", params));
				case "reset":
					return unwrap(api.POST("/api/v1/bots/{id}/computer/reset", params));
			}
		},
		onSuccess: (saved) => qc.setQueryData(botKeys.computer(botId), saved),
		// orb 列表也要刷新：电脑可能刚建出来或已删除（推送之外的兜底）；独立电脑重置后绑定换成新的 orb id。
		// 共享电脑是几个 Bot 共用的一台：全部 Bot 的电脑状态一起失效
		onSettled: () => {
			void qc.invalidateQueries({ queryKey: botKeys.computers });
			void qc.invalidateQueries({ queryKey: qk.orbs });
			void qc.invalidateQueries({ queryKey: identityKeys.bot(botId) });
			// 第一次唤醒后电脑的工具定义才缓存：computer 组随之变
			void qc.invalidateQueries({ queryKey: botKeys.reach(botId) });
		},
	});
}

/**
 * 改电脑绑定（`PUT bots/{id}/computer/binding`）：`own` 有未删除的独立电脑就用它，没有就新建一台。
 * 成功后写回该 Bot 的电脑与 `computerBinding`，再让该 Bot、列表与 orb 列表失效。
 */
export function usePutBotComputerBinding(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (binding: ComputerBindingChoice) =>
			unwrap(
				api.PUT("/api/v1/bots/{id}/computer/binding", {
					params: { path: { id: botId } },
					body: { binding },
				}),
			),
		onSuccess: (saved) => {
			qc.setQueryData(botKeys.computer(botId), saved);
			const bot = qc.getQueryData<Bot>(identityKeys.bot(botId));
			if (bot && saved.binding)
				qc.setQueryData(identityKeys.bot(botId), {
					...bot,
					computerBinding: saved.binding,
				});
		},
		onSettled: () => {
			void qc.invalidateQueries({ queryKey: identityKeys.bot(botId) });
			void qc.invalidateQueries({ queryKey: botKeys.lists });
			void qc.invalidateQueries({ queryKey: qk.orbs });
			void qc.invalidateQueries({ queryKey: botKeys.reach(botId) });
		},
	});
}

/**
 * 给 Bot 的屏借用浏览器 Profile（`PUT bots/{id}/computer/profile`）或归还（`null` → `DELETE`）。
 * 被别的屏独占时抛 409 `profile_in_use`（`ProfileInUseConflict`，见 `profileConflictOf`），不做任何改动。
 */
export function useBotComputerProfile(botId: string) {
	const qc = useQueryClient();
	return useMutation({
		mutationFn: (choice: BotComputerProfileChoice) => {
			const params = { params: { path: { id: botId } } };
			return choice
				? unwrap(
						api.PUT("/api/v1/bots/{id}/computer/profile", {
							...params,
							body: choice,
						}),
					)
				: unwrap(api.DELETE("/api/v1/bots/{id}/computer/profile", params));
		},
		onSuccess: (saved) => qc.setQueryData(botKeys.computer(botId), saved),
		onSettled: () => {
			void qc.invalidateQueries({ queryKey: botKeys.computers });
			void qc.invalidateQueries({ queryKey: qk.browserProfiles });
			void qc.invalidateQueries({ queryKey: qk.orbs });
			void qc.invalidateQueries({ queryKey: botKeys.reach(botId) });
		},
	});
}

/** 这个 Bot 能碰到什么（M48，只读汇总；不含凭据值，不唤醒电脑）。 */
export function useBotReach(botId: string) {
	return useQuery({
		queryKey: botKeys.reach(botId),
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/bots/{id}/reach", {
					params: { path: { id: botId } },
				}),
			),
	});
}
