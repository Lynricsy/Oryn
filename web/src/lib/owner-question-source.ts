/** 从对话记录里找回一张 Space 提问卡当时的全部选项：回答消息只带问题与选中的几项，其余在当初的 `ask_owner` 调用里。 */
import type { Entry } from "../api/client";
import { xdevCardOf } from "../tool-render/tools/xdev";
import { isRecord, resultTextOf, str } from "../tool-render/util";

export interface AskedOption {
	label: string;
	description?: string;
}

/** 找不到（记录没加载到、已被清空）时返回 null。 */
export function askedOptions(
	entries: readonly Entry[],
	questionId: string,
): AskedOption[] | null {
	let callId: string | undefined;
	for (let i = entries.length - 1; i >= 0; i--) {
		const payload = entries[i]?.payload;
		const message = isRecord(payload) ? payload.message : undefined;
		if (!isRecord(message) || !Array.isArray(message.content)) continue;
		if (callId === undefined) {
			if (
				message.role === "toolResult" &&
				resultTextOf({ content: message.content }).includes(questionId)
			)
				callId = str(message.toolCallId) ?? undefined;
			continue;
		}
		const call = message.content.find((b) => isRecord(b) && b.id === callId);
		if (!isRecord(call)) continue;
		const outer = isRecord(call.arguments) ? call.arguments : {};
		const card = xdevCardOf({ name: str(call.name) ?? "", args: outer });
		// 撤回、列出提问卡的结果里也带这个 id：不是 ask_owner 就接着往前找
		if ((card?.tool ?? call.name) !== "ask_owner") {
			callId = undefined;
			continue;
		}
		const args = card?.args ?? outer;
		if (!isRecord(args) || !Array.isArray(args.options)) return null;
		return args.options.flatMap((o) => {
			const label = isRecord(o) ? str(o.label)?.trim() : undefined;
			const description = isRecord(o) ? str(o.description)?.trim() : undefined;
			return label ? [{ label, ...(description ? { description } : {}) }] : [];
		});
	}
	return null;
}
