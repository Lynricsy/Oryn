/**
 * 没送达的消息放回输入区：排在这期间新写的文字前面。连着几条都没送达时，各自的结果谁先回来不一定，放回的几段之间按发送先后排，
 * 不按失败先后。
 */
import { mergeTokenTables, type TokenTable } from "../../lib/composer-tokens";

interface Content {
	text: string;
	tokens: TokenTable;
}

/** 输入区开头放回的几段；开头被改过、内容发走了（`forgetPutBack`）就不再认。 */
const restored = new Map<string, { order: number; text: string }[]>();

const join = (parts: { text: string }[]) =>
	parts.map((p) => p.text).join("\n\n");

/** 输入区的内容发出去时调用。 */
export function forgetPutBack(threadId: string): void {
	restored.delete(threadId);
}

/** 返回放回之后的内容；`order` 越小发得越早。现有内容里与 `sent` 撞号的占位（都是 #1…）重新编号，正文跟着改写。 */
export function putBack(
	threadId: string,
	now: Content,
	sent: Content,
	order: number,
): Content {
	const merge = (text: string) =>
		mergeTokenTables(sent.tokens, now.tokens, text);
	const prior = restored.get(threadId) ?? [];
	const parts = now.text.startsWith(join(prior)) ? prior : [];
	const next = [
		...parts.map((p) => ({ ...p, text: merge(p.text).text })),
		{ order, text: sent.text },
	].sort((a, b) => a.order - b.order);
	restored.set(threadId, next);
	const { text: rest, tokens } = merge(now.text.slice(join(parts).length));
	const gap = parts.length === 0 ? "\n\n" : "";
	return { text: join(next) + (rest.trim() ? gap + rest : ""), tokens };
}
