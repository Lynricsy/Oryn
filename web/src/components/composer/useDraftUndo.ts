/** 接管输入框的撤销与重做（见 `state/draft-history.ts`）：正文、占位与附件一起退回去。 */
import { type RefObject, useEffect, useRef } from "react";
import { flushSync } from "react-dom";
import { stripTokens, tokensInText } from "../../lib/composer-tokens";
import {
	getComposerDraft,
	patchComposerDraft,
} from "../../state/composer-drafts";
import { takeDraftStep } from "../../state/draft-history";
import { draftItems } from "../../state/live-attachments";
import type { AttachmentItem } from "./attachments-core";

export function useDraftUndo(
	draftId: string,
	inputRef: RefObject<HTMLTextAreaElement | null>,
	host: {
		/** 把附件放回附件条；放不回来的返回它们的 key */
		restore(items: readonly AttachmentItem[]): string[];
		remove(key: string): void;
		onCaret(caret: number): void;
	},
): void {
	const hostRef = useRef(host);
	hostRef.current = host;
	useEffect(() => {
		const run = (kind: "undo" | "redo") => {
			const now = getComposerDraft(draftId);
			const step = takeDraftStep(draftId, kind, now);
			if (!step) return;
			const h = hostRef.current;
			const placed = attachmentKeys(step);
			const have = new Set(draftItems(draftId).map((i) => i.key));
			const lost = h.restore(
				step.items.filter((i) => placed.has(i.key) && !have.has(i.key)),
			);
			const text = stripTokens(
				step.text,
				step.tokens,
				(x) => "key" in x && lost.includes(x.key),
			);
			flushSync(() =>
				patchComposerDraft(
					draftId,
					{ text, tokens: step.tokens },
					false,
					false,
				),
			);
			for (const key of attachmentKeys(now))
				if (!placed.has(key)) h.remove(key);
			const caret = changeEnd(now.text, text);
			h.onCaret(caret);
			inputRef.current?.setSelectionRange(caret, caret);
		};
		const onKey = (e: KeyboardEvent) => {
			if (e.target !== inputRef.current || e.isComposing || e.altKey) return;
			if (!e.ctrlKey && !e.metaKey) return;
			const key = e.key.toLowerCase();
			const kind =
				key === "z"
					? e.shiftKey
						? "redo"
						: "undo"
					: key === "y" && e.ctrlKey && !e.shiftKey
						? "redo"
						: null;
			if (!kind) return;
			e.preventDefault();
			run(kind);
		};
		// 右键菜单、手机摇一摇的撤销没有按键
		const onInput = (e: InputEvent) => {
			if (e.target !== inputRef.current || !e.inputType.startsWith("history"))
				return;
			e.preventDefault();
			run(e.inputType === "historyRedo" ? "redo" : "undo");
		};
		document.addEventListener("keydown", onKey, true);
		document.addEventListener("beforeinput", onInput, true);
		return () => {
			document.removeEventListener("keydown", onKey, true);
			document.removeEventListener("beforeinput", onInput, true);
		};
	}, [draftId, inputRef]);
}

function attachmentKeys(d: Parameters<typeof takeDraftStep>[2]): Set<string> {
	return new Set(
		tokensInText(d.text, d.tokens).flatMap((x) =>
			x.kind === "image" || x.kind === "file" ? [x.key] : [],
		),
	);
}

/** 从 `from` 变成 `to` 时，改动的那一段在 `to` 里到哪里为止。 */
function changeEnd(from: string, to: string): number {
	const max = Math.min(from.length, to.length);
	let head = 0;
	while (head < max && from[head] === to[head]) head++;
	let tail = 0;
	while (tail < max - head && from.at(-1 - tail) === to.at(-1 - tail)) tail++;
	return to.length - tail;
}
