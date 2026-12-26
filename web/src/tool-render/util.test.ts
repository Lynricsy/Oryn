import { expect, it } from "vitest";
import { askAnswered } from "./util";

it("提问点了「不回答」带回的预选值不算主人的回答", () => {
	const answers = [{ name: "a", question: "?", answer: "甲" }];
	const content = [{ type: "text", text: "{}" }];
	expect(askAnswered({ content, details: { answers } })).toBe(true);
	expect(askAnswered({ content, details: { answers, timedOut: true } })).toBe(
		false,
	);
});
