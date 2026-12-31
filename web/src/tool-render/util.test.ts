import { expect, it } from "vitest";
import { askAnswered, splitPathSel } from "./util";

it("提问点了「不回答」带回的预选值不算主人的回答", () => {
	const answers = [{ name: "a", question: "?", answer: "甲" }];
	const content = [{ type: "text", text: "{}" }];
	expect(askAnswered({ content, details: { answers } })).toBe(true);
	expect(askAnswered({ content, details: { answers, timedOut: true } })).toBe(
		false,
	);
});

it("音视频的选择器连同时间里的冒号整段拆开，普通路径照旧", () => {
	for (const [raw, path, sel] of [
		["a/clip.mp4:1:30-2:30:transcript", "a/clip.mp4", "1:30-2:30:transcript"],
		["https://h:8080/x:transcript", "https://h:8080/x", "transcript"],
		["talk.mp3:90s-2m", "talk.mp3", "90s-2m"],
		["clip.webm:1h5m42s", "clip.webm", "1h5m42s"],
		["clip.mp4:raw", "clip.mp4", "raw"],
		["src/a.ts:5-16,40:raw", "src/a.ts", "5-16,40:raw"],
		["https://h:8080/x", "https://h:8080/x", null],
		["docs/transcript", "docs/transcript", null],
	] as const)
		expect(splitPathSel(raw)).toEqual({ path, sel });
});
