import { expect, it } from "vitest";
import type { BubbleRow } from "./bubble-rows";
import { createStepMerge } from "./steps-view";

const row = (entryId: string): BubbleRow =>
	({
		kind: "message",
		key: entryId,
		entryId,
		message: {
			role: "assistant",
			stopReason: "toolUse",
			content: [
				{ type: "toolCall", id: `c-${entryId}`, name: "read", arguments: {} },
			],
		},
	}) as unknown as BubbleRow;

it("并到一行的步骤记着自己是哪条消息的，回退、分叉才找得对", () => {
	const merge = createStepMerge();
	const rows = [row("e1"), row("e2"), row("e3")];
	const blocks = (apart: (i: number) => boolean) =>
		merge(rows, new Set(), apart).rows.map((r) =>
			r.kind === "message"
				? (r.message.content as { from?: string }[]).map((b) => b.from)
				: [],
		);
	expect(blocks((i) => i === 0)[0]).toEqual([undefined, "e2", "e3"]);
	// 换了分法：e2 自己开头时不再带编号
	expect(blocks((i) => i < 2)[1]).toEqual([undefined, "e3"]);
});
