/**
 * 审批是谁想做：先看发起这次调用的回合用的 role，再看线程正在用的 role 或派线程时指定的 agent，都没有就是默认 Agent
 * （助手对话是那个 Bot）。那一回合换了模型、认不出 role 的，不再按线程的 role 算。子 agent 发起的调用在主对话里找不到，不冒名写成主对话的 role。
 */
import { useMemo } from "react";
import type { Schemas } from "../../api/client";
import { useIndex } from "../../state/stores";
import { agentOf, useThreadFace } from "../rail/thread-face";
import { useCallSpeaker, useThreadIdentities } from "../transcript/identities";

export interface Asker {
	/** 没有名字时标题写「agent」 */
	name: string | undefined;
	identity: Schemas["AvatarIdentity"] | undefined;
	glyph: string | undefined;
	of: "role" | "agent" | "assistant";
}

/** `toolCallId`：对话里那次调用；对话以外拿不到时不给，只按线程算。不知道是谁时为 null。 */
export function useAsker(threadId: string, toolCallId?: string): Asker | null {
	const speaker = useCallSpeaker(threadId, toolCallId);
	const thread = useIndex((s) => s.threads[threadId]);
	const work = thread?.kind === "assistant" ? undefined : thread;
	const doing = useThreadFace(work);
	const { fallback, fallbackKind } = useThreadIdentities(threadId);
	return useMemo(() => {
		if (toolCallId && !speaker) return null;
		// 「默认」不是名字：默认 role 没起名时写默认 Agent 的
		const named = (role: string | undefined, own?: string) =>
			role !== "default" || !!own;
		const self = fallback?.name;
		if (speaker?.face)
			return {
				name: named(speaker.face.role, speaker.face.name) ? speaker.name : self,
				identity: speaker.face,
				glyph: speaker.face.glyph,
				of: "role",
			};
		const agent = agentOf(work);
		if (work && (agent || (!speaker && work.modelRole)))
			return agent || named(work.modelRole, doing.custom)
				? doing
				: { ...doing, name: self };
		if (!thread) return null;
		return {
			name: self,
			identity: fallback?.avatar,
			glyph: undefined,
			of: fallbackKind === "assistant" ? "assistant" : "agent",
		};
	}, [toolCallId, speaker, thread, work, doing, fallback, fallbackKind]);
}
