/**
 * 主线单媒体消息的判定：一条发言的正文只有一个媒体或文件引用（可带一行说明）时，不套气泡、放大显示。
 * 引用沿用文件库的写法（`![说明](<~/library/…>)` / `[文件名](<~/library/…>)`，控制面存快照）；图片语法也认 http(s) 媒体。
 */
import { classifyTarget } from "./embed-target";

export type SoloMedia = "image" | "video" | "audio" | "file";

/** 整块只有一个链接 / 图片：`!`、文字、目标（尖括号形式或裸目标），可带标题。 */
const REF_RE =
	/^(!)?\[([^\]\n]*)\]\((?:<([^>\n]+)>|([^\s()<>]+))(?:\s+"[^"\n]*")?\)$/;

/** 说明行不能是块级 Markdown 的开头（标题、引用、列表、围栏、表格、容器）。 */
const BLOCK_START_RE = /^(#{1,6}\s|>|[-*+]\s|\d+[.)]\s|```|~~~|\||:::)/;

const CAPTION_MAX = 200;

/** 一块是不是单个引用；是时返回它的类型，否则 null。 */
function refKind(block: string): SoloMedia | null {
	const m = REF_RE.exec(block);
	if (!m) return null;
	const target = classifyTarget(m[3] ?? m[4] ?? "");
	if (m[1]) {
		if (target.kind !== "local" && target.kind !== "http") return null;
		return target.media?.kind ?? null;
	}
	if (target.kind !== "local" || !target.path.startsWith("~/library/"))
		return null;
	return target.media?.kind ?? "file";
}

function isCaption(block: string): boolean {
	return (
		!block.includes("\n") &&
		block.length <= CAPTION_MAX &&
		!BLOCK_START_RE.test(block) &&
		!block.includes("![") &&
		!block.includes("](")
	);
}

/** 正文只有一个媒体或文件引用（可带一行说明）时它的类型；否则 null。 */
export function soloMediaOf(text: string): SoloMedia | null {
	const blocks = text
		.trim()
		.split(/\n[ \t]*\n+/)
		.filter((b) => b.trim() !== "");
	if (blocks.length < 1 || blocks.length > 2) return null;
	let kind: SoloMedia | null = null;
	let refs = 0;
	let caption = true;
	for (const b of blocks) {
		const k = refKind(b.trim());
		if (k !== null) {
			kind = k;
			refs++;
		} else if (!isCaption(b.trim())) caption = false;
	}
	return refs === 1 && caption ? kind : null;
}
