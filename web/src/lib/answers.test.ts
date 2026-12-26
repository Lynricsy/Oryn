import { describe, expect, it } from "vitest";
import cases from "../../../internal/transcript/testdata/answers.json";
import { turnAnswers } from "./answers";

// 用例与 internal/transcript/answers_test.go 共用：网页与控制面对「这一轮说完了什么」的判断必须一致
describe("turnAnswers", () => {
	it.each(cases)("$name", ({ messages, answers }) => {
		expect(turnAnswers(messages)).toEqual(answers);
	});
});
