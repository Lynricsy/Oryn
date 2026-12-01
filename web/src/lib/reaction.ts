/**
 * 表情回应（与 omp `session/transcript/reaction.ts` 同一约定）：主 agent 的回复以一个 Emoji 开头时，
 * 这个 Emoji 是对上面那条用户消息的回应——从正文里拿掉，挂到用户气泡上。
 *
 * omp 的开头匹配用 `\p{RGI_Emoji}`（需要正则 `v` 标志，旧版 Safari 构造即抛错）；这里用 `u` 标志的等价写法：
 * 一个象形符号（可带 VS16 / 肤色），可经 ZWJ 连接多个，另含国旗（两个区域指示符）、键帽与 tag 序列。
 */

import { isRecord } from "../tool-render/util";

/** 仍值得等它长成完整 Emoji 的最长前缀（UTF-16 码元）。 */
const MAX_REACTION_UNITS = 32;

const PICTO = String.raw`\p{Extended_Pictographic}(?:\uFE0F|\p{Emoji_Modifier})?`;

/** 一个 Emoji 字素。 */
const HEAD_RE = new RegExp(
	String.raw`^(?:\p{Regional_Indicator}{2}|[#*0-9]\uFE0F?\u20E3|${PICTO}(?:\u200D${PICTO})*[\u{E0020}-\u{E007F}]*)`,
	"u",
);

/** 能把前面的 Emoji 延长成更长字素的字符：说明流式中还没收完。 */
const EXTENSION_RE =
	/^(?:[\p{Emoji_Modifier}\u{E0020}-\u{E007F}]|\uFE0F|\u200D|\u20E3)/u;

/** 流式中只可能长成 Emoji 的一段（加尾随空白）。 */
const PREFIX_RE =
	/^(?:[\p{Extended_Pictographic}\p{Emoji_Modifier}\p{Regional_Indicator}\u{E0020}-\u{E007F}]|\uFE0F|\u200D|\u20E3)*[ \t]*$/u;

/** Emoji 之后一并拿掉的空白：紧跟的一个换行，或一串空格 / 制表符。 */
const NEXT_WHITESPACE_RE = /^[ \t]*\r?\n|^[ \t]+/;

export interface ReactionSplit {
	/** 开头的回应 Emoji；没有时缺省。 */
	emoji?: string;
	/** 拿掉 Emoji 与其后空白的正文；没有回应时为原文。 */
	body: string;
	/** 正文还可能长成 Emoji（流式中先不显示）。 */
	pending: boolean;
}

/** 从助手正文开头拆出回应 Emoji（允许前导空白）。 */
export function splitReaction(text: string): ReactionSplit {
	const head = text.trimStart();
	if (head.length === 0) return { body: text, pending: true };
	const match = HEAD_RE.exec(head);
	if (match) {
		const rest = head.slice(match[0].length);
		if (head.length <= MAX_REACTION_UNITS && EXTENSION_RE.test(rest))
			return { body: text, pending: true };
		const ws = NEXT_WHITESPACE_RE.exec(rest);
		return {
			emoji: match[0],
			body: rest.slice(ws ? ws[0].length : 0),
			pending: false,
		};
	}
	return {
		body: text,
		pending: head.length <= MAX_REACTION_UNITS && PREFIX_RE.test(head),
	};
}

/** 助手消息的第一个正文块（回应只看它）。 */
export function openingText(content: unknown): string | undefined {
	if (!Array.isArray(content)) return undefined;
	for (const b of content) {
		if (isRecord(b) && b.type === "text")
			return typeof b.text === "string" ? b.text : "";
	}
	return undefined;
}
