import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../../state/message-builder";
import { CHECK_ROW } from "../review/check-rows";
import type { BubbleRow } from "./bubble-rows";
import type { TurnUsage } from "./MessageView";
import { isCheckRow } from "./turn-fold";
import { turnTails } from "./turn-tail";

let seq = 0;
const row = (message: JsonRecord): BubbleRow => {
	seq++;
	return {
		kind: "message",
		key: `e${seq}`,
		seq,
		entryId: `E${seq}`,
		message,
		live: false,
	};
};
const user = () => row({ role: "user", content: [] });
const say = (stopReason = "stop") =>
	row({ role: "assistant", content: [], stopReason });
const advisor = (): BubbleRow => row({ role: "custom", customType: "advisor" });

const check = (): BubbleRow =>
	row({ role: "custom", customType: CHECK_ROW, details: { checkId: "c" } });

const isUser = (r: BubbleRow) =>
	isCheckRow(r) || (r.kind === "message" && r.message.role === "user");
const usageOf = (messages: readonly JsonRecord[]) =>
	({ messages }) as unknown as TurnUsage;
/** 每个末尾在第几行、什么状态、算到第几条助手消息。 */
function tails(rows: BubbleRow[], open?: number) {
	const footers = new Map<number, TurnUsage>();
	let from = 0;
	rows.forEach((r, i) => {
		if (isUser(r)) from = i;
		const next = rows[i + 1];
		if (isUser(r) || (next && !isUser(next)) || from === open) return;
		footers.set(i, usageOf([]));
	});
	const start = open === undefined ? undefined : open + 1;
	return [...turnTails(rows, footers, start, isUser, usageOf)].map(
		([i, x]) => [i, x.state, x.turn.messages.length] as const,
	);
}

describe("一轮的末尾", () => {
	it("停下的各轮各一个：最后一轮是最新，后面又发了消息的算旧的", () => {
		const rows = [user(), say(), user(), say()];
		expect(tails(rows).map(([i, s]) => [i, s])).toEqual([
			[1, "old"],
			[3, "latest"],
		]);
	});

	it("结论写完、状态还没变成停下：已经挂在结论下面", () => {
		expect(tails([user(), say("toolUse"), say()], 0)).toEqual([
			[2, "latest", 2],
		]);
	});

	it("顾问插话后又动起来：仍留在上一段结论下面，只算到那一段", () => {
		const rows = [user(), say(), advisor(), say("toolUse")];
		expect(tails(rows, 0)).toEqual([[1, "held", 1]]);
	});

	it("再次停下就移到最后一段下面，一轮仍只有一个", () => {
		const rows = [user(), say(), advisor(), say("toolUse"), say()];
		expect(tails(rows, 0)).toEqual([[4, "latest", 3]]);
	});

	it("后面只跟着换人查：查的那一轮仍是最新；退回去改完才换成改的那一轮", () => {
		const states = (rows: BubbleRow[], open?: number) =>
			tails(rows, open).map(([i, s]) => [i, s]);
		expect(states([user(), say(), check()])).toEqual([[1, "latest"]]);
		expect(states([user(), say(), check(), say("toolUse")], 2)).toEqual([
			[1, "latest"],
		]);
		expect(states([user(), say(), check(), say()], 2)).toEqual([
			[1, "old"],
			[3, "latest"],
		]);
		expect(states([user(), say(), check(), say(), check()])).toEqual([
			[1, "old"],
			[3, "latest"],
		]);
		expect(states([user(), say(), check(), user(), say()], 3)).toEqual([
			[1, "old"],
			[4, "latest"],
		]);
	});

	it("第一段结论还没写完、或只是出错可能重试：没有末尾", () => {
		expect(tails([user(), say("toolUse")], 0)).toEqual([]);
		expect(tails([user(), say("error")], 0)).toEqual([]);
	});
});
