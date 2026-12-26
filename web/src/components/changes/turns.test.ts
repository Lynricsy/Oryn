import { describe, expect, it } from "vitest";
import type { Entry } from "../../api/client";
import { leftBehind, turnsOf } from "./turns";

let seq = 0;
const entry = (
	entryId: string,
	parentId: string | null,
	role: string,
	text = entryId,
): Entry =>
	({
		seq: ++seq,
		file: "main.jsonl",
		entryId,
		parentId,
		type: "message",
		ts: seq,
		payload: {
			type: "message",
			id: entryId,
			message: { role, content: [{ type: "text", text }] },
		},
	}) as unknown as Entry;

describe("turnsOf", () => {
	it("连着的用户消息算一轮，中间隔着回复才是另一轮；离开当前分支的也认得出", () => {
		const list = [
			entry("u1", null, "user", "先看看\n怎么写的"),
			entry("a1", "u1", "assistant"),
			entry("u2", "a1", "user"),
			entry("u2b", "u2", "user"),
			entry("a2", "u2b", "assistant"),
			entry("u3", "a1", "user"), // 回退到 u2 之前重新说的
			entry("a3", "u3", "assistant"),
		];
		expect(turnsOf(list, "a3").map((x) => [x.id, x.current, x.label])).toEqual([
			["u1", true, "先看看 怎么写的"],
			["u2", false, "u2"],
			["u3", true, "u3"],
		]);
	});
});

describe("leftBehind", () => {
	it("一起离开的几轮归一组，各次回退分开，新的在前", () => {
		const list = [
			entry("u1", null, "user"),
			entry("a1", "u1", "assistant"),
			entry("u2", "a1", "user"),
			entry("a2", "u2", "assistant"),
			entry("u3", "a2", "user"),
			entry("a3", "u3", "assistant"),
			entry("u4", "a1", "user"),
			entry("a4", "u4", "assistant"),
			entry("u5", "a1", "user"),
		];
		expect(
			leftBehind(turnsOf(list, "u5")).map((g) => g.map((x) => x.id)),
		).toEqual([["u4"], ["u2", "u3"]]);
	});
});
