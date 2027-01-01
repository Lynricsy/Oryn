/**
 * 房间页（M46）的纯函数：时间线的作者分组、`@` 补全的令牌、草稿点到了谁、白板待办、消息里的链接、新建房间的自动名、确认卡状态。
 */

import type { RoomMessage } from "../../api/room-queries";
import { FILE_ID_RE } from "../../lib/attachments";
import { classifyTarget } from "../../lib/embed-target";
import { type SoloMedia, soloMediaOf } from "../../lib/solo-media";
import type { BubbleRun } from "../transcript/bubble-rows";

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

/** 还在等主人批准的卡，等得最久的在前。 */
export function pendingCards(messages: readonly RoomMessage[]): RoomMessage[] {
	return messages.filter((m) => m.card?.state === "pending" && m.botId);
}

/** 一行的作者键：主人、某个 Bot、系统行各算一个作者（同作者连续的帖省略头像）。 */
function authorKey(m: RoomMessage): string {
	return m.authorKind === "bot" ? `bot:${m.botId ?? ""}` : m.authorKind;
}

/** 时间线的一行。 */
export interface TimelineRow {
	msg: RoomMessage;
	/** 换了作者：画头像与名字 */
	head: boolean;
	/** 与上一行的间距（同 Bot 主线的气泡）：同作者的气泡紧挨着，卡片与单个媒体隔开一点，换作者再远些 */
	gap: 0 | 3 | 10 | 18;
	/** 气泡在同作者连发里的位置，串内相接的角收小；卡片与单个媒体自成一块，系统行没有 */
	run: BubbleRun | undefined;
	/** 正文只有一个媒体或文件：不套气泡 */
	media: SoloMedia | null;
}

export function timelineRows(messages: readonly RoomMessage[]): TimelineRow[] {
	const rows = messages.map((msg) => {
		const media =
			msg.authorKind === "bot" && msg.kind === "text"
				? soloMediaOf(msg.text)
				: null;
		return {
			msg,
			media,
			key: authorKey(msg),
			bubble: msg.authorKind !== "system" && msg.kind === "text" && !media,
		};
	});
	return rows.map(({ msg, media, key, bubble }, i) => {
		const prev = rows[i - 1];
		const next = rows[i + 1];
		const head = prev?.key !== key;
		const up = !head && bubble && prev?.bubble === true;
		const down = bubble && next?.key === key && next.bubble;
		return {
			msg,
			media,
			head,
			gap: !prev ? 0 : head ? 18 : up ? 3 : 10,
			run:
				msg.authorKind === "system"
					? undefined
					: up
						? down
							? "middle"
							: "last"
						: down
							? "first"
							: "single",
		};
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

/** 围栏代码块与行内代码：里面的 `@`、链接和待办都不算（同服务端 `maskCode`）。没闭合的一串反引号整串取下（第 3 组），照原样留着。 */
const CODE_RE =
	/(?:^|\n)[ \t]*(`{3,}|~{3,})[^\n]*(?:\n[\s\S]*?(?:\n[ \t]*\1[^\n]*|$)|$)|(`+)(?!`)(?:(?!\n[ \t]*\n)[^`]|(?!\2(?!`))`+(?!`))*?\2(?!`)|(`+)/g;

const maskCode = (text: string) =>
	text.replace(CODE_RE, (m, _fence, _inline, open?: string) =>
		open ? m : m.startsWith("\n") ? "\n " : " ",
	);

const EVERYONE_WORDS = ["所有人", "everyone", "all"];
/** 名字里太常见、不当别名的词。 */
const GENERIC_WORDS = new Set([
	"bot",
	"the",
	"agent",
	"assistant",
	"helper",
	"ai",
	"助手",
	"机器人",
]);
const CJK_RE =
	/[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;
const isWord = (c: string | undefined) =>
	c !== undefined && /[\p{L}\p{Nd}_]/u.test(c) && !CJK_RE.test(c);
/** `@` 紧跟在这些字符后面时说明在路径、邮箱或标识符里。 */
const PATH_CHARS = "/\\@.:~#=&%-";

/** `@` 能指向的别名（小写）→ 成员：全名、去空格全名，以及只属于一个成员的词。 */
function mentionAliases(
	members: readonly { botId: string; name: string }[],
): Map<string, string> {
	const full = new Map<string, Set<string>>();
	const words = new Map<string, Set<string>>();
	const add = (m: Map<string, Set<string>>, alias: string, id: string) =>
		m.set(alias, (m.get(alias) ?? new Set()).add(id));
	for (const { botId, name: raw } of members) {
		const name = raw.toLowerCase().trim().replace(/\s+/g, " ");
		if (!name) continue;
		add(full, name, botId);
		add(full, name.replaceAll(" ", ""), botId);
		for (const w of name.split(/[\s\p{P}\p{S}]+/u))
			if ([...w].length >= 2 && !GENERIC_WORDS.has(w)) add(words, w, botId);
	}
	const out = new Map<string, string>();
	// 全名优先于别人的词；几个成员共有的不指向任何人
	for (const source of [words, full])
		for (const [alias, ids] of source) {
			const [only] = ids;
			if (ids.size === 1 && only !== undefined) out.set(alias, only);
			else out.delete(alias);
		}
	return out;
}

/**
 * 主人这样写会点到哪些成员：规则同服务端 `rooms.Parse`（`@所有人`、`@别名` 取最长、英文别名后须是词边界、代码里的不算）。
 * `members` 是在场的成员；没点到任何人时是空集（由服务端挑谁来回）。
 */
export function mentionedBots(
	raw: string,
	members: readonly { botId: string; name: string }[],
): Set<string> {
	const named = new Set<string>();
	if (!raw.includes("@")) return named;
	const text = maskCode(raw);
	const lower = text.toLowerCase().replace(/\s/g, " ");
	const aliases = mentionAliases(members);
	for (let i = lower.indexOf("@"); i >= 0; i = lower.indexOf("@", i + 1)) {
		const prev = lower[i - 1];
		if (prev !== undefined && (isWord(prev) || PATH_CHARS.includes(prev)))
			continue;
		let best = "";
		for (const a of [...EVERYONE_WORDS, ...aliases.keys()])
			if (
				a.length > best.length &&
				lower.startsWith(a, i + 1) &&
				!(isWord(a.at(-1)) && isWord(lower[i + 1 + a.length]))
			)
				best = a;
		if (EVERYONE_WORDS.includes(best))
			return new Set(members.map((m) => m.botId));
		const id = aliases.get(best);
		if (id) named.add(id);
		i += best.length;
	}
	return named;
}

/** 白板里还没勾掉的待办，按出现的顺序。 */
export function openTodos(board: string): string[] {
	return [
		...maskCode(board).matchAll(
			/^[ \t]*(?:[-*+]|\d+[.)])[ \t]+\[ \][ \t]+(.+)$/gm,
		),
	].flatMap((m) => m[1]?.trim() || []);
}

/** 房间里提到的一个线程、PR 或文件库文件。 */
export type RoomLink =
	| { kind: "thread"; key: string; id: string }
	| {
			kind: "pr";
			key: string;
			url: string;
			repo: string;
			n: number;
			label: string;
	  }
	| { kind: "file"; key: string; target: string; name: string };

const LINK_RE =
	/\[([^\]\n]*)\]\([ \t]*(?:<([^>\n]+)>|([^\s()]+(?:\([^\s()]*\)[^\s()]*)*))(?:[ \t]+"[^"\n]*")?[ \t]*\)/g;
const BARE_RE =
	/https:\/\/github\.com\/[\w.-]+\/[\w.-]+\/pull\/\d+|oryn:\/\/thread\/T-[0-9A-Za-z][0-9A-Za-z-]*/g;
const PR_RE =
	/^https:\/\/github\.com\/([\w.-]+\/[\w.-]+)\/pull\/(\d+)(?=$|[/?#])/;

function linkOf(target: string, label: string): RoomLink | null {
	const pr = PR_RE.exec(target);
	if (pr) {
		const [url, repo = "", n] = pr;
		const text = /^https?:/.test(label) ? "" : label;
		return { kind: "pr", key: url, url, repo, n: Number(n), label: text };
	}
	const at = classifyTarget(target);
	if (at.kind === "oryn")
		return at.ref?.kind === "thread" && at.ref.id !== "self"
			? { kind: "thread", key: target, id: at.ref.id }
			: null;
	if (at.kind !== "local") return null;
	const file = FILE_ID_RE.exec(target)?.[1];
	return file ? { kind: "file", key: file, target, name: at.name } : null;
}

/** 消息里写出的线程、PR 和文件库文件，最近提到的在前，同一个只留一条。只认写明的地址，不从文字猜。 */
export function roomLinks(messages: readonly RoomMessage[]): RoomLink[] {
	const found = new Map<string, RoomLink>();
	for (const msg of messages.toReversed()) {
		if (msg.kind !== "text" || !/:\/\/|\/afl_/.test(msg.text)) continue;
		const text = maskCode(msg.text);
		const rest = text.replace(LINK_RE, (_, label: string, angled, plain) => {
			const link = linkOf(angled ?? plain ?? "", label.trim());
			if (link && !found.has(link.key)) found.set(link.key, link);
			return " ";
		});
		for (const [url] of rest.matchAll(BARE_RE)) {
			const link = linkOf(url, "");
			if (link && !found.has(link.key)) found.set(link.key, link);
		}
	}
	return [...found.values()];
}
