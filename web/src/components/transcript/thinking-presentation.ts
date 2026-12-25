/**
 * 助手思考块在界面上的呈现。Core 在 `ThinkingContent` 上按块标记（见 rpc-types 的 `ThinkingContent`）：
 * - `narration`：模型写给用户、却被 provider 以思考块返回的正文，按正文显示（同 Core TUI 的 `presentNarrationAsAnswer`）；
 * - `progressUpdate`：请求实际以 Anthropic `thinking.display: "updates"` 发出时返回的块，
 *   有文字的是模型在工具调用之间写给用户的进度说明，显示为常显的进度行，不折叠成思考。
 * 两个标记都来自那次请求本身，不看当前设置：切换设置不会改变历史消息的样子，未标记的块照旧显示为思考。
 * `narration` 没带上时再看块的签名：Core 19.8.11 及更早的版本经网关请求 Claude 时会丢掉这个标记，签名里仍写着。
 * 两个都带时按进度更新：`progressUpdate` 在 `thinking_start` 就有，`narration` 要等签名到达（`thinking_end`）才补上，
 * 让 narration 优先会使进度行在结束时跳成正文。
 */
import { isNarrationSignature } from "../../lib/anthropic-signature";
import { isRecord } from "../../tool-render/util";

/** 按正文显示的 narration 思考块：有显式标记，或签名写明；同时是进度更新、短标题的不算。 */
export function isNarration(block: unknown): boolean {
	return (
		isRecord(block) &&
		block.type === "thinking" &&
		block.progressUpdate !== true &&
		block.titles !== true &&
		(block.narration === true || isNarrationSignature(block.thinkingSignature))
	);
}

/** 有字的正文块（含按正文显示的 narration）。 */
export function isProse(block: unknown): boolean {
	if (!isRecord(block)) return false;
	const text =
		block.type === "text"
			? block.text
			: isNarration(block)
				? block.thinking
				: undefined;
	return typeof text === "string" && text.trim() !== "";
}

/** 进度更新块；也带 narration 时仍按进度更新。 */
export function isProgressUpdate(block: unknown): boolean {
	return (
		isRecord(block) &&
		block.type === "thinking" &&
		block.progressUpdate === true
	);
}

/**
 * 把 narration 思考块换成同位置的正文块（下标不变，写作块、引用与正文块键沿用 `content[]` 下标）。
 * 没有 narration 时原样返回同一个数组，流式中不额外分配。
 */
export function presentNarrationAsAnswer(
	content: readonly unknown[],
): readonly unknown[] {
	if (!content.some(isNarration)) return content;
	return content.map((block) =>
		isNarration(block) && isRecord(block)
			? {
					type: "text",
					text: typeof block.thinking === "string" ? block.thinking : "",
				}
			: block,
	);
}
