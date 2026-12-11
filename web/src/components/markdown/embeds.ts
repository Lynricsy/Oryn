/**
 * 助手正文里的内嵌与引用（M51，`docs/plan-m51.md` 契约 1）的 remark 插件：只在 `Markdown` 拿到 `embeds` 能力时启用。
 *
 * - 链接与图片：把 mdast 节点的原始 `url`（CommonMark 目的地的值，未经 `normalizeUri` 百分号编码）存进
 *   `data-target`，快照按它与 `Entry.embeds[].target` 精确对号，目标分类也按它；autolink（文字就是地址）标 `data-auto`。
 * - `$$IMG1$$` 等令牌：文本节点里切成 `<span data-atom="IMG1">`；KaTeX 已加载时 remark-math 会先把单行的
 *   `$$IMG1$$` 解析成 inlineMath，这里按源文确认是 `$$` 界定后同样换成令牌（不进 KaTeX）。链接文字里的不切。
 * - 「独占一段」：段落（含列表项、表格格子、引用块里的段落）去掉空白文本与换行后只剩一个引用节点（链接、autolink、
 *   令牌、图片）时，该节点标 `data-solo`，段落改成 `<div class="md-solo">`（块级卡片 / 播放器不能放进 `<p>`）。
 *   表格格子没有段落，按格子自己的子节点判断。
 * - 代码块、行内代码、内嵌 HTML 与引用定义里的内容一律不动。
 */
import { ATOM_TOKEN_RE, parseAtomName } from "../../lib/embed-target";

interface MdNode {
	type: string;
	value?: string;
	url?: string;
	children?: MdNode[];
	data?: Record<string, unknown>;
	position?: { start?: { offset?: number }; end?: { offset?: number } };
}

const SKIP: Record<string, true> = {
	code: true,
	inlineCode: true,
	math: true,
	html: true,
	definition: true,
	link: true,
	linkReference: true,
	image: true,
	imageReference: true,
};

/** 引用节点（参与「独占一段」判定）。 */
const REF: Record<string, true> = { link: true, image: true, orynAtom: true };

function props(node: MdNode): Record<string, unknown> {
	node.data ??= {};
	node.data.hProperties ??= {};
	return node.data.hProperties as Record<string, unknown>;
}

function atomNode(name: string, raw: string): MdNode {
	return {
		type: "orynAtom",
		data: { hName: "span", hProperties: { dataAtom: name } },
		children: [{ type: "text", value: raw }],
	};
}

function splitTokens(value: string): MdNode[] | null {
	if (!value.includes("$$")) return null;
	let out: MdNode[] | null = null;
	let last = 0;
	for (const m of value.matchAll(ATOM_TOKEN_RE)) {
		out ??= [];
		if (m.index > last)
			out.push({ type: "text", value: value.slice(last, m.index) });
		out.push(atomNode(`${m[1]}${m[2]}`, m[0]));
		last = m.index + m[0].length;
	}
	if (out && last < value.length)
		out.push({ type: "text", value: value.slice(last) });
	return out;
}

/** `$$` 界定的 inlineMath 且内容是令牌名时，换成令牌节点。 */
function mathToken(node: MdNode, source: string): MdNode | null {
	if (!parseAtomName(node.value ?? "")) return null;
	const from = node.position?.start?.offset;
	const to = node.position?.end?.offset;
	if (from === undefined || to === undefined) return null;
	const raw = source.slice(from, to);
	return raw === `$$${node.value}$$` ? atomNode(node.value ?? "", raw) : null;
}

function markRefs(node: MdNode): void {
	if (node.type !== "link" && node.type !== "image") return;
	const p = props(node);
	p.dataTarget = node.url ?? "";
	const only = node.children?.length === 1 ? node.children[0] : undefined;
	if (node.type === "link" && only?.type === "text" && only.value === node.url)
		p.dataAuto = "";
}

/** 只剩一个引用节点时返回它（空白文本与换行不算）。 */
function soloRef(children: readonly MdNode[]): MdNode | null {
	let ref: MdNode | null = null;
	for (const c of children) {
		if (c.type === "break") continue;
		if (c.type === "text" && !(c.value ?? "").trim()) continue;
		if (ref || !REF[c.type]) return null;
		ref = c;
	}
	return ref;
}

function walk(node: MdNode, source: string): void {
	const kids = node.children;
	if (!kids) return;
	let out: MdNode[] | null = null;
	for (const [i, child] of kids.entries()) {
		markRefs(child);
		let parts: MdNode[] | null = null;
		if (child.type === "text") parts = splitTokens(child.value ?? "");
		else if (child.type === "inlineMath") {
			const t = mathToken(child, source);
			if (t) parts = [t];
		}
		if (parts) {
			out ??= kids.slice(0, i);
			out.push(...parts);
			continue;
		}
		if (child.type === "link") {
			// 链接文字里的令牌不切，但其中的图片（徽章链接）照样记下目标
			for (const c of child.children ?? []) markRefs(c);
		} else if (!SKIP[child.type]) walk(child, source);
		out?.push(child);
	}
	if (out) node.children = out;
	if (node.type === "paragraph" || node.type === "tableCell") {
		const ref = soloRef(node.children ?? []);
		if (!ref) return;
		props(ref).dataSolo = "";
		if (node.type === "paragraph") {
			node.data ??= {};
			node.data.hName = "div";
			node.data.hProperties = { className: ["md-solo"] };
		}
	}
}

/** remark 插件：`[remarkEmbeds]`（在 remark-math 之后、名字提及之前）。 */
export function remarkEmbeds() {
	return (tree: MdNode, file: { value?: unknown }) => {
		walk(
			tree,
			typeof file.value === "string" ? file.value : String(file.value ?? ""),
		);
	};
}
