/**
 * 提问卡文字里的引用：题干与选项是纯文字（或 HTML 的文本节点），agent 照着助手正文的写法放链接、`$$IMG1$$` 与裸地址。
 * 只认这些记号与反引号、`**加粗**`，其余原样；不解析块级 Markdown，选项里的「1. 」「- 」仍是字。
 */
import {
	type RichNode,
	richNodesToPlainText,
	splitOptionLabel,
} from "./ask-form";
import { CORE_SCHEMES, classifyTarget } from "./embed-target";

export type AskToken = RichNode | { kind: "atom"; name: string };

/** 选项带的图（或视频）；`option` 是这个选项的名字，放大看时写在标题里。 */
export type OptionMediaToken = AskToken & { option: string };

const REF_SCHEME = ["oryn", ...CORE_SCHEMES].join("|");
/** 裸地址到空白、尖括号、引号或中文标点为止；句末的英文标点不算在内。 */
const URL_BODY =
	"[^\\s<>\"'`，。；：、！？（）「」《》【】]*[^\\s<>\"'`，。；：、！？（）「」《》【】.,;:!?)\\]}]";
const TOKEN_RE = new RegExp(
	[
		"`([^`\\n]+)`",
		"\\*\\*([^*\\n]+)\\*\\*",
		"(!?)\\[([^\\]\\n]*)\\]\\((?:<([^<>\\n]+)>|([^\\s()]+(?:\\([^\\s()]*\\)[^\\s()]*)*))\\)",
		"\\$\\$((?:IMG|VID|ATT|MDL|SEC)[1-9]\\d*)\\$\\$",
		`<?((?:${REF_SCHEME}|https?)://${URL_BODY})>?`,
	].join("|"),
	"g",
);

/** 链接目标能不能点：网页、邮件，以及助手正文支持的文件、Oryn 对象与 Core 地址。 */
export function askHref(raw: string | null): string | null {
	const v = raw?.trim();
	if (!v) return null;
	if (/^mailto:/i.test(v)) return v;
	return classifyTarget(v).kind === "other" ? null : v;
}

export function askTokens(text: string): AskToken[] {
	const out: AskToken[] = [];
	let last = 0;
	const push = (from: number, to: number, token: AskToken) => {
		if (from > last) out.push({ kind: "text", text: text.slice(last, from) });
		out.push(token);
		last = to;
	};
	for (const m of text.matchAll(TOKEN_RE)) {
		const [whole, code, strong, bang, label = "", angled, plain, atom, url] = m;
		const end = m.index + whole.length;
		if (code !== undefined) push(m.index, end, { kind: "code", text: code });
		else if (strong !== undefined)
			push(m.index, end, {
				kind: "strong",
				children: [{ kind: "text", text: strong }],
			});
		else if (atom !== undefined)
			push(m.index, end, { kind: "atom", name: atom });
		else if (url !== undefined)
			push(m.index, end, { kind: "link", href: url, children: [] });
		else {
			const href = askHref(angled ?? plain ?? null);
			if (!href) continue;
			push(
				m.index,
				end,
				bang
					? { kind: "image", src: href, alt: label }
					: {
							kind: "link",
							href,
							children: label ? [{ kind: "text", text: label }] : [],
						},
			);
		}
	}
	if (last < text.length || out.length === 0)
		out.push({ kind: "text", text: text.slice(last) });
	return out;
}

/** 一段内容是否只有一个引用（独占一段：显示成卡片或整图）。 */
export function soleRef(nodes: readonly RichNode[]): AskToken | null {
	const only = nodes.length === 1 ? nodes[0] : undefined;
	if (!only) return null;
	const tokens = only.kind === "text" ? askTokens(only.text) : [only];
	const token = tokens.length === 1 ? tokens[0] : undefined;
	return token && ["link", "image", "atom"].includes(token.kind) ? token : null;
}

/**
 * 选项的文字与图片分开：图片（含主人发过的 `$$IMG1$$`）排在文字下面直接看，方便比着选；文字仍照常点选。
 * 选项只有图片时用图片的说明当文字。`description` 里的图片也排在一起，它的文字另由调用方显示。
 */
export function optionParts(
	nodes: readonly RichNode[],
	description?: string,
): {
	text: RichNode[];
	media: OptionMediaToken[];
} {
	const text: RichNode[] = [];
	const media: AskToken[] = [];
	for (const node of nodes) {
		if (node.kind === "image") {
			media.push(node);
			continue;
		}
		if (node.kind !== "text") {
			text.push(node);
			continue;
		}
		let kept = "";
		for (const token of askTokens(node.text)) {
			if (token.kind === "image") {
				media.push(token);
				if (kept) text.push({ kind: "text", text: kept });
				kept = "";
			} else if (token.kind === "text") kept += token.text;
			else if (token.kind === "atom") {
				kept += `$$${token.name}$$`;
				if (/^(?:IMG|VID)/.test(token.name)) media.push(token);
			} else {
				if (kept) text.push({ kind: "text", text: kept });
				kept = "";
				text.push(token);
			}
		}
		if (kept) text.push({ kind: "text", text: kept });
	}
	if (description)
		media.push(...optionParts([{ kind: "text", text: description }]).media);
	const shown: RichNode[] =
		richNodesToPlainText(text) === ""
			? [{ kind: "text", text: richNodesToPlainText(nodes) }]
			: text;
	const option = splitOptionLabel(
		askPlainText(richNodesToPlainText(shown)),
	).title;
	return { text: shown, media: media.map((token) => ({ ...token, option })) };
}

/** 一张图写下的地址或附件的令牌名；不是图片时为 undefined。 */
export function pictureSource(token: AskToken): string | undefined {
	if (token.kind === "image") return token.src;
	return token.kind === "atom" && token.name.startsWith("IMG")
		? token.name
		: undefined;
}

/** 每个选项各带一张图：放大些，方便比着选；回看时同样。怎么排见 `useOptionTiles`。 */
export function allPictured(
	parts: readonly { media: readonly AskToken[] }[],
): boolean {
	return (
		parts.length > 1 &&
		parts.every(
			({ media }) =>
				media.length === 1 &&
				media[0] !== undefined &&
				pictureSource(media[0]) !== undefined,
		)
	);
}

/** 并排时的网格：窄屏一行两张，放得下就排成一行。 */
export const PICTURE_TILES =
	"grid grid-cols-[repeat(auto-fit,minmax(9rem,1fr))] gap-2";

/** 选项写成一句话里的名字（「你选了：…」）：图不写出来，只有图的写图的说明。 */
export const optionName = (label: string): string =>
	askPlainText(
		richNodesToPlainText(optionParts([{ kind: "text", text: label }]).text),
	)
		.replace(/\s+/g, " ")
		.trim();

/** 只要文字的地方（工具卡标题、回执）：引用留下它的文字。 */
export function askPlainText(text: string): string {
	return askTokens(text)
		.map((token) => {
			switch (token.kind) {
				case "text":
					return token.text;
				case "atom":
					return token.name;
				case "link":
					return richNodesToPlainText(token.children) || token.href;
				default:
					return richNodesToPlainText([token]);
			}
		})
		.join("");
}
