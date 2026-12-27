import { describe, expect, it } from "vitest";
import type { ReviewCheck } from "../../lib/review";
import type { TranscriptItem } from "../../state/transcript";
import { withChecks } from "./check-rows";

const user = (key: string, at: number, text: string) =>
	({
		kind: "message",
		key,
		seq: at,
		message: { role: "user", content: text, timestamp: at },
	}) as unknown as TranscriptItem;
const answer = (key: string, at: number) =>
	({
		kind: "message",
		key,
		seq: at,
		message: { role: "assistant", content: [], timestamp: at },
	}) as unknown as TranscriptItem;
const check = (id: string, createdAt: number) =>
	({ id, createdAt }) as unknown as ReviewCheck;
const back = (id: string) => `[Oryn check ${id} · round 1 · automatic]\nFix it`;
const keys = (items: TranscriptItem[]) => items.map((i) => i.key);

const items = [
	user("ask", 1, "加个导出"),
	answer("a1", 2),
	user("back", 20, back("chk_1")),
	answer("a2", 21),
	user("next", 50, "再加个导入"),
	answer("a3", 51),
];

describe("withChecks", () => {
	it("检查放在它查的那段话之后，退回去的话由检查卡代替", () => {
		const checks = [check("chk_3", 60), check("chk_2", 30), check("chk_1", 10)];
		expect(keys(withChecks(items, checks, false))).toEqual([
			"ask",
			"a1",
			"check:chk_1",
			"a2",
			"check:chk_2",
			"next",
			"a3",
			"check:chk_3",
		]);
	});
	it("还没取到时不露出退回去的原文，取不到时照原文", () => {
		expect(keys(withChecks(items, undefined, false))).not.toContain("back");
		expect(keys(withChecks(items, [], false))).toContain("back");
	});
	it("更早的条目没加载时，不把更早的检查堆在最前面", () => {
		const checks = [check("chk_2", 30), check("chk_1", 10)];
		expect(keys(withChecks(items.slice(4), checks, true))).toEqual([
			"next",
			"a3",
		]);
	});
});
