/**
 * 输入框的撤销与重做。程序改写过的输入框（加附件、折叠粘贴、补全）浏览器自己的撤销就失灵了，占位表与附件也不在它的历史里，
 * 所以由这里记：每一步存改动之前的正文、占位表与当时的附件。连续打字、一次输入法组字、同一次操作里的几处改写各算一步。
 * 发出、换成别的设备的版本、标注替换原图之后清空：已经发出的和打过码的原图不会被撤销带回来。
 */
import type { AttachmentItem } from "../components/composer/attachments-core";
import type { TokenTable } from "../lib/composer-tokens";
import { draftItems } from "./live-attachments";

export interface DraftStep {
	text: string;
	tokens: TokenTable;
	items: readonly AttachmentItem[];
}

interface History {
	undo: DraftStep[];
	redo: DraftStep[];
	/** 上一处改动：打字方向（0 = 不是逐字打的）、时间、属于哪一次组字、哪一次操作 */
	last: { dir: number; at: number; ime: number; task: number };
}

const MAX_STEPS = 200;
const TYPING_GAP_MS = 700;

const histories = new Map<string, History>();

/** 正在进行的组字，0 = 没有。 */
let ime = 0;
let imeSeq = 0;
if (typeof document !== "undefined") {
	document.addEventListener(
		"compositionstart",
		() => {
			ime = ++imeSeq;
		},
		true,
	);
	document.addEventListener(
		"compositionend",
		() => {
			const ended = ime;
			// 有的浏览器在组字结束之后才给出最后一次输入
			setTimeout(() => {
				if (ime === ended) ime = 0;
			});
		},
		true,
	);
}

/** 同一次事件处理里的改动是同一次操作。 */
let task = 0;
let taskOpen = false;
function currentTask(): number {
	if (!taskOpen) {
		taskOpen = true;
		task++;
		setTimeout(() => {
			taskOpen = false;
		});
	}
	return task;
}

/** 草稿的正文或占位表变了；由 `patchComposerDraft` 调用。 */
export function recordDraftChange(
	draftId: string,
	prev: { text: string; tokens: TokenTable },
	next: { text: string; tokens: TokenTable },
): void {
	const h = histories.get(draftId) ?? {
		undo: [],
		redo: [],
		last: { dir: 0, at: 0, ime: 0, task: 0 },
	};
	histories.set(draftId, h);
	const delta = next.text.length - prev.text.length;
	const last = h.last;
	h.last = {
		dir: Math.abs(delta) === 1 && next.tokens === prev.tokens ? delta : 0,
		at: Date.now(),
		ime,
		task: currentTask(),
	};
	h.redo = [];
	if (
		h.undo.length > 0 &&
		(last.task === h.last.task ||
			(ime !== 0 && last.ime === ime) ||
			(ime === 0 &&
				h.last.dir !== 0 &&
				last.dir === h.last.dir &&
				h.last.at - last.at < TYPING_GAP_MS))
	)
		return;
	h.undo.push({
		text: prev.text,
		tokens: prev.tokens,
		items: draftItems(draftId),
	});
	if (h.undo.length > MAX_STEPS) h.undo.shift();
}

/** 取出要回到的那一步，并把 `now` 记到另一头；没有可撤销（重做）的返回 undefined。 */
export function takeDraftStep(
	draftId: string,
	kind: "undo" | "redo",
	now: { text: string; tokens: TokenTable },
): DraftStep | undefined {
	const h = histories.get(draftId);
	const step = h?.[kind].pop();
	if (!h || !step) return undefined;
	h[kind === "undo" ? "redo" : "undo"].push({
		text: now.text,
		tokens: now.tokens,
		items: draftItems(draftId),
	});
	h.last = { dir: 0, at: 0, ime: 0, task: 0 };
	return step;
}

export function clearDraftHistory(draftId: string): void {
	histories.delete(draftId);
}

/** 仅测试用。 */
export function resetDraftHistory(): void {
	histories.clear();
}
