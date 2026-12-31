/**
 * 身份设置（M9.6 / M13）的查询与写入：默认 Agent 身份、全局助手（主 Bot，另有头衔、工作内容与 persona）身份、用户头像、
 * role 头像、子 agent 头像、新对话输入框偏好。
 *
 * 新鲜期 5 分钟：转录里每个回合头都挂头像，虚拟列表滚动时反复挂载，默认的 0 会让每次挂载都重新请求。
 * 写入方（设置页）成功后直接写回缓存，不靠重新拉取；写入前后都取消在途的读取，
 * 否则 PUT 之前发出的旧 GET 后到会把缓存还原成旧值。queryFn 故意不接 `signal`：
 * 接了之后最后一个观察者卸载（滚出视口）就会中止在途请求，下次挂载又重发。
 * 主 Bot 的身份也会在别处变（Bot 用 `update_profile` 自己改、别的设备保存）：收到 WS `assistant.identity.changed`
 * 与每次（重新）连上时失效，见 `useRealtimeAssistantIdentitySync`。
 * 多 Bot（M44）：主 Bot 的身份仍读 `settings/assistant-identity`（`identityKeys.assistant`，系统通知的头像缓存跟着它），
 * 专职 Bot 的身份就是 `GET bots/{id}` 的 Bot（`identityKeys.bot(id)`，Bot 列表拉到时顺带写入）；写入一律 `PUT bots/{id}/identity`。
 */
import {
	type QueryClient,
	type UseQueryResult,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { agentDefaultGlyph } from "../lib/avatar-defaults";
import { PRIMARY_BOT_ID } from "../lib/bots";
import { host } from "../lib/host";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";
export type IdentityOwner = "agent" | "assistant" | "user";

export const identityKeys = {
	agent: ["settings", "agent-identity"],
	assistant: ["settings", "assistant-identity"],
	user: ["settings", "user-identity"],
	roles: ["settings", "role-identities"],
	agents: ["settings", "agent-avatars"],
	composer: ["settings", "composer"],
	/** 一个 Bot（`GET bots/{id}`）：专职 Bot 的身份从这里读 */
	bot: (id: string) => ["bots", "bot", id] as const,
	/** 角色库（`character-queries.ts`）：换版、删除、恢复都会让用着它的 Bot 的身份变 */
	characters: ["characters"] as const,
} as const;

const SETTINGS_STALE_MS = 5 * 60_000;

/** 身份的读写形状：主 Bot 身份（名字、头衔、工作内容、persona、头像）；Agent 身份只有名字与头像，用户身份只有头像。 */
type Identity = Schemas["AssistantIdentity"];
type AvatarIdentity = Schemas["AvatarIdentity"] & { avatarCharacter?: string };
type RoleIdentityList = Schemas["RoleIdentityList"];
type AgentAvatarList = Schemas["AgentAvatarList"];
type ComposerPrefs = Schemas["ComposerPrefs"];

/** 只取头像几个字段（空串视为未设置）。 */
function avatarOf(v: AvatarIdentity | undefined): AvatarIdentity {
	const out: AvatarIdentity = {};
	if (v?.avatarIcon) out.avatarIcon = v.avatarIcon;
	if (v?.avatarImage) out.avatarImage = v.avatarImage;
	if (v?.avatarCharacter) out.avatarCharacter = v.avatarCharacter;
	return out;
}

/** 全局助手头像的模块级缓存：供非 React 代码（系统通知）即时读取，不发额外请求。 */
let cachedAssistantAvatar: AvatarIdentity | undefined;

export function getCachedAssistantAvatar(): AvatarIdentity | undefined {
	return cachedAssistantAvatar;
}

export function setCachedAssistantAvatar(v: AvatarIdentity | undefined): void {
	cachedAssistantAvatar = v ? avatarOf(v) : undefined;
	if (v !== undefined) {
		host.mobile?.syncAssistantAvatar?.({
			icon: cachedAssistantAvatar?.avatarIcon,
			image: cachedAssistantAvatar?.avatarImage,
		});
	}
}

export async function fetchIdentity(who: IdentityOwner): Promise<Identity> {
	switch (who) {
		case "agent":
			return unwrap(api.GET("/api/v1/settings/agent-identity"));
		case "assistant": {
			const res = await unwrap(api.GET("/api/v1/settings/assistant-identity"));
			setCachedAssistantAvatar(res);
			return res;
		}
		case "user":
			return unwrap(api.GET("/api/v1/settings/user-identity"));
	}
}

function putIdentity(who: IdentityOwner, body: Identity): Promise<Identity> {
	switch (who) {
		case "agent":
			return unwrap(api.PUT("/api/v1/settings/agent-identity", { body }));
		case "assistant":
			return unwrap(api.PUT("/api/v1/settings/assistant-identity", { body }));
		case "user":
			// 用户身份只有头像；名字字段不发
			return unwrap(
				api.PUT("/api/v1/settings/user-identity", { body: avatarOf(body) }),
			);
	}
}

/** 读某个身份（原始值；助手身份的回落见 `useAssistantIdentity`）。 */
export function useIdentity(
	who: IdentityOwner,
	enabled = true,
): UseQueryResult<Identity> {
	return useQuery({
		queryKey: identityKeys[who],
		queryFn: () => fetchIdentity(who),
		staleTime: SETTINGS_STALE_MS,
		enabled,
	});
}

/** 整体替换；调用方传完整对象（名字、头衔、工作内容、persona + 头像），`{}` = 全部清除。 */
export async function saveIdentity(
	qc: QueryClient,
	who: IdentityOwner,
	body: Identity,
): Promise<void> {
	const queryKey = identityKeys[who];
	await qc.cancelQueries({ queryKey });
	const saved = await putIdentity(who, body);
	if (who === "assistant") setCachedAssistantAvatar(saved);
	await qc.cancelQueries({ queryKey });
	qc.setQueryData(queryKey, saved);
}

/** `GET bots/{id}`（`useBot` 与专职 Bot 的身份共用这一个查询）。 */
export function fetchBot(id: string): Promise<Schemas["Bot"]> {
	return unwrap(api.GET("/api/v1/bots/{id}", { params: { path: { id } } }));
}

/** 一个 Bot 身份（原始值）所在的查询键：主 Bot 是助手身份，专职 Bot 是该 Bot。 */
export function botIdentityKey(botId: string): readonly unknown[] {
	return botId === PRIMARY_BOT_ID
		? identityKeys.assistant
		: identityKeys.bot(botId);
}

/** 一次身份编辑只是局部意图：改名字、头衔、工作内容、persona 或头像之一。 */
export type IdentityPatch =
	| { name: string }
	| { title: string }
	| { duties: string }
	| { persona: string }
	| { avatar: AvatarIdentity };

/** PUT 体：当前身份合并本次改动；文字字段去首尾空白后为空则不带；头像的角色、图片、字形至多其一。 */
export function identityBody(
	cur: Identity | undefined,
	patch: IdentityPatch,
): Identity {
	const text = {
		name: cur?.name,
		title: cur?.title,
		duties: cur?.duties,
		persona: cur?.persona,
		...("avatar" in patch ? {} : patch),
	};
	const out: Identity = {};
	for (const k of ["name", "title", "duties", "persona"] as const) {
		const v = text[k]?.trim();
		if (v) out[k] = v;
	}
	const avatar = "avatar" in patch ? patch.avatar : cur;
	if (avatar?.avatarCharacter) out.avatarCharacter = avatar.avatarCharacter;
	else if (avatar?.avatarImage) out.avatarImage = avatar.avatarImage;
	else if (avatar?.avatarIcon) out.avatarIcon = avatar.avatarIcon;
	return out;
}

/** 两个头像是不是同一个：有角色时图片只是它的静态小头像，只比角色。 */
export const faceOf = (v: AvatarIdentity) =>
	v.avatarCharacter ?? v.avatarImage ?? v.avatarIcon;

/** 某个 Bot 此刻的身份（原始值，直接向服务端取）。 */
export const fetchBotIdentity = (botId: string): Promise<Identity> =>
	botId === PRIMARY_BOT_ID ? fetchIdentity("assistant") : fetchBot(botId);

/** 某个 Bot 的身份（原始值；主 Bot 读 `settings/assistant-identity`，专职 Bot 读 `bots/{id}`）。 */
export function useBotIdentityRaw(
	botId: string,
	enabled = true,
): UseQueryResult<Identity> {
	return useQuery<Identity>({
		queryKey: botIdentityKey(botId),
		queryFn: () => fetchBotIdentity(botId),
		staleTime: SETTINGS_STALE_MS,
		enabled,
	});
}

/** Bot 里的身份字段（写进主 Bot 的助手身份缓存用）。 */
function identityOf(bot: Schemas["Bot"]): Identity {
	const out: Identity = {};
	for (const k of [
		"name",
		"title",
		"duties",
		"persona",
		"avatarIcon",
		"avatarImage",
		"avatarCharacter",
	] as const) {
		const v = bot[k];
		if (v) out[k] = v;
	}
	return out;
}

/** 整体替换某个 Bot 的身份（`PUT bots/{id}/identity`）；成功后写回该 Bot 的缓存，主 Bot 另写回助手身份与通知头像缓存。 */
export async function saveBotIdentity(
	qc: QueryClient,
	botId: string,
	body: Identity,
): Promise<void> {
	const keys = [identityKeys.bot(botId), botIdentityKey(botId)];
	const cancel = () =>
		Promise.all(keys.map((queryKey) => qc.cancelQueries({ queryKey })));
	await cancel();
	const saved = await unwrap(
		api.PUT("/api/v1/bots/{id}/identity", {
			params: { path: { id: botId } },
			body,
		}),
	);
	await cancel();
	qc.setQueryData(identityKeys.bot(botId), saved);
	if (saved.isPrimary) {
		const own = identityOf(saved);
		setCachedAssistantAvatar(own);
		qc.setQueryData(identityKeys.assistant, own);
	}
}

/**
 * Bot 身份与服务端对账（M41 / M44）：`assistant.identity.changed` 带 `botId` 时只让该 Bot 的身份失效，不带（旧服务端）
 * 按主 Bot；WS（重新）连上时全部失效（断线期间错过的推送无从补发）。
 * 主 Bot 的身份没有观察者时也重拉（`refetchType: "all"`）：重拉顺带刷新系统通知读的头像缓存（`getCachedAssistantAvatar`）。
 * 在调 `realtime.connect()` 的应用壳里调用一次。
 */
export function useRealtimeAssistantIdentitySync(
	client: Pick<RealtimeClient, "onAssistantIdentityChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onAssistantIdentityChanged((botId) => {
				const primary = botId === undefined || botId === PRIMARY_BOT_ID;
				if (botId === null || primary)
					invalidateRealtime(qc, client, {
						queryKey: identityKeys.assistant,
						refetchType: "all",
					});
				invalidateRealtime(qc, client, {
					queryKey:
						botId === null
							? ["bots", "bot"]
							: identityKeys.bot(botId ?? PRIMARY_BOT_ID),
				});
				invalidateRealtime(qc, client, { queryKey: identityKeys.characters });
			}),
		[client, qc],
	);
}

export function useRoleIdentities(
	enabled = true,
): UseQueryResult<RoleIdentityList> {
	return useQuery({
		queryKey: identityKeys.roles,
		queryFn: () => unwrap(api.GET("/api/v1/settings/role-identities")),
		staleTime: SETTINGS_STALE_MS,
		enabled,
	});
}

/** 把写入后的 role 换进列表（清除了头像的遗留项从列表里删掉；列表里没有的追加到末尾）。 */
export function mergeRoleIdentity(
	list: RoleIdentityList,
	saved: Schemas["RoleIdentity"],
): RoleIdentityList {
	const gone = !saved.inCycle && !saved.avatarIcon && !saved.avatarImage;
	const at = list.roles.findIndex((r) => r.role === saved.role);
	if (gone)
		return at < 0
			? list
			: { ...list, roles: list.roles.filter((_, i) => i !== at) };
	const roles =
		at < 0
			? [...list.roles, saved]
			: list.roles.map((r, i) => (i === at ? saved : r));
	return { ...list, roles };
}

/** `{}` = 清除；成功后把返回的 RoleIdentity 换进列表缓存（清除遗留项时从列表里删掉）。 */
export async function saveRoleAvatar(
	qc: QueryClient,
	role: string,
	avatar: AvatarIdentity,
): Promise<void> {
	const queryKey = identityKeys.roles;
	await qc.cancelQueries({ queryKey });
	const saved = await unwrap(
		api.PUT("/api/v1/settings/role-identities", {
			body: { role, ...avatarOf(avatar) },
		}),
	);
	await qc.cancelQueries({ queryKey });
	qc.setQueryData<RoleIdentityList>(queryKey, (old) =>
		old ? mergeRoleIdentity(old, saved) : old,
	);
}

export interface EffectiveIdentity {
	name?: string;
	avatar: AvatarIdentity;
}

/** 全局助手自己的身份（纯函数）：不回落到 Agent 身份；名字、头像留空时由显示处给「全局助手」与 sparkle 标记。 */
export function effectiveAssistant(
	assistant: Identity | undefined,
): EffectiveIdentity {
	const avatar = avatarOf(assistant);
	const name = assistant?.name?.trim();
	return name ? { name, avatar } : { avatar };
}

/** 全局助手（主 Bot）的生效身份（只看助手自己的设置；都没有则 `{avatar: {}}`）。 */
export function useAssistantIdentity(enabled = true): EffectiveIdentity {
	return useBotIdentity(PRIMARY_BOT_ID, enabled);
}

/** 某个 Bot 的生效身份（同 `effectiveAssistant`：名字、头像留空时由显示处给「全局助手」与 sparkle）。 */
export function useBotIdentity(
	botId: string,
	enabled = true,
): EffectiveIdentity {
	const raw = useBotIdentityRaw(botId, enabled).data;
	return useMemo(() => effectiveAssistant(raw), [raw]);
}

/** 子 agent 头像列表（内置 + `agents/*.md` + 遗留项）。 */
export function useAgentAvatars(
	enabled = true,
): UseQueryResult<AgentAvatarList> {
	return useQuery({
		queryKey: identityKeys.agents,
		queryFn: () => unwrap(api.GET("/api/v1/settings/agent-avatars")),
		staleTime: SETTINGS_STALE_MS,
		enabled,
	});
}

/** 把写入后的 agent 换进列表（清除了头像的遗留项从列表里删掉；列表里没有的追加到末尾）。 */
export function mergeAgentAvatar(
	list: AgentAvatarList,
	saved: Schemas["AgentAvatar"],
): AgentAvatarList {
	const gone =
		saved.source === "orphan" && !saved.avatarIcon && !saved.avatarImage;
	const at = list.agents.findIndex((a) => a.name === saved.name);
	if (gone)
		return at < 0
			? list
			: { ...list, agents: list.agents.filter((_, i) => i !== at) };
	const agents =
		at < 0
			? [...list.agents, saved]
			: list.agents.map((a, i) => (i === at ? saved : a));
	return { ...list, agents };
}

/** `{}` = 清除；成功后把返回的 AgentAvatar 换进列表缓存。 */
export async function saveAgentAvatar(
	qc: QueryClient,
	name: string,
	avatar: AvatarIdentity,
): Promise<void> {
	const queryKey = identityKeys.agents;
	await qc.cancelQueries({ queryKey });
	const saved = await unwrap(
		api.PUT("/api/v1/settings/agent-avatars", {
			body: { name, ...avatarOf(avatar) },
		}),
	);
	await qc.cancelQueries({ queryKey });
	qc.setQueryData<AgentAvatarList>(queryKey, (old) =>
		old ? mergeAgentAvatar(old, saved) : old,
	);
}

/** 一个 agent 的头像：自定义头像（`face`，未设置时省略）与未设置时显示的默认字形。 */
export interface AgentFace {
	face?: AvatarIdentity;
	glyph: string;
}

/** agent 的头像解析（纯函数）：自定义头像 → 内置默认字形 → 通用字形。名字区分大小写。 */
export function agentFace(
	list: AgentAvatarList | undefined,
	name: string,
): AgentFace {
	const glyph = agentDefaultGlyph(name);
	const own = avatarOf(list?.agents.find((a) => a.name === name));
	return own.avatarIcon || own.avatarImage ? { face: own, glyph } : { glyph };
}

/** 站内某个 agent 的头像（读 agent 头像列表；`enabled=false` 时只给默认字形，不发请求）。 */
export function useAgentFace(name: string, enabled = true): AgentFace {
	const list = useAgentAvatars(enabled).data;
	return useMemo(() => agentFace(list, name), [list, name]);
}

/** 新对话输入框的偏好（首屏默认对象）。 */
export function useComposerPrefs(
	enabled = true,
): UseQueryResult<ComposerPrefs> {
	return useQuery({
		queryKey: identityKeys.composer,
		queryFn: () => unwrap(api.GET("/api/v1/settings/composer")),
		staleTime: SETTINGS_STALE_MS,
		enabled,
	});
}

/** 整体替换；成功后写回缓存。 */
export async function saveComposerPrefs(
	qc: QueryClient,
	prefs: ComposerPrefs,
): Promise<void> {
	const queryKey = identityKeys.composer;
	await qc.cancelQueries({ queryKey });
	const saved = await unwrap(
		api.PUT("/api/v1/settings/composer", { body: prefs }),
	);
	await qc.cancelQueries({ queryKey });
	qc.setQueryData(queryKey, saved);
}
