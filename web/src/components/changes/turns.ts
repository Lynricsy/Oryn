/**
 * 转录里的各轮（含已离开当前对话的）：撤回按轮次来，要知道哪几轮还在当前分支上、每一轮是哪句话开头、
 * 编辑工具在这一轮里记录过哪些文件。回合 id 的规则与 orb 里拍快照的扩展一致（见 `turn-snapshot.ts`）。
 */

import type { Entry } from "../../api/client";
import i18n from "../../i18n";
import { parseAttachmentBlock } from "../../lib/attachments";
import { isSkillPromptCustomMessage } from "../../lib/custom-messages";
import { parseDraftEditsBlock } from "../../lib/draft-edits";
import { parseAutoMessage } from "../../lib/oryn-message";
import { shipText } from "../../lib/turn-ship";
import type { JsonRecord } from "../../state/message-builder";
import { activeBranch, groupMainFiles } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { oneLine, plainTextOfContent } from "../thread/rewind-model";

export interface Turn {
	/** 首条用户消息的 entryId（快照的回合 id） */
	id: string;
	label: string;
	at: number;
	/** 在当前对话分支上 */
	current: boolean;
	/** 之前那一轮；会话开头为 undefined */
	parent?: string;
	/** 这一轮的助手消息与工具结果，供算出编辑记录 */
	messages: JsonRecord[];
	toolResults: Map<string, JsonRecord>;
}

function messageOf(e: Entry): JsonRecord | undefined {
	const m = e.type === "message" ? e.payload.message : undefined;
	return isRecord(m) ? m : undefined;
}

function labelOf(m: JsonRecord): string {
	const raw = plainTextOfContent(m.content);
	const { text } = parseDraftEditsBlock(parseAttachmentBlock(raw).text);
	return oneLine(
		parseAutoMessage(m, text)?.body ?? shipText(text, i18n.t) ?? text,
		60,
	);
}

/** 已加载的全部轮次，旧到新。 */
export function turnsOf(
	entries: readonly Entry[],
	leafEntryId: string | undefined,
): Turn[] {
	const active = new Set(
		activeBranch(entries, leafEntryId)
			.flat()
			.map((e) => e.entryId),
	);
	const turns = new Map<string, Turn>();
	for (const list of groupMainFiles(entries).values()) {
		// 条目 → 它所在的一轮，与这一轮是不是还停在开头的用户消息上（后面紧跟的用户消息仍属于它）
		const at = new Map<string, { turn?: Turn; opening: boolean }>();
		for (const e of list) {
			const prev = (e.parentId && at.get(e.parentId)) || { opening: false };
			let here = prev;
			const m = messageOf(e);
			if (e.type === "custom_message" && isSkillPromptCustomMessage(e.payload))
				here = { opening: false };
			else if (m?.role === "user") {
				if (!prev.opening) {
					const turn: Turn = {
						id: e.entryId,
						label: labelOf(m),
						at: e.ts ?? 0,
						current: active.has(e.entryId),
						parent: prev.turn?.id,
						messages: [],
						toolResults: new Map(),
					};
					turns.set(turn.id, turn);
					here = { turn, opening: true };
				}
			} else if (m?.role === "assistant" || m?.role === "toolResult") {
				here = { turn: prev.turn, opening: false };
				if (m.role === "assistant") prev.turn?.messages.push(m);
				else if (typeof m.toolCallId === "string")
					prev.turn?.toolResults.set(m.toolCallId, m);
			}
			at.set(e.entryId, here);
		}
	}
	return [...turns.values()].sort((a, b) => a.at - b.at);
}

/** 离开当前对话的轮次，按「一起离开的」分组（前一轮也离开了的归到同一组），新的在前。 */
export function leftBehind(turns: readonly Turn[]): Turn[][] {
	const groups = new Map<string, Turn[]>();
	const root = new Map<string, string>();
	for (const t of turns) {
		if (t.current) continue;
		const r = (t.parent && root.get(t.parent)) || t.id;
		root.set(t.id, r);
		const g = groups.get(r);
		if (g) g.push(t);
		else groups.set(r, [t]);
	}
	return [...groups.values()].reverse();
}
