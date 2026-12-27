import { describe, expect, it } from "vitest";
import i18n from "../i18n";
import { type Review, reviewStateLabel, shownState } from "./review";

const review = (state: Review["state"], reason?: Review["reason"]): Review => ({
	enabled: true,
	state,
	reason,
	backs: 2,
	items: 2,
	changedAt: 1,
});

describe("线程停着时按换人查显示状态", () => {
	it.each([
		["在查", review("checking"), "working", "在查"],
		["退回去、还没开始改", review("fixing"), "working", undefined],
		["改到一半断了", review("asking", "broke"), "error", "断了"],
		[
			"没谈拢，等主人定",
			review("asking", "rounds"),
			"awaiting_input",
			undefined,
		],
		["查过了", review("passed"), "idle", undefined],
		["没开换人查", undefined, "idle", undefined],
	] as const)("%s", (_, r, state, label) => {
		expect(shownState("idle", r)).toBe(state);
		expect(reviewStateLabel(i18n.t, "idle", r)).toBe(label);
	});

	it("线程自己有状态时照它的；断了的说法在重启前后一样", () => {
		expect(shownState("working", review("asking", "broke"))).toBe("working");
		expect(reviewStateLabel(i18n.t, "error", review("asking", "broke"))).toBe(
			"断了",
		);
	});
});
