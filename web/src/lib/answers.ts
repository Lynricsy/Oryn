/**
 * 一轮里说完的答复。一轮（从 user 消息到下一条之前）里 agent 可以说完好几次：顾问在结论之后提意见，它会再补一段；后台任务
 * 结束，它会再回一句。与控制面的 `internal/transcript/answers.go` 同一套规则，共用 `internal/transcript/testdata/answers.json`。
 */
import type { JsonRecord } from "../state/message-builder";
import { isRecord } from "../tool-render/util";
import { ADVISOR_MESSAGE_TYPE } from "./custom-messages";

/** 说完的一段：不是为了调用工具而停下。被断开、截断或中止的正文也是主人正在读的答复。 */
export const ANSWER_STOPS: Readonly<Record<string, true>> = {
	stop: true,
	length: true,
	error: true,
	aborted: true,
};

export interface Answer {
	/** 在输入里的位置 */
	index: number;
	/** 顾问提醒之后的补充：前面已有说完的结论，其后来过顾问意见 */
	supplement: boolean;
	/** agent 修订过时的各次修订，按先后；没修订过时没有。原文是 index 那条消息的正文 */
	revisions?: AnswerRevision[];
	/** 已经并进新版的后面几段（在输入里的位置），不再单独显示 */
	absorbed?: number[];
}

export interface AnswerRevision {
	/** 修订工具的结果在输入里的位置 */
	index: number;
	/** 原文是 1，逐次加一 */
	version: number;
	reason: string;
	/** 这一版的完整正文 */
	text: string;
	/** 上一版的正文：这次并进来的几段接在后面，中间空一行 */
	prev: string;
	/** 对 prev 的修改（start 是 UTF-16 偏移，按位置排列、互不重叠）；整篇重写时没有 */
	edits?: RevisionEdit[];
}

export interface RevisionEdit {
	start: number;
	old: string;
	new: string;
}

/** orb 扩展的「修订答复」工具：新版本在工具结果的 `details.revision` 里，原消息不改写。 */
export const REVISE_ANSWER_TOOL = "revise_answer";

/** 正文：text 块以换行连接。 */
function textOf({ content }: JsonRecord): string {
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	return content
		.filter((b) => b?.type === "text" && typeof b.text === "string")
		.map((b) => b.text)
		.join("\n");
}

function isEdit(e: unknown): e is RevisionEdit {
	return (
		isRecord(e) &&
		Number.isInteger(e.start) &&
		typeof e.old === "string" &&
		typeof e.new === "string" &&
		// 半个字符：控制面读不出来
		!/\p{Surrogate}/u.test(e.old + e.new)
	);
}

/** 从上一版按 edits 重算；有一处对不上，或没按位置排好，就没有结果。 */
function applyEdits(
	prev: string,
	edits: readonly unknown[],
): string | undefined {
	let out = "";
	let from = 0;
	for (const e of edits) {
		if (
			!isEdit(e) ||
			!e.old ||
			e.start < from ||
			!prev.startsWith(e.old, e.start)
		)
			return undefined;
		out += prev.slice(from, e.start) + e.new;
		from = e.start + e.old.length;
	}
	return out + prev.slice(from);
}

/** 几段答复合成一份时的分隔，与控制面的 answerSep 相同 */
const ANSWER_SEP = "\n\n";

interface Draft {
	answer: Answer;
	text: string;
	gone: boolean;
}

/** 套用一次修订。只认这一轮里的答复、紧接着的版本，且重算的结果要与存下的正文相同；对不上就当没有这次修订。 */
function revise(
	drafts: readonly Draft[],
	message: JsonRecord,
	index: number,
): boolean {
	const rev = isRecord(message.details) ? message.details.revision : undefined;
	if (!isRecord(rev) || rev.v !== 1) return false;
	const { version, text, kind } = rev;
	const at = rev.answer;
	const draft = typeof at === "number" ? drafts[at] : undefined;
	if (
		typeof at !== "number" ||
		!draft ||
		draft.gone ||
		typeof text !== "string" ||
		!text.trim()
	)
		return false;
	const { answer } = draft;
	const done = answer.revisions ?? [];
	if (version !== done.length + 2) return false;
	const edits =
		kind === "edits" && Array.isArray(rev.edits)
			? (rev.edits as unknown[])
			: undefined;
	const later = drafts.slice(at + 1).filter((d) => !d.gone);
	const prev = [draft, ...later].map((d) => d.text).join(ANSWER_SEP);
	if (kind !== "full" && (!edits?.length || applyEdits(prev, edits) !== text))
		return false;
	if (later.length > 0)
		answer.absorbed = [
			...(answer.absorbed ?? []),
			...later.map((d) => d.answer.index),
		];
	for (const d of later) d.gone = true;
	draft.text = text;
	answer.revisions = [
		...done,
		{
			index,
			version,
			reason: String(rev.reason ?? ""),
			text,
			prev,
			...(edits && { edits: edits.filter(isEdit) }),
		},
	];
	return true;
}

/**
 * 按顺序读消息（落盘的 custom_message 条目以 `role: "custom"` 传入），得出最后一轮说完的答复；一段也没有时是最近一条有正文的
 * 助手消息。
 */
export function turnAnswers(messages: readonly JsonRecord[]): Answer[] {
	let answers: Draft[] = [];
	let last = -1;
	// rested：最近一条助手消息是说完的答复，其后还没有别的动作
	let rested = false;
	let advised = false;
	// failed：它因出错而断开，这是断掉的正文
	let failed: string | undefined;
	const restart = () => {
		answers = [];
		last = -1;
		rested = advised = false;
	};
	const wake = () => {
		if (rested) rested = advised = false;
	};
	messages.forEach((message, index) => {
		switch (message.role) {
			case "user":
				if (message.synthetic === true) wake();
				else restart();
				return;
			case "developer":
				wake();
				return;
			case "custom":
				if (message.attribution === "user") restart();
				else if (message.customType === ADVISOR_MESSAGE_TYPE)
					advised ||= rested;
				else wake();
				return;
			case "toolResult":
				// 改完就是说完了：顾问再提意见，之后的答复仍是补充
				if (
					message.toolName === REVISE_ANSWER_TOOL &&
					message.isError !== true &&
					revise(answers, message, index)
				) {
					rested = true;
					advised = false;
					failed = undefined;
				}
				return;
			case "assistant":
				break;
			default:
				return;
		}
		const text = textOf(message);
		const blank = text.trim() === "";
		if (!blank) last = index;
		if (blank || !Object.hasOwn(ANSWER_STOPS, String(message.stopReason))) {
			rested = false;
			return;
		}
		let supplement = advised;
		// 出错断开后自动重试：从头重说的，断掉的半截不再要；从断点接着写的，两截都留，同属一段
		if (rested && !advised && failed !== undefined) {
			supplement = answers.at(-1)?.answer.supplement ?? false;
			if (text.startsWith(failed)) answers.pop();
		}
		answers.push({ answer: { index, supplement }, text, gone: false });
		rested = true;
		advised = false;
		failed = message.stopReason === "error" ? text : undefined;
	});
	const out = answers.filter((d) => !d.gone).map((d) => d.answer);
	if (out.length > 0 || last < 0) return out;
	return [{ index: last, supplement: false }];
}

/** 一段答复当前的正文：修订过的取最后一版。 */
export function answerText(
	messages: readonly JsonRecord[],
	{ index, revisions }: Answer,
): string {
	return revisions?.at(-1)?.text ?? textOf(messages[index] ?? {});
}
