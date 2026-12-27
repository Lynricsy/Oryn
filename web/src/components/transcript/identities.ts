/** 「这是谁」：站内线程里 agent 一侧的身份（role、默认 Agent、助手与 Bot），回合头与审批卡共用。 */
import type { TFunction } from "i18next";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import {
	useBotIdentity,
	useIdentity,
	useRoleIdentities,
} from "../../api/identity-queries";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { BUILTIN_ROLE_NAMES, type BuiltinRole } from "../../lib/model-roles";
import {
	type RoleFace,
	resolveTurnRole,
	siteRoleFaces,
	trailOf,
} from "../../lib/turn-role";
import { useIndex, useThread } from "../../state/stores";
import { messageOf } from "../../state/thread-reducer";
import { activeBranch } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import type { TurnIdentities } from "./context";

export const NO_FACES: readonly RoleFace[] = [];

/** `enabled` 为假时一个设置请求都不发。 */
export function useThreadIdentities(
	threadId: string,
	enabled = true,
): TurnIdentities {
	const { t } = useTranslation();
	const assistantKind =
		useIndex((s) => s.threads[threadId]?.kind) === "assistant";
	// 助手对话按所属 Bot 取身份（M44；没有 botId 的旧对话归主 Bot）
	const botId = useIndex((s) => {
		const t = s.threads[threadId];
		return t ? threadBotId(t) : PRIMARY_BOT_ID;
	});
	const roles = useRoleIdentities(enabled && !assistantKind).data?.roles;
	const assistant = useBotIdentity(botId, enabled && assistantKind);
	const agent = useIdentity("agent", enabled && !assistantKind).data;
	const assistantName = t("tabBar.assistant");
	return useMemo<TurnIdentities>(() => {
		if (assistantKind)
			return {
				faces: NO_FACES,
				fallback: {
					name: assistant.name || assistantName,
					avatar: assistant.avatar,
				},
				fallbackKind: "assistant",
			};
		return {
			faces: siteRoleFaces(roles),
			fallback: {
				name: agent?.name?.trim() || undefined,
				avatar: {
					avatarIcon: agent?.avatarIcon,
					avatarImage: agent?.avatarImage,
				},
			},
			fallbackKind: "agent",
		};
	}, [roles, assistantKind, assistant, assistantName, agent]);
}

/** 名字：role 的名字，否则回落身份的名字；都没有时为 undefined。 */
export function speakerName(
	face: RoleFace | undefined,
	identities: TurnIdentities,
	t: TFunction,
): string | undefined {
	if (!face) return identities.fallback?.name;
	return (
		face.name ||
		(Object.hasOwn(BUILTIN_ROLE_NAMES, face.role)
			? t(`roles.names.${face.role as BuiltinRole}`)
			: face.role)
	);
}

export interface Speaker {
	name?: string;
	face?: RoleFace;
	identities: TurnIdentities;
}

/** 发起这次工具调用的是谁，与它所在回合的回合头同一套判定。主对话里找不到这次调用（子 agent 的）时为 null。 */
export function useCallSpeaker(
	threadId: string,
	toolCallId: string | undefined,
): Speaker | null {
	const { t } = useTranslation();
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const start = useThread(threadId, (s) => s.startTrail);
	const message = useMemo(() => {
		if (!toolCallId) return null;
		for (let i = entries.length - 1; i >= 0; i--) {
			const entry = entries[i];
			const m = entry && messageOf(entry);
			if (
				Array.isArray(m?.content) &&
				m.content.some(
					(b) => isRecord(b) && b.type === "toolCall" && b.id === toolCallId,
				)
			)
				return m;
		}
		return null;
	}, [entries, toolCallId]);
	const identities = useThreadIdentities(threadId, message !== null);
	return useMemo(() => {
		if (!message) return null;
		const { provider, model } = message;
		const face = resolveTurnRole(
			typeof provider === "string" && typeof model === "string"
				? { provider, model }
				: undefined,
			trailOf(activeBranch(entries, leaf), start),
			identities.faces,
		);
		return { face, identities, name: speakerName(face, identities, t) };
	}, [message, entries, leaf, start, identities, t]);
}
