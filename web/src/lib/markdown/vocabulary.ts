/**
 * 富块词汇（与 Core `packages/tui/src/text/markdown/directives.ts` 一致）：`:::name 标题` … `:::`、GitHub 告示
 * `> [!KIND] 标题`。名字与别名、种类以 Core 为准；Core 的系统提示要求主线程 agent 用这些块组织回答。
 */

export type DirectiveName =
	| "note"
	| "tip"
	| "important"
	| "warning"
	| "caution"
	| "insight"
	| "details"
	| "tabs"
	| "tab"
	| "columns"
	| "column"
	| "steps"
	| "stats"
	| "tree"
	| "cards"
	| "card";

export type DirectiveKind =
	| "callout"
	| "fold"
	| "tabs"
	| "tab"
	| "columns"
	| "column"
	| "steps"
	| "stats"
	| "tree"
	| "cards"
	| "card";

export const DIRECTIVE_KIND: Readonly<Record<DirectiveName, DirectiveKind>> = {
	note: "callout",
	tip: "callout",
	important: "callout",
	warning: "callout",
	caution: "callout",
	insight: "callout",
	details: "fold",
	tabs: "tabs",
	tab: "tab",
	columns: "columns",
	column: "column",
	steps: "steps",
	stats: "stats",
	tree: "tree",
	cards: "cards",
	card: "card",
};

/** 小写名字与别名 → 规范名。 */
const NAMES = new Map<string, DirectiveName>([
	...(Object.keys(DIRECTIVE_KIND) as DirectiveName[]).map(
		(name) => [name, name] as const,
	),
	["info", "note"],
	["hint", "tip"],
	["warn", "warning"],
	["danger", "caution"],
	["error", "caution"],
	["fold", "details"],
	["timeline", "steps"],
	["metrics", "stats"],
	["grid", "cards"],
]);

/** 名字或别名（ASCII 不分大小写）的规范名；不在词汇里时 undefined。 */
export function directiveName(word: string): DirectiveName | undefined {
	return NAMES.get(word.toLowerCase());
}

/** 组 → 成员。 */
export const GROUP_MEMBER: Partial<Record<DirectiveName, DirectiveName>> = {
	tabs: "tab",
	columns: "column",
	cards: "card",
};

/** 成员 → 组。 */
export const MEMBER_GROUP: Partial<Record<DirectiveName, DirectiveName>> = {
	tab: "tabs",
	column: "columns",
	card: "cards",
};

/**
 * 关闭行（`colons` 个冒号）关的是已打开块栈 `open`（冒号数，外层在前）里的哪一个：最内层冒号数相同的，
 * 没有就取最内层冒号更少的；都没有时 -1。
 */
export function closedIndex(open: readonly number[], colons: number): number {
	for (let i = open.length - 1; i >= 0; i--) if (open[i] === colons) return i;
	for (let i = open.length - 1; i >= 0; i--)
		if ((open[i] ?? 0) < colons) return i;
	return -1;
}

/** 开块行（任何名字）：冒号数、名字与其后的标题部分。 */
export const OPENER_RE =
	/^ {0,3}(:{3,})[ \t]*([A-Za-z][A-Za-z0-9-]*)(?![A-Za-z0-9-])(?=[ \t[]|$)(.*)$/;
/** 关块行。 */
export const CLOSER_RE = /^ {0,3}(:{3,})[ \t]*$/;
const FENCE_OPEN_RE = /^ {0,3}(?:(`{3,})[^`]*|(~{3,}).*)$/;
/** 缩进 3 格以内的行首字符。 */
const LEAD_RE = /^ {0,3}(\S)/;
const FENCE_CLOSE_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*$/;

export interface Fence {
	char: string;
	length: number;
}

/** 这一行打开的围栏代码；不是围栏开头时 undefined。 */
export function fenceOpener(line: string): Fence | undefined {
	const m = FENCE_OPEN_RE.exec(line);
	const marker = m?.[1] ?? m?.[2];
	return marker ? { char: marker[0] ?? "", length: marker.length } : undefined;
}

export function closesFence(line: string, fence: Fence): boolean {
	const m = FENCE_CLOSE_RE.exec(line);
	return !!m?.[1] && m[1][0] === fence.char && m[1].length >= fence.length;
}

/**
 * 块体里逐行推进的嵌套状态（Core `directiveExtent` 的规则）：围栏代码里的冒号行是代码；块体里的开块行（词汇外的名字也算，
 * 免得它的关块行被当成外层的）入栈；关块行按 `closedIndex` 关掉对应的层。`open[0]` 是块自己。
 */
export class BlockNesting {
	readonly open: number[];
	#fence: Fence | undefined;

	constructor(colons: number) {
		this.open = [colons];
	}

	/** `colons` 个冒号的关块行是否关掉这一块自己（围栏代码里的不算）。 */
	canClose(colons: number): boolean {
		return !this.#fence && closedIndex(this.open, colons) === 0;
	}

	/** `line` 是否这一块自己的关块行（不推进状态）。 */
	closes(line: string): boolean {
		const m = CLOSER_RE.exec(line);
		return !!m?.[1] && this.canClose(m[1].length);
	}

	/** 块体里的一行（不是自己的关块行）读完后推进状态。 */
	advance(line: string): void {
		if (this.#fence) {
			if (closesFence(line, this.#fence)) this.#fence = undefined;
			return;
		}
		const lead = LEAD_RE.exec(line)?.[1];
		if (lead === ":") {
			const closer = CLOSER_RE.exec(line);
			if (closer?.[1]) {
				const at = closedIndex(this.open, closer[1].length);
				if (at > 0) this.open.length = at;
				return;
			}
			const opener = OPENER_RE.exec(line);
			if (opener?.[1]) this.open.push(opener[1].length);
		} else if (lead === "`" || lead === "~") this.#fence = fenceOpener(line);
	}
}
