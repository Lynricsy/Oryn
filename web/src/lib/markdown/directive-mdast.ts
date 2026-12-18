/**
 * 富块的 mdast 层：把 micromark 构造（`directive-syntax.ts`）的事件编成 `orynDirective` 节点，并在解析末尾（fromMarkdown 的 transform，
 * 因此只调 `parse()` 的分块器与 Word 导出也能看到）做与 Core lexer 相同的结构整理：
 * - GitHub 告示 `> [!NOTE] 标题`（名字是告示类）→ 同名告示块；
 * - 跨行的 HTML `<details><summary>…</summary>` … `</details>` → `details` 折叠块；
 * - 组外相邻的 `tab` / `column` / `card` → 隐式组（前一个闭合才接下一个）；组体里第一个成员之前的块并入第一个成员，成员之后的块并入该成员；
 * - `steps` / `stats` / `tree` 体内直接的列表：步骤状态与编号、数字卡片的数值 / 变化 / 说明、树的目录节点。
 *
 * 渲染信息写在 `data.hName` / `data.hProperties`（`data-*` 属性，清洗白名单见 Markdown.tsx）。块的标题是第一个子节点：
 * 一个 `data-dir-title` 的段落（渲染成 div）。
 */
import type {
	Blockquote,
	Data,
	Html,
	List,
	ListItem,
	Paragraph,
	Parent,
	PhrasingContent,
	RootContent,
	Text,
} from "mdast";
import type {
	CompileContext,
	Extension as FromMarkdownExtension,
	Token,
} from "mdast-util-from-markdown";
import { toString as mdText } from "mdast-util-to-string";
import type { Node } from "unist";
import {
	DIRECTIVE_KIND,
	type DirectiveName,
	directiveName,
	GROUP_MEMBER,
	MEMBER_GROUP,
} from "./vocabulary";

export interface OrynDirective extends Parent {
	type: "orynDirective";
	name: DirectiveName;
	/** 有关块行（`:::`、`</details>`）结束它；流式中途或漏写的块为 false */
	closed: boolean;
	/** 由相邻成员结成的隐式组（`tabs` / `columns` / `cards`） */
	implicit?: true;
	children: RootContent[];
}

/** 数字卡片里的一段（数值、变化前后、箭头、百分比、说明）。 */
export interface OrynStat extends Node {
	type: "orynStat";
	children: PhrasingContent[];
	data?: Data;
}

declare module "mdast" {
	interface RootContentMap {
		orynDirective: OrynDirective;
		orynStat: OrynStat;
	}
	interface BlockContentMap {
		orynDirective: OrynDirective;
	}
	interface PhrasingContentMap {
		orynStat: OrynStat;
	}
}

/** 块的标题段落（`data-dir-title`）。 */
export function isTitle(node: RootContent | undefined): node is Paragraph {
	return (
		node?.type === "paragraph" &&
		node.data?.hProperties?.dataDirTitle !== undefined
	);
}

/** 标题的行内节点（没写标题时 null）与块体。 */
export function splitTitle(node: OrynDirective): {
	title: PhrasingContent[] | null;
	body: RootContent[];
} {
	const [first, ...rest] = node.children;
	return isTitle(first)
		? { title: first.children, body: rest }
		: { title: null, body: node.children };
}

function titleParagraph(children: PhrasingContent[]): Paragraph {
	return {
		type: "paragraph",
		children,
		data: { hName: "div", hProperties: { dataDirTitle: "" } },
	};
}

export function directiveFromMarkdown(): FromMarkdownExtension {
	return {
		enter: {
			orynDirective(this: CompileContext, token: Token) {
				const node: OrynDirective = {
					type: "orynDirective",
					name: "note",
					closed: false,
					children: [],
				};
				this.enter(node, token);
			},
			orynDirectiveTitle(this: CompileContext, token: Token) {
				this.enter(titleParagraph([]), token);
			},
		},
		exit: {
			orynDirective(this: CompileContext, token: Token) {
				this.exit(token);
			},
			orynDirectiveName(this: CompileContext, token: Token) {
				const node = this.stack[this.stack.length - 1] as OrynDirective;
				node.name = directiveName(this.sliceSerialize(token)) ?? "note";
			},
			orynDirectiveTitle(this: CompileContext, token: Token) {
				const node = this.stack[this.stack.length - 1] as Paragraph;
				this.exit(token);
				trimTitle(node.children);
			},
			orynDirectiveClose(this: CompileContext) {
				const node = this.stack[this.stack.length - 1] as OrynDirective;
				node.closed = true;
			},
		},
		transforms: [(tree) => void normalize(tree, undefined)],
	};
}

/** 标题去掉尾随空白；整个包在 `[…]` 里时去掉方括号（`:::hint[用这个]`）。 */
function trimTitle(children: PhrasingContent[]): void {
	const last = children[children.length - 1];
	if (last?.type === "text") last.value = last.value.trimEnd();
	const first = children[0];
	const end = children[children.length - 1];
	if (
		first?.type === "text" &&
		end?.type === "text" &&
		first.value.startsWith("[") &&
		end.value.endsWith("]")
	) {
		first.value = first.value.slice(1);
		end.value = end.value.slice(0, -1);
		if (first.value === "" && first !== end) children.shift();
	}
}

const ALERT_RE = /^\[!([A-Za-z][A-Za-z0-9-]*)\]/;

/** `> [!KIND] 标题` 的引用块 → 告示块；不是告示（名字不在词汇里或不是告示类）时 null。 */
function alertOf(quote: Blockquote): OrynDirective | null {
	const [first, ...rest] = quote.children;
	if (first?.type !== "paragraph") return null;
	const lead = first.children[0];
	if (lead?.type !== "text") return null;
	const m = ALERT_RE.exec(lead.value);
	const name = m?.[1] ? directiveName(m[1]) : undefined;
	if (!m || !name || DIRECTIVE_KIND[name] !== "callout") return null;
	const phrasing: PhrasingContent[] = [
		{ ...lead, value: lead.value.slice(m[0].length) },
		...first.children.slice(1),
	];
	// 第一行（到第一个换行）是标题，其余是正文的第一段
	const title: PhrasingContent[] = [];
	let i = 0;
	for (; i < phrasing.length; i++) {
		const n = phrasing[i] as PhrasingContent;
		if (n.type === "break") {
			i++;
			break;
		}
		if (n.type === "text" && n.value.includes("\n")) {
			const at = n.value.indexOf("\n");
			title.push({ type: "text", value: n.value.slice(0, at) });
			phrasing[i] = { type: "text", value: n.value.slice(at + 1) };
			break;
		}
		title.push(n);
	}
	const tail = phrasing.slice(i);
	const head = title[0];
	if (head?.type === "text") head.value = head.value.trimStart();
	trimTitle(title);
	const children: RootContent[] = [];
	if (title.some((n) => n.type !== "text" || n.value !== ""))
		children.push(titleParagraph(title));
	if (tail.some((n) => n.type !== "text" || n.value.trim() !== ""))
		children.push({ type: "paragraph", children: tail });
	children.push(...rest);
	return {
		type: "orynDirective",
		name,
		closed: false,
		children,
		position: quote.position,
	};
}

const DETAILS_OPEN_RE =
	/^<details(?:\s[^>]*)?>\s*(?:<summary(?:\s[^>]*)?>([\s\S]*?)<\/summary>)?\s*$/i;
const DETAILS_CLOSE_RE = /^<\/details>\s*$/i;

/** 跨行的 HTML `<details>`：开标签（可带 summary）与关标签各占一个 html 节点，中间是 Markdown。 */
function foldDetails(children: RootContent[]): RootContent[] {
	if (!children.some((c) => c.type === "html" && DETAILS_OPEN_RE.test(c.value)))
		return children;
	const out: RootContent[] = [];
	for (let i = 0; i < children.length; i++) {
		const c = children[i] as RootContent;
		const open = c.type === "html" ? DETAILS_OPEN_RE.exec(c.value) : null;
		if (!open) {
			out.push(c);
			continue;
		}
		let depth = 1;
		let end = i + 1;
		for (; end < children.length; end++) {
			const n = children[end] as RootContent;
			if (n.type !== "html") continue;
			if (DETAILS_OPEN_RE.test(n.value)) depth++;
			else if (DETAILS_CLOSE_RE.test(n.value) && --depth === 0) break;
		}
		const closed = end < children.length;
		const summary = open[1]?.trim();
		const body = children.slice(i + 1, end);
		const last = closed ? (children[end] as Html) : children[end - 1];
		out.push({
			type: "orynDirective",
			name: "details",
			closed,
			children: [
				...(summary
					? [titleParagraph([{ type: "text", value: summary }])]
					: []),
				...foldDetails(body),
			],
			position:
				c.position && last?.position
					? { start: c.position.start, end: last.position.end }
					: c.position,
		});
		i = end;
	}
	return out;
}

/**
 * 整理一层子节点并递归。`member`：这一层是某个组的组体时，组自己的成员名（不再结成隐式组）。
 */
function normalize(parent: Parent, member: DirectiveName | undefined): void {
	let children = foldDetails(parent.children as RootContent[]);
	children = children.map((c) =>
		c.type === "blockquote" ? (alertOf(c) ?? c) : c,
	);
	for (const c of children) {
		if (c.type === "orynDirective") normalize(c, GROUP_MEMBER[c.name]);
		else if ("children" in c) normalize(c, undefined);
	}
	const grouped = groupMembers(children, member);
	for (const c of grouped) if (c.type === "orynDirective") finish(c);
	parent.children = grouped;
}

/** 组外的成员块与其后（只隔空行的）已闭合同名成员结成隐式组。 */
function groupMembers(
	children: RootContent[],
	member: DirectiveName | undefined,
): RootContent[] {
	if (
		!children.some(
			(c) =>
				c.type === "orynDirective" && MEMBER_GROUP[c.name] && c.name !== member,
		)
	)
		return children;
	const out: RootContent[] = [];
	for (let i = 0; i < children.length; i++) {
		const c = children[i] as RootContent;
		const group =
			c.type === "orynDirective" && c.name !== member
				? MEMBER_GROUP[c.name]
				: undefined;
		if (c.type !== "orynDirective" || !group) {
			out.push(c);
			continue;
		}
		const members: OrynDirective[] = [c];
		let last = c;
		while (last.closed) {
			const next = children[i + 1];
			if (next?.type !== "orynDirective" || next.name !== c.name) break;
			members.push(next);
			last = next;
			i++;
		}
		// 成员不再是这一层的子节点，由这里整理（组本身由上一层整理）
		for (const m of members) finish(m);
		out.push({
			type: "orynDirective",
			name: group,
			closed: last.closed,
			implicit: true,
			children: members,
			position:
				c.position && last.position
					? { start: c.position.start, end: last.position.end }
					: c.position,
		});
	}
	return out;
}

const STEP_MARKER_RE = /^(✓|✔|\[[xX]\]|✗|✘|\[!\]|○|\[ \])\s+/;
const STEP_STATUS: Readonly<Record<string, "done" | "failed" | "pending">> = {
	"✓": "done",
	"✔": "done",
	"[x]": "done",
	"[X]": "done",
	"✗": "failed",
	"✘": "failed",
	"[!]": "failed",
	"○": "pending",
	"[ ]": "pending",
};

/** 一块的渲染属性与体内结构。 */
function finish(node: OrynDirective): void {
	const kind = DIRECTIVE_KIND[node.name];
	const props: Record<string, string> = {
		dataDirective: node.name,
		dataKind: kind,
	};
	if (!node.closed) props.dataUnclosed = "";
	const { title, body } = splitTitle(node);
	if (title) props.dataLabel = mdText({ type: "paragraph", children: title });
	const member = GROUP_MEMBER[node.name];
	if (member) gatherPanels(node, member);
	else if (kind === "steps") markSteps(body);
	else if (kind === "stats" || kind === "tree") {
		for (const c of body)
			if (c.type === "list") (kind === "stats" ? markStats : markTree)(c);
	}
	node.data = { hName: "div", hProperties: props };
}

/**
 * 组体整理成只有成员：第一个成员之前的块并入第一个成员，成员之后的非成员块并入该成员。组体里一个成员都没有时不动
 *（按普通容器显示）。
 */
function gatherPanels(group: OrynDirective, member: DirectiveName): void {
	const members = group.children.filter(
		(c): c is OrynDirective => c.type === "orynDirective" && c.name === member,
	);
	if (members.length === 0) return;
	const leading: RootContent[] = [];
	let current: OrynDirective | null = null;
	for (const c of group.children) {
		if (c.type === "orynDirective" && c.name === member) current = c;
		else if (current) current.children.push(c);
		else leading.push(c);
	}
	const first = members[0] as OrynDirective;
	if (leading.length > 0) {
		const at = isTitle(first.children[0]) ? 1 : 0;
		first.children.splice(at, 0, ...leading);
	}
	group.children = members;
}

/** 步骤：状态取行首标记（GFM 任务框也算），整块连续编号。 */
function markSteps(body: RootContent[]): void {
	let n = 0;
	for (const list of body) {
		if (list.type !== "list") continue;
		list.data = { ...list.data, hProperties: { dataSteps: "" } };
		for (const item of list.children) {
			n++;
			let status = "pending";
			if (typeof item.checked === "boolean") {
				status = item.checked ? "done" : "pending";
				item.checked = null;
			} else {
				const lead = firstText(item);
				const m = lead ? STEP_MARKER_RE.exec(lead.value) : null;
				if (lead && m?.[1]) {
					status = STEP_STATUS[m[1]] ?? "pending";
					lead.value = lead.value.slice(m[0].length);
				}
			}
			item.data = {
				...item.data,
				hProperties: { dataStatus: status, dataN: String(n) },
			};
		}
	}
}

function firstText(item: ListItem): Text | null {
	const p = item.children[0];
	const t = p?.type === "paragraph" ? p.children[0] : undefined;
	return t?.type === "text" ? t : null;
}

const STAT_NUMBER_RE = /^([-+]?\d+(?:\.\d+)?)(.*)$/s;

/** 前后两值的变化百分比（四舍五入）：两边都以数字开头、单位相同、前值不为 0 时才有；四舍五入为 0 时 undefined。 */
export function statDelta(before: string, after: string): number | undefined {
	const from = STAT_NUMBER_RE.exec(before.trim());
	const to = STAT_NUMBER_RE.exec(after.trim());
	if (!from || !to || (from[2] ?? "").trim() !== (to[2] ?? "").trim())
		return undefined;
	const base = Number(from[1]);
	if (base === 0) return undefined;
	const pct = Math.round(((Number(to[1]) - base) / base) * 100);
	return pct === 0 ? undefined : pct;
}

/**
 * 在行内节点里按文本节点中出现的 `sep` 切成两半（`last`：取最后一处）；没有时 null。只看文本节点，
 * 加粗、链接里的分隔符不算。
 */
function splitAt(
	nodes: PhrasingContent[],
	sep: RegExp,
	last: boolean,
): [PhrasingContent[], PhrasingContent[]] | null {
	let hit: { index: number; at: number; len: number } | null = null;
	for (const [index, n] of nodes.entries()) {
		if (n.type !== "text") continue;
		const re = new RegExp(sep.source, "g");
		for (const m of n.value.matchAll(re)) {
			hit = { index, at: m.index, len: m[0].length };
			if (!last) break;
		}
		if (hit && !last) break;
	}
	if (!hit) return null;
	const t = nodes[hit.index] as Text;
	const before = nodes.slice(0, hit.index);
	const after = nodes.slice(hit.index + 1);
	const head = t.value.slice(0, hit.at);
	const tail = t.value.slice(hit.at + hit.len);
	if (head) before.push({ type: "text", value: head });
	if (tail) after.unshift({ type: "text", value: tail });
	return [before, after];
}

function stat(role: string, value: PhrasingContent[] | string): OrynStat {
	return {
		type: "orynStat",
		children: typeof value === "string" ? [{ type: "text", value }] : value,
		data: { hName: "span", hProperties: { dataStat: role } },
	};
}

const SPACE: Text = { type: "text", value: " " };

/** 数字卡片：`值 · 说明`（最后一个 ` · `）、`前 → 后 · 说明`（`->` 也算），能算出时附变化百分比。 */
function markStats(list: List): void {
	list.data = { ...list.data, hProperties: { dataStats: "" } };
	for (const item of list.children) {
		const p = item.children[0];
		if (p?.type !== "paragraph") continue;
		const parts = splitAt(p.children, / · /, true);
		const value = parts ? parts[0] : p.children;
		const label = parts ? parts[1] : [];
		const arrow = splitAt(value, /\s(?:→|->)\s/, false);
		const out: PhrasingContent[] = [];
		if (arrow) {
			const [before, after] = arrow;
			out.push(stat("before", before), SPACE, stat("arrow", "→"), SPACE);
			out.push(stat("after", after));
			const delta = statDelta(
				mdText({ type: "paragraph", children: before }),
				mdText({ type: "paragraph", children: after }),
			);
			// 变化方向不代表好坏（延迟降了是好事），只显示数值
			if (delta !== undefined)
				out.push(
					SPACE,
					stat("delta", `${delta < 0 ? "−" : "+"}${Math.abs(delta)}%`),
				);
		} else out.push(stat("value", value));
		if (label.length > 0) out.push(SPACE, stat("label", label));
		p.children = out;
	}
}

/**
 * 树：每层列表标 `data-tree`；有子列表或标签以 `/` 结尾的节点是目录。节点标签（第一段）改成 `<span data-node>`：
 * 紧凑列表会把 `<p>` 拆掉，标签成了裸文本，样式选不中。
 */
function markTree(list: List): void {
	list.data = { ...list.data, hProperties: { dataTree: "" } };
	for (const item of list.children) {
		const sub = item.children.filter((c): c is List => c.type === "list");
		const label = item.children.find((c) => c.type === "paragraph");
		const dir =
			sub.length > 0 || (label ? mdText(label).trimEnd().endsWith("/") : false);
		if (label) label.data = { hName: "span", hProperties: { dataNode: "" } };
		if (dir) item.data = { ...item.data, hProperties: { dataDir: "" } };
		for (const s of sub) markTree(s);
	}
}
