/**
 * 输入框占位表（设计见 paste-design 第 1、2 节）：textarea 不变，占位是「私有区字形 + 标签」直接作为文字出现在输入框里，
 * 每份草稿一张表记下每个占位的显示文本（`display`）与发送时展开成什么。本文件只有纯函数：
 * 识别（扫描字形、按表最长匹配）、整块删除、插入、发送展开。
 *
 * 展开形态（转录渲染按这些识别）：折叠粘贴 → 原文；包成块的粘贴 → `<ATT id="N">\n原文\n</ATT>`；密钥 → `@s:<id>`；
 * 图片 → `[Image #n]`；文件 → `[Attachment #n: 名字]`（编号在发送时按附件顺序算，见 `attachmentRefs`）；
 * 提及 → 候选的 `value`。密钥与提及展开后紧贴非空白字符时前后补空格（Core 的提及正则要求边界）；
 * 粘贴内容里的密钥占位一并展开。
 */
import { fileGlyph, GLYPH, isTokenGlyph } from "./composer-glyphs";
import type { TokenCategory, TokenKind } from "./token-style";

export type ComposerToken =
	| {
			kind: "paste";
			display: string;
			/** 草稿里的粘贴序号（显示的 `#n`，包成块时是 `<ATT id="n">`）。 */
			n: number;
			/** 原文（已把 `\r\n?` 换成 `\n`；其中的密钥已换成密钥占位）。 */
			text: string;
			/** 发送时包成 `<ATT id="n">` 块。 */
			wrapped: boolean;
	  }
	| {
			kind: "secret";
			display: string;
			/** 控制面的密钥 id：发送时展开成 `@s:<id>`。 */
			id: string;
			/** 仅本线程的密钥在草稿里的序号（显示的 `#n`）；命名密钥没有。 */
			n?: number;
	  }
	| {
			kind: "image" | "file";
			display: string;
			/** 附件条目的 key（`AttachmentItem.key`）。 */
			key: string;
			n: number;
	  }
	| {
			kind: "mention";
			display: string;
			/** 发送时展开成的文本（Core 候选的 `value`，如 `@src/app.ts`、`^provider/model`）。 */
			value: string;
			category: TokenCategory;
	  };

/** 占位表：随草稿保存（线程草稿在 `state/composer-drafts.ts`，首页草稿在首页组件里）。 */
export type TokenTable = readonly ComposerToken[];

export const EMPTY_TOKENS: TokenTable = [];

/** 提及调色板交给输入区的占位（图标字形 + 短标签 + 展开文本）。 */
export interface MentionTokenSpec {
	kind: "mention";
	glyph: string;
	label: string;
	value: string;
	category: TokenCategory;
}

/** 输入框里认出的一个占位。 */
export interface TokenSpan {
	start: number;
	end: number;
	token: ComposerToken;
}

/** 某类占位当前最大的序号 + 1（序号在一份草稿里只增不减，表在发送 / 清空时才回到空）。 */
export function nextTokenNumber(
	tokens: TokenTable,
	kinds: readonly TokenKind[],
): number {
	let max = 0;
	for (const t of tokens)
		if (kinds.includes(t.kind) && "n" in t && t.n !== undefined && t.n > max)
			max = t.n;
	return max + 1;
}

/** 同一个东西的占位（同一密钥、同一附件、同一提及值）：再插入时复用，不另起一项。 */
function sameTarget(a: ComposerToken, b: ComposerToken): boolean {
	if (a.kind !== b.kind) return false;
	switch (a.kind) {
		case "secret":
			return a.id === (b as typeof a).id;
		case "image":
		case "file":
			return a.key === (b as typeof a).key;
		case "mention":
			return a.value === (b as typeof a).value;
		case "paste":
			return false;
	}
}

/**
 * 把占位登记进表：同一目标已有占位时返回原来那一项；否则显示文本在表里撞了就加序号（` (2)`、` (3)`…）。
 * 返回新表与最终的占位。
 */
export function addToken(
	tokens: TokenTable,
	token: ComposerToken,
): { tokens: TokenTable; token: ComposerToken } {
	const same = tokens.find((t) => sameTarget(t, token));
	if (same) return { tokens, token: same };
	let display = token.display;
	for (let i = 2; tokens.some((t) => t.display === display); i++)
		display = `${token.display} (${i})`;
	const final = { ...token, display };
	return { tokens: [...tokens, final], token: final };
}

/** 认出文本里的占位：在每个占位字形处按表里以它开头的 `display` 取最长匹配。 */
export function findTokens(text: string, tokens: TokenTable): TokenSpan[] {
	if (tokens.length === 0) return [];
	const byGlyph = new Map<string, ComposerToken[]>();
	for (const t of tokens) {
		const cp = t.display.codePointAt(0);
		if (cp === undefined) continue;
		const g = String.fromCodePoint(cp);
		const list = byGlyph.get(g) ?? [];
		list.push(t);
		byGlyph.set(g, list);
	}
	for (const list of byGlyph.values())
		list.sort((a, b) => b.display.length - a.display.length);
	const out: TokenSpan[] = [];
	for (let i = 0; i < text.length; ) {
		const cp = text.codePointAt(i) as number;
		const ch = String.fromCodePoint(cp);
		const hit = isTokenGlyph(ch)
			? byGlyph.get(ch)?.find((t) => text.startsWith(t.display, i))
			: undefined;
		if (hit) {
			out.push({ start: i, end: i + hit.display.length, token: hit });
			i += hit.display.length;
		} else i += ch.length;
	}
	return out;
}

/**
 * 位置落在某个占位内部（不含两端）时吸附到它的边缘：`bias` 为 `start` / `end` 取对应一端，`nearest` 取近的一端
 * （一样近取末端）。不在占位内部时原样返回。在占位中间插入或切开文本会让占位认不出来，原文随之丢失。
 */
export function snapToTokenEdge(
	text: string,
	tokens: TokenTable,
	pos: number,
	bias: "start" | "end" | "nearest" = "nearest",
): number {
	const s = findTokens(text, tokens).find((x) => pos > x.start && pos < x.end);
	if (!s) return pos;
	if (bias === "start") return s.start;
	if (bias === "end") return s.end;
	return pos - s.start < s.end - pos ? s.start : s.end;
}

/**
 * 方向键跨过占位：向右（`dir` 1）时位置正好在某个占位开头，或向左（-1）时正好在末尾，返回跨过后的位置；
 * 位置在占位内部时按方向退到边缘。不挨着占位返回 null（交给默认行为一格一格走）。
 */
export function stepOverToken(
	text: string,
	tokens: TokenTable,
	pos: number,
	dir: 1 | -1,
): number | null {
	for (const s of findTokens(text, tokens)) {
		if (
			dir === 1 ? s.start <= pos && pos < s.end : s.start < pos && pos <= s.end
		)
			return dir === 1 ? s.end : s.start;
	}
	return null;
}

/**
 * 选区不切开占位：折叠的光标在占位内部时吸附到边缘（`bias` 同 `snapToTokenEdge`），选区的两端落在占位内部时
 * 各自扩到占位的外沿。返回调整后的 `[start, end]`；不需要调整时原样返回。
 */
export function snapSelectionToTokens(
	text: string,
	tokens: TokenTable,
	start: number,
	end: number,
	bias: "start" | "end" | "nearest" = "nearest",
): [number, number] {
	if (start === end) {
		const p = snapToTokenEdge(text, tokens, start, bias);
		return [p, p];
	}
	return [
		snapToTokenEdge(text, tokens, start, "start"),
		snapToTokenEdge(text, tokens, end, "end"),
	];
}

/**
 * 修补一次原生编辑切坏的占位（按词删除、整行删除、手机输入法的删除、在占位中间打的字）：比较编辑前后的正文，
 * 被替换的区间切到了占位时把整个占位算进去；纯插入落在占位中间时把插入的文字挪到占位后面。
 * 返回修补后的正文与光标；没有切坏占位时返回 null。
 */
export function repairTokenEdit(
	prev: string,
	next: string,
	tokens: TokenTable,
): { text: string; caret: number } | null {
	if (prev === next) return null;
	const spans = findTokens(prev, tokens);
	if (spans.length === 0) return null;
	let p = 0;
	const max = Math.min(prev.length, next.length);
	while (p < max && prev[p] === next[p]) p++;
	let s = 0;
	while (s < max - p && prev[prev.length - 1 - s] === next[next.length - 1 - s])
		s++;
	let a = p;
	let b = prev.length - s;
	const inserted = next.slice(p, next.length - s);
	if (a === b) {
		const hit = spans.find((x) => x.start < a && a < x.end);
		if (!hit) return null;
		return {
			text: prev.slice(0, hit.end) + inserted + prev.slice(hit.end),
			caret: hit.end + inserted.length,
		};
	}
	let changed = false;
	for (const x of spans) {
		const overlaps = x.start < b && x.end > a;
		const inside = x.start >= a && x.end <= b;
		if (overlaps && !inside) {
			a = Math.min(a, x.start);
			b = Math.max(b, x.end);
			changed = true;
		}
	}
	if (!changed) return null;
	return {
		text: prev.slice(0, a) + inserted + prev.slice(b),
		caret: a + inserted.length,
	};
}

/** 文本里出现的占位（去重）。 */
export function tokensInText(
	text: string,
	tokens: TokenTable,
): ComposerToken[] {
	return [...new Set(findTokens(text, tokens).map((s) => s.token))];
}

/**
 * Backspace / Delete（或带选区的删除）触到占位时整块删：返回删后的文本、光标与删掉的占位；没触到返回 null（交给默认行为）。
 * 光标在占位里或紧贴它（Backspace 在其后、Delete 在其前）算触到；选区与占位有重叠时把选区扩到整块。
 */
export function deleteTokenAt(
	text: string,
	tokens: TokenTable,
	selStart: number,
	selEnd: number,
	key: "Backspace" | "Delete",
): { text: string; caret: number; removed: ComposerToken[] } | null {
	const spans = findTokens(text, tokens);
	if (spans.length === 0) return null;
	let from = selStart;
	let to = selEnd;
	let hit: TokenSpan[];
	if (selStart === selEnd) {
		hit = spans.filter((s) =>
			key === "Backspace"
				? s.start < selStart && selStart <= s.end
				: s.start <= selStart && selStart < s.end,
		);
	} else {
		hit = spans.filter((s) => s.start < selEnd && s.end > selStart);
	}
	if (hit.length === 0) return null;
	for (const s of hit) {
		from = Math.min(from, s.start);
		to = Math.max(to, s.end);
	}
	return {
		text: text.slice(0, from) + text.slice(to),
		caret: from,
		removed: hit.map((s) => s.token),
	};
}

/**
 * 在 [start, end) 处插入一段占位显示文本（多个时以空格连接）：前面紧贴非空白字符时补一个空格，
 * 后面不是空白时补一个空格（末尾也补，接着打字不会粘上）。返回新文本与插入后的光标。
 */
export function spliceTokens(
	text: string,
	start: number,
	end: number,
	displays: readonly string[],
): { text: string; caret: number } {
	if (displays.length === 0) return { text, caret: end };
	const before = text.slice(0, start);
	const after = text.slice(end);
	const lead = before !== "" && !/\s$/.test(before) ? " " : "";
	const trail = /^\s/.test(after) ? "" : " ";
	const ins = `${lead}${displays.join(" ")}${trail}`;
	return { text: before + ins + after, caret: start + ins.length };
}

/** 去掉文本里指定占位的显示文本（连同其后一个空格），返回新文本。 */
export function stripTokens(
	text: string,
	tokens: TokenTable,
	drop: (t: ComposerToken) => boolean,
): string {
	const spans = findTokens(text, tokens).filter((s) => drop(s.token));
	if (spans.length === 0) return text;
	let out = "";
	let last = 0;
	for (const s of spans) {
		out += text.slice(last, s.start);
		last = text[s.end] === " " ? s.end + 1 : s.end;
	}
	return out + text.slice(last);
}

/** 只留文本里（以及其中粘贴的原文里）还用得着的占位：失败恢复、跨草稿合并时去掉不再出现的表项。 */
export function pruneTokens(text: string, tokens: TokenTable): TokenTable {
	const used = new Set(tokensInText(text, tokens));
	for (const t of [...used])
		if (t.kind === "paste")
			for (const inner of tokensInText(t.text, tokens)) used.add(inner);
	return tokens.filter((t) => used.has(t));
}

/** 各类占位的编号共用哪一组（同 `nextTokenNumber` 的 `kinds`）。 */
const NUMBER_GROUP: Record<TokenKind, readonly TokenKind[]> = {
	paste: ["paste"],
	secret: ["secret"],
	image: ["image", "file"],
	file: ["image", "file"],
	mention: ["mention"],
};

/** 把文本里的占位按 `rename` 换成新的显示文本（没在 `rename` 里的不动）。 */
function renameTokens(
	text: string,
	table: TokenTable,
	rename: ReadonlyMap<ComposerToken, ComposerToken>,
): string {
	let out = "";
	let last = 0;
	for (const s of findTokens(text, table)) {
		out +=
			text.slice(last, s.start) +
			(rename.get(s.token)?.display ?? text.slice(s.start, s.end));
		last = s.end;
	}
	return out + text.slice(last);
}

/**
 * 把另一份草稿（`extra` 表与它的正文）并进 `base` 表：同一目标（同一密钥、同一附件、同一提及值）用 `base` 里那一项；
 * 不同目标但显示文本撞了的（两份草稿各有一个 `#1`）重新编号，正文与粘贴原文里的占位跟着改写。
 * 返回合并后的表与改写后的 `extraText`。
 */
export function mergeTokenTables(
	base: TokenTable,
	extra: TokenTable,
	extraText: string,
): { tokens: TokenTable; text: string } {
	if (extra.length === 0) return { tokens: base, text: extraText };
	let merged = base;
	const rename = new Map<ComposerToken, ComposerToken>();
	// 粘贴放最后：它原文里的密钥占位先定下新的显示文本
	const order = [
		...extra.filter((t) => t.kind !== "paste"),
		...extra.filter((t) => t.kind === "paste"),
	];
	for (const t of order) {
		let next: ComposerToken =
			t.kind === "paste"
				? { ...t, text: renameTokens(t.text, extra, rename) }
				: t;
		const same = merged.find((x) => sameTarget(x, next));
		if (same) {
			rename.set(t, same);
			continue;
		}
		const num = "n" in next ? next.n : undefined;
		const group = NUMBER_GROUP[next.kind];
		if (
			num !== undefined &&
			merged.some((x) => group.includes(x.kind) && "n" in x && x.n === num)
		) {
			const n = nextTokenNumber(merged, group);
			const head = String.fromCodePoint(next.display.codePointAt(0) ?? 0);
			const old = `${head}${TOKEN_GAP}#${num}`;
			next = {
				...next,
				n,
				display: next.display.startsWith(old)
					? `${head}${TOKEN_GAP}#${n}${next.display.slice(old.length)}`
					: next.display,
			} as ComposerToken;
		}
		const r = addToken(merged, next);
		merged = r.tokens;
		rename.set(t, r.token);
	}
	return { tokens: merged, text: renameTokens(extraText, extra, rename) };
}

/**
 * 把文本里 `values` 的每一处出现都换成对应的显示文本：长的值先占位置，与已占区间重叠的出现跳过（短值是长值的一部分时不拆开长值）。
 */
export function replaceValues(
	text: string,
	values: ReadonlyMap<string, string>,
): string {
	const taken: [number, number, string][] = [];
	for (const value of [...values.keys()].sort((a, b) => b.length - a.length)) {
		if (value === "") continue;
		const display = values.get(value) as string;
		for (let i = text.indexOf(value); i >= 0; i = text.indexOf(value, i + 1)) {
			const end = i + value.length;
			if (taken.some(([s, e]) => i < e && end > s)) continue;
			taken.push([i, end, display]);
		}
	}
	let out = text;
	for (const [s, e, d] of taken.sort((a, b) => b[0] - a[0]))
		out = out.slice(0, s) + d + out.slice(e);
	return out;
}

/**
 * 发送展开：把每个占位换成它的展开文本。`attachment` 给出图片 / 文件占位的展开（按发送时的附件顺序编号；
 * 附件已不在或不随消息发送时返回空串）。
 */
export function expandTokens(
	text: string,
	tokens: TokenTable,
	attachment: (
		t: Extract<ComposerToken, { kind: "image" | "file" }>,
	) => string = () => "",
): string {
	const spans = findTokens(text, tokens);
	if (spans.length === 0) return text;
	let out = "";
	let last = 0;
	for (const { start, end, token } of spans) {
		out += text.slice(last, start);
		last = end;
		switch (token.kind) {
			case "paste": {
				// 粘贴原文里只会有密钥占位（不会再套粘贴）
				const body = expandTokens(
					token.text,
					tokens.filter((t) => t.kind !== "paste"),
					attachment,
				);
				out += token.wrapped ? `<ATT id="${token.n}">\n${body}\n</ATT>` : body;
				break;
			}
			case "image":
			case "file":
				out += attachment(token);
				break;
			case "secret":
			case "mention": {
				let s = token.kind === "secret" ? `@s:${token.id}` : token.value;
				if (out !== "" && !/\s$/.test(out)) s = ` ${s}`;
				const next = text[end];
				if (next !== undefined && !/\s/.test(next)) s = `${s} `;
				out += s;
				break;
			}
		}
	}
	return out + text.slice(last);
}

/** 折叠阈值（同 omp）：行数 > 10 或字符数 > 1000。 */
export const PASTE_MAX_LINES = 10;
export const PASTE_MAX_CHARS = 1000;

/** 粘贴文本规整：`\r\n` / `\r` → `\n`。 */
export function normalizePaste(text: string): string {
	return text.replace(/\r\n?/g, "\n");
}

export function lineCount(text: string): number {
	return text.split("\n").length;
}

/** 这段粘贴要折叠成占位。 */
export function collapsesPaste(text: string): boolean {
	return lineCount(text) > PASTE_MAX_LINES || text.length > PASTE_MAX_CHARS;
}

/** 字形与标签之间的细空格（U+2009）：药丸更透气；它是显示文本的一部分，识别与展开都按整段显示文本。 */
export const TOKEN_GAP = "\u2009";

/** 显示文本里字形之后的标签（去掉开头的字形与细空格）。 */
export function tokenLabel(display: string): string {
	const cp = display.codePointAt(0);
	const rest =
		cp === undefined ? display : display.slice(String.fromCodePoint(cp).length);
	return rest.startsWith(TOKEN_GAP) ? rest.slice(TOKEN_GAP.length) : rest;
}

/** 折叠粘贴的显示文本：`<粘贴图标> #n`（行数、预览在输入框上方的卡片里）。 */
export function pasteDisplay(n: number): string {
	return `${GLYPH.paste}${TOKEN_GAP}#${n}`;
}

/** 密钥的显示文本：一次性（仅本线程）的 `<钥匙> #n`，命名的 `<钥匙> #名字`。 */
export function secretDisplay(id: string, n?: number): string {
	return `${GLYPH.secret}${TOKEN_GAP}#${n ?? id}`;
}

/** 附件的显示文本：`<类型图标> #n`；图片用图片图标，文件按扩展名取图标（名字、大小在附件条上）。 */
export function attachmentDisplay(
	kind: "image" | "file",
	n: number,
	name: string,
): string {
	return `${kind === "image" ? GLYPH.image : fileGlyph(name)}${TOKEN_GAP}#${n}`;
}

/** 提及调色板给出的占位规格 → 表项。 */
export function mentionToken(spec: MentionTokenSpec): ComposerToken {
	return {
		kind: "mention",
		display: `${spec.glyph}${TOKEN_GAP}${spec.label.replace(/\s*\n\s*/g, " ")}`,
		value: spec.value,
		category: spec.category,
	};
}
