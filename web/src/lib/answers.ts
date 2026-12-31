/**
 * 一轮里说完的答复。一轮（从 user 消息到下一条之前）里 agent 可以说完好几次：顾问在结论之后提意见，它会再补一段；后台任务
 * 结束，它会再回一句。与控制面的 `internal/transcript/answers.go` 同一套规则，共用 `internal/transcript/testdata/answers.json`。
 */
import type { JsonRecord } from "../state/message-builder";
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
}

/** 正文：text 块以换行连接。 */
function textOf({ content }: JsonRecord): string {
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	return content
		.filter((b) => b?.type === "text" && typeof b.text === "string")
		.map((b) => b.text)
		.join("\n");
}

/**
 * 按顺序读消息（落盘的 custom_message 条目以 `role: "custom"` 传入），得出最后一轮说完的答复；一段也没有时是最近一条有正文的
 * 助手消息。
 */
export function turnAnswers(messages: readonly JsonRecord[]): Answer[] {
	let answers: Answer[] = [];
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
				else if (message.customType !== "advisor-status") wake();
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
			supplement = answers.at(-1)?.supplement ?? false;
			if (text.startsWith(failed)) answers.pop();
		}
		answers.push({ index, supplement });
		rested = true;
		advised = false;
		failed = message.stopReason === "error" ? text : undefined;
	});
	if (answers.length > 0 || last < 0) return answers;
	return [{ index: last, supplement: false }];
}
