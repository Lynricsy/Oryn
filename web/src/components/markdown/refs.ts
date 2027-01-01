/**
 * 助手正文里的位置与进程引用（Core 系统提示约定的写法；只在 `Markdown` 拿到 `embeds` 能力时启用）：
 * - 文件位置 `src/foo.ts:42`、`./a/b.rs:3:7`、`src/x.ts:4-9`、`src/y.rs:108,234`：整段是位置的行内代码，或正文里成词的位置，
 *   标成 `<span data-loc data-line …>`，由 `embeds.location` 渲染成芯片（点开在文件面板跳到该行）。规则同 Core
 *   `packages/tui/src/text/markdown/location.ts`：路径要含 `/` 或带扩展名；左右边界放宽到中文字符与全角标点（中文正文常紧挨着写）。
 * - 正文里裸写的 `agent://<id>` / `proc://<id>`：标成 `<span data-proc="<id>" data-url>`，线程认得这个名字时是带状态的芯片。
 * 链接、代码块、公式、内嵌 HTML 里的不动。
 */
import type { Data, PhrasingContent } from "mdast";
import type { Node } from "unist";
import { NotAfter } from "../../lib/not-after";

const SEGMENT = "[A-Za-z0-9_.@+-]+";
const NUMBER = "\\d{1,7}";
const LOCATION_RE = new RegExp(
	`^((?:\\/|(?:\\.\\.?\\/)+|~\\/)?${SEGMENT}(?:\\/${SEGMENT})*):(${NUMBER})(?::(${NUMBER})|(?:[-–](${NUMBER}))?(?:,${NUMBER}(?:[-–]${NUMBER})?)*)`,
);
/** 一串连着的路径字符：位置只能从它的开头起，中间起的不成词 */
const LOCATION_RUN_RE = /[A-Za-z0-9_.@+~/\\:-]+/g;
/** 位置之后不能紧跟的字符（会把它读成更长的词） */
const RIGHT_STOP_RE = /[A-Za-z0-9_@+~/\\-]/;
const EXTENSION_RE = /^[^.].*\.[A-Za-z][A-Za-z0-9]{0,11}$/;
const PROC = new NotAfter(
	/[\w/]/,
	/(agent|proc):\/\//,
	/([A-Za-z0-9_.-]+)(?:\/[A-Za-z0-9_.-]+)*/,
);

export interface Location {
	path: string;
	line: number;
	col?: number;
	endLine?: number;
}

/** `src` 开头的位置与其长度；后面紧跟词字符时不算。 */
function locationAt(src: string): (Location & { length: number }) | undefined {
	const m = LOCATION_RE.exec(src);
	if (!m?.[1] || !m[2]) return undefined;
	const next = src[m[0].length];
	if (next !== undefined && RIGHT_STOP_RE.test(next)) return undefined;
	const path = m[1];
	if (!path.includes("/") && !EXTENSION_RE.test(path)) return undefined;
	const line = Number(m[2]);
	if (line < 1) return undefined;
	return {
		path,
		line,
		...(m[3] === undefined ? {} : { col: Number(m[3]) }),
		...(m[4] === undefined ? {} : { endLine: Number(m[4]) }),
		length: m[0].length,
	};
}

/** 整段文字是一个位置时解析它。 */
export function parseLocation(text: string): Location | undefined {
	const loc = locationAt(text);
	if (loc?.length !== text.length) return undefined;
	const { length: _, ...parsed } = loc;
	return parsed;
}

function locationNode(
	loc: Location,
	text: string,
	code: boolean,
): PhrasingContent {
	const props: Record<string, string> = {
		dataLoc: loc.path,
		dataLine: String(loc.line),
	};
	if (loc.col !== undefined) props.dataCol = String(loc.col);
	if (loc.endLine !== undefined) props.dataEnd = String(loc.endLine);
	if (code) props.dataCode = "";
	return {
		type: "orynRef",
		children: [{ type: "text", value: text }],
		data: { hName: "span", hProperties: props },
	};
}

export interface OrynRef extends Node {
	type: "orynRef";
	children: PhrasingContent[];
	data?: Data;
}

declare module "mdast" {
	interface PhrasingContentMap {
		orynRef: OrynRef;
	}
	interface RootContentMap {
		orynRef: OrynRef;
	}
}

interface Hit {
	at: number;
	length: number;
	node: PhrasingContent;
}

function hitsIn(value: string): Hit[] {
	const hits: Hit[] = [];
	if (value.includes("://"))
		for (const m of PROC.matchAll(value))
			hits.push({
				at: m.index,
				length: m[0].length,
				node: {
					type: "orynRef",
					children: [{ type: "text", value: m[0] }],
					data: {
						hName: "span",
						hProperties: { dataProc: m[2] ?? "", dataUrl: m[0] },
					},
				},
			});
	if (/:\d/.test(value))
		for (const m of value.matchAll(LOCATION_RUN_RE)) {
			if (!/:\d/.test(m[0]) || /^www\./i.test(m[0])) continue;
			const loc = locationAt(value.slice(m.index));
			if (!loc) continue;
			const { length, ...parsed } = loc;
			hits.push({
				at: m.index,
				length,
				node: locationNode(
					parsed,
					value.slice(m.index, m.index + length),
					false,
				),
			});
		}
	return hits.sort((a, b) => a.at - b.at);
}

function splitText(value: string): PhrasingContent[] | null {
	const hits = hitsIn(value);
	if (hits.length === 0) return null;
	const out: PhrasingContent[] = [];
	let last = 0;
	for (const h of hits) {
		if (h.at < last) continue;
		if (h.at > last) out.push({ type: "text", value: value.slice(last, h.at) });
		out.push(h.node);
		last = h.at + h.length;
	}
	if (last < value.length) out.push({ type: "text", value: value.slice(last) });
	return out;
}

const SKIP: Record<string, true> = {
	code: true,
	math: true,
	inlineMath: true,
	html: true,
	link: true,
	linkReference: true,
	definition: true,
	image: true,
	imageReference: true,
	orynRef: true,
	orynTag: true,
};

/** 插件只碰这几个字段（mdast 节点的子集，同 `embeds.ts`、`mentions.ts`）。 */
interface MdNode {
	type: string;
	value?: string;
	children?: MdNode[];
}

function walk(node: MdNode): void {
	const kids = node.children;
	if (!kids) return;
	let out: MdNode[] | null = null;
	for (const [i, child] of kids.entries()) {
		let parts: PhrasingContent[] | null = null;
		const value = child.value ?? "";
		if (child.type === "text") parts = splitText(value);
		else if (child.type === "inlineCode") {
			const loc = parseLocation(value.trim());
			if (loc) parts = [locationNode(loc, value.trim(), true)];
		} else if (!SKIP[child.type]) walk(child);
		if (parts) {
			out ??= kids.slice(0, i);
			out.push(...parts);
		} else out?.push(child);
	}
	if (out) node.children = out;
}

/** remark 插件：`[remarkRefs]`（在内嵌与名字提及之前）。 */
export function remarkRefs() {
	return (tree: MdNode) => walk(tree);
}
