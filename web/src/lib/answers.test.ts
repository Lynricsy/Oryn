import { describe, expect, it } from "vitest";
import cases from "../../../internal/transcript/testdata/answers.json";
import type { JsonRecord } from "../state/message-builder";
import { answerText, turnAnswers } from "./answers";

interface Case {
	name: string;
	messages: JsonRecord[];
	answers: { index: number; supplement: boolean; text?: string }[];
}

// 用例与 internal/transcript/answers_test.go 共用：网页与控制面对「这一轮说完了什么」的判断必须一致
describe("turnAnswers", () => {
	it.each(cases as Case[])("$name", ({ messages, answers }) => {
		const got = turnAnswers(messages);
		expect(got.map(({ index, supplement }) => ({ index, supplement }))).toEqual(
			answers.map(({ index, supplement }) => ({ index, supplement })),
		);
		for (const [i, want] of answers.entries()) {
			const answer = got[i];
			if (want.text !== undefined && answer)
				expect(answerText(messages, answer)).toBe(want.text);
		}
	});
});
