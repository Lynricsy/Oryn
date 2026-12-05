/**
 * 房间页（M46）的纯函数：时间线的作者分组、`@` 补全的令牌、新建房间的自动名、确认卡状态。
 */
import type { RoomMessage } from "../../api/room-queries";

/** 卡片帖的状态（同确认卡）；不认识的值按中性显示原文。 */
export const CARD_STATES = [
	"pending",
	"approved",
	"rejected",
	"expired",
	"failed",
] as const;
export type CardState = (typeof CARD_STATES)[number];

export function isCardState(s: string): s is CardState {
	return (CARD_STATES as readonly string[]).includes(s);
}

/** 一行的作者键：主人、某个 Bot、系统行各算一个作者（同作者连续的帖省略头像）。 */
function authorKey(m: RoomMessage): string {
	return m.authorKind === "bot" ? `bot:${m.botId ?? ""}` : m.authorKind;
}

/** 时间线的一行：`head` = 作者切换（画头像与名字），`gap` = 与上一行的间距（同作者 6px，换作者 12px）。 */
export interface TimelineRow {
	msg: RoomMessage;
	head: boolean;
	gap: 0 | 6 | 12;
}

export function timelineRows(messages: readonly RoomMessage[]): TimelineRow[] {
	let prev: string | undefined;
	return messages.map((msg, i) => {
		const key = authorKey(msg);
		const head = key !== prev;
		prev = key;
		return { msg, head, gap: i === 0 ? 0 : head ? 12 : 6 };
	});
}

/** 受众里的名字：去掉空白的全名（服务端的「去空格全名」别名，名字含空格时也能整词点名）。 */
export function mentionName(name: string): string {
	return name.replace(/\s+/g, "");
}

/**
 * 光标前的 `@查询` 片段：`@` 须在行首、空白、开括号 / 引号之后，或紧跟非 ASCII 字符（中文里不用先敲空格）；
 * `a@b`（邮箱）不算。没有则返回 null。
 */
const MENTION_RE = /(?:^|[^\x21-\x7e]|["'`(<=])@([^\s@]{0,40})$/;

export function mentionToken(
	text: string,
	caret: number,
): { start: number; query: string } | null {
	const m = MENTION_RE.exec(text.slice(0, caret));
	if (!m) return null;
	const query = m[1] ?? "";
	return { start: caret - query.length - 1, query };
}

/** 新建房间的自动名：按所选顺序把成员名连起来，截到 72 个字符（服务端上限）。 */
export function autoRoomName(names: readonly string[], sep: string): string {
	const full = names.join(sep);
	const chars = [...full];
	return chars.length <= 72 ? full : `${chars.slice(0, 71).join("")}…`;
}

/** 引文的一行摘要：压掉换行与多余空白，截到 `max` 个字符。 */
export function snippet(text: string, max = 80): string {
	const flat = text.replace(/\s+/g, " ").trim();
	const chars = [...flat];
	return chars.length <= max ? flat : `${chars.slice(0, max).join("")}…`;
}
