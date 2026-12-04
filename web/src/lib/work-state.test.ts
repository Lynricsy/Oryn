import { describe, expect, it } from "vitest";
import type { ThreadWorkState } from "../api/client";
import { workAlert } from "./work-state";

function ws(p: Partial<ThreadWorkState> = {}): ThreadWorkState {
	return { state: "pushed", uncommitted: 0, sampledAt: 0, ...p };
}

describe("workAlert：需要推送提醒的判定", () => {
	it("非 idle 的线程一律不提醒", () => {
		const work = ws({ state: "unpushed", unpushed: 3, uncommitted: 2 });
		for (const s of [
			"working",
			"awaiting_input",
			"error",
			"provisioning",
		] as const)
			expect(workAlert(s, work)).toBeNull();
	});

	it("没有 workState 不提醒", () => {
		expect(workAlert("idle", undefined)).toBeNull();
	});

	it("有未推送的提交（无论能否算出个数）→ push", () => {
		expect(workAlert("idle", ws({ state: "unpushed", unpushed: 3 }))).toBe(
			"push",
		);
		expect(workAlert("idle", ws({ state: "unpushed" }))).toBe("push");
	});

	it("只有未提交的改动也要提醒，即使已推送、无法核对或正在核对", () => {
		for (const state of ["pushed", "unverified", "pending"] as const)
			expect(workAlert("idle", ws({ state, uncommitted: 1 }))).toBe("push");
	});

	it("正在核对且没有未提交改动 → checking", () => {
		expect(workAlert("idle", ws({ state: "pending" }))).toBe("checking");
	});

	it("已推送或无法核对、且没有未提交改动 → 不提醒", () => {
		expect(workAlert("idle", ws({ state: "pushed" }))).toBeNull();
		expect(workAlert("idle", ws({ state: "unverified" }))).toBeNull();
	});
});
