/**
 * 保存请求没有得到明确答复（断网、网关超时），或答复是冲突时，查一查那次改动是不是其实已经写进去了：
 * 请求到了服务端、只丢了应答时，再报「没有保存」就是错的，重试也只会冲突。
 */
import {
	type ArtifactElementEdit,
	fetchArtifactFileBytes,
	fetchArtifactVersion,
} from "../../api/artifact-queries";
import { startTagAt, textElementAt } from "../../lib/artifacts/editable";

/** 最多往后查这么多个版本；在这之前文件还没变过就当没写进去。 */
const MAX_VERSIONS = 5;

/** 解码 HTML 实体（原文里已确认没有标签）；DOMParser 生成的文档是惰性的，不执行任何东西。 */
export function decodeEntities(raw: string): string {
	if (!raw.includes("&")) return raw;
	const doc = new DOMParser().parseFromString(
		`<!doctype html><body><div>${raw}</div>`,
		"text/html",
	);
	return doc.body.textContent ?? raw;
}

/**
 * 原文没取到时对着页面摘录（空白已折叠）写的字并进原文：只换写过的那一段，别处的空白照旧。
 * 原文与摘录对不上时以写的为准。`at` 把写的文字里的位置（光标、选区）换成并好之后的位置。
 */
export function mergeTyped(
	source: string,
	excerpt: string,
	typed: string,
): { text: string; at(position: number): number } {
	// 摘录每个字在原文里的起点，末尾再加一个终点
	const from: number[] = [];
	let folded = "";
	for (const m of source.matchAll(/\s+|\S/gu)) {
		const space = /\s/.test(m[0]);
		if (space && (folded === "" || m.index + m[0].length === source.length))
			continue;
		for (let i = 0; i < (space ? 1 : m[0].length); i++) from.push(m.index + i);
		folded += space ? " " : m[0];
	}
	if (folded !== excerpt) return { text: typed, at: (p) => p };
	from.push(source.trimEnd().length);
	const most = Math.min(excerpt.length, typed.length);
	let head = 0;
	while (head < most && excerpt[head] === typed[head]) head++;
	let tail = 0;
	while (
		tail < most - head &&
		excerpt[excerpt.length - 1 - tail] === typed[typed.length - 1 - tail]
	)
		tail++;
	const before = source.slice(0, from[head]);
	const written = typed.slice(head, typed.length - tail);
	const rest = from[excerpt.length - tail] ?? source.length;
	return {
		text: before + written + source.slice(rest),
		at: (p) => {
			if (p < head) return from[p] ?? 0;
			const past = p - (typed.length - tail);
			if (past <= 0) return before.length + p - head;
			const now = from[excerpt.length - tail + past] ?? source.length;
			return before.length + written.length + now - rest;
		},
	};
}

/** 起始标签的 style 里这几项是不是都已是要写的值（按浏览器解析后的写法比较）。 */
function styleApplied(
	open: string,
	style: NonNullable<ArtifactElementEdit["style"]>,
): boolean {
	// 放在 template 里解析，td、tr 这类标签才不会被丢掉
	const doc = new DOMParser().parseFromString(
		`<!doctype html><body><template>${open}</template>`,
		"text/html",
	);
	const css = doc
		.querySelector("template")
		?.content.firstElementChild?.getAttribute("style");
	const now = doc.createElement("div").style;
	now.cssText = css ?? "";
	const want = doc.createElement("div").style;
	return Object.entries(style).every(([prop, value]) => {
		want.setProperty(prop, value);
		return now.getPropertyValue(prop) === want.getPropertyValue(prop);
	});
}

function equal(a: Uint8Array, b: Uint8Array): boolean {
	return a.length === b.length && a.every((x, i) => x === b[i]);
}

/** `after` 是不是 `before` 只经过这次改动的结果：标签之前、改动范围之后都没动，文字与样式是要写的值。 */
function isEditOf(
	before: Uint8Array,
	after: Uint8Array,
	{ offset, tag, text, style }: ArtifactElementEdit,
): boolean {
	if (!equal(before.subarray(0, offset), after.subarray(0, offset)))
		return false;
	const from = startTagAt(before, offset, tag);
	const to = startTagAt(after, offset, tag);
	if (from === null || to === null) return false;
	if (style && !styleApplied(to, style)) return false;
	const size = (s: string) => new TextEncoder().encode(s).length;
	let restBefore = offset + size(from);
	let restAfter = offset + size(to);
	if (text !== undefined) {
		const old = textElementAt(before, offset, tag);
		const now = textElementAt(after, offset, tag);
		if (!old || !now || decodeEntities(now.text) !== text) return false;
		restBefore = old.end;
		restAfter = now.end;
	}
	return equal(before.subarray(restBefore), after.subarray(restAfter));
}

/** 改动已经写进去时，回它落成的版本与文件变长的字节数；没有写进去为 `null`；还说不准（没有新版本、查不了）为 `undefined`。 */
export async function landedEdit(
	artifactId: string,
	edit: ArtifactElementEdit,
): Promise<{ version: number; delta: number } | null | undefined> {
	const { baseVersion, path } = edit;
	try {
		const head = await fetchArtifactVersion(artifactId);
		if (head <= baseVersion) return undefined;
		const before = await fetchArtifactFileBytes(artifactId, baseVersion, path);
		const last = Math.min(head, baseVersion + MAX_VERSIONS);
		for (let version = baseVersion + 1; version <= last; version++) {
			const after = await fetchArtifactFileBytes(artifactId, version, path);
			if (equal(before, after)) continue;
			return isEditOf(before, after, edit)
				? { version, delta: after.length - before.length }
				: null;
		}
		return null;
	} catch {
		return undefined;
	}
}
