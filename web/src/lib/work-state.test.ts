import { describe, expect, it } from "vitest";
import type { Schemas, ThreadWorkState } from "../api/client";
import i18n from "../i18n";
import {
	type WorkRepos,
	workAlert,
	workAlertOf,
	workStateDetails,
	workStateSummary,
} from "./work-state";

function ws(p: Partial<ThreadWorkState> = {}): ThreadWorkState {
	return { state: "pushed", uncommitted: 0, sampledAt: 0, ...p };
}

const main = (p: Partial<ThreadWorkState> = {}): WorkRepos => ({
	workState: ws(p),
});

function linked(
	mountName: string,
	work?: ThreadWorkState,
): Schemas["LinkedRepo"] {
	return {
		projectId: `P-${mountName}`,
		projectName: mountName,
		mountName,
		state: "ready",
		...(work ? { workState: work } : {}),
	};
}

describe("workAlert：需要推送提醒的判定", () => {
	it("非 idle 的线程一律不提醒", () => {
		const work = main({ state: "unpushed", unpushed: 3, uncommitted: 2 });
		for (const s of [
			"working",
			"awaiting_input",
			"error",
			"provisioning",
		] as const)
			expect(workAlert(s, work)).toBeNull();
	});

	it("没有 workState 不提醒", () => {
		expect(workAlert("idle", {})).toBeNull();
	});

	it("有未推送的提交（无论能否算出个数）→ push", () => {
		expect(workAlert("idle", main({ state: "unpushed", unpushed: 3 }))).toBe(
			"push",
		);
		expect(workAlert("idle", main({ state: "unpushed" }))).toBe("push");
	});

	it("只有未提交的改动也要提醒，即使已推送、无法核对或正在核对", () => {
		for (const state of ["pushed", "unverified", "pending"] as const)
			expect(workAlert("idle", main({ state, uncommitted: 1 }))).toBe("push");
	});

	it("正在核对且没有未提交改动 → checking", () => {
		expect(workAlert("idle", main({ state: "pending" }))).toBe("checking");
	});

	it("已推送或无法核对、且没有未提交改动 → 不提醒", () => {
		expect(workAlert("idle", main({ state: "pushed" }))).toBeNull();
		expect(workAlert("idle", main({ state: "unverified" }))).toBeNull();
	});
});

describe("主仓库与关联仓库合并", () => {
	const t = i18n.getFixedT("zh-CN");

	it("主仓库已推送、关联仓库没推送 → push；关联仓库只在核对 → checking", () => {
		expect(
			workAlertOf({
				workState: ws(),
				linkedRepos: [linked("core", ws({ state: "unpushed", unpushed: 1 }))],
			}),
		).toBe("push");
		expect(
			workAlertOf({
				workState: ws(),
				linkedRepos: [linked("core", ws({ state: "pending" }))],
			}),
		).toBe("checking");
		// 主仓库没有采样也照样看关联仓库；一边要推送、一边在核对时取 push
		expect(
			workAlertOf({
				linkedRepos: [
					linked("a", ws({ state: "pending" })),
					linked("b", ws({ uncommitted: 2 })),
				],
			}),
		).toBe("push");
		expect(workAlertOf({ workState: ws(), linkedRepos: [linked("c")] })).toBe(
			null,
		);
	});

	it("摘要里的个数是各仓库之和；有个数时优先说提交", () => {
		const src: WorkRepos = {
			workState: ws({ state: "unpushed", unpushed: 2, uncommitted: 1 }),
			linkedRepos: [
				linked("core", ws({ state: "unpushed", unpushed: 3 })),
				linked("docs", ws({ uncommitted: 4 })),
			],
		};
		expect(workStateSummary(t, src, "push")).toBe("5 个提交未推送");
		expect(
			workStateSummary(
				t,
				{
					workState: ws({ uncommitted: 1 }),
					linkedRepos: [
						linked("core", ws({ uncommitted: 4, uncommittedTruncated: true })),
					],
				},
				"push",
			),
		).toBe("5+ 个文件未提交");
	});

	it("详情按仓库分行，关联仓库的行以挂载名开头，不需要提醒的仓库不列", () => {
		const now = 10_000;
		const src: WorkRepos = {
			workState: ws({ state: "unpushed", unpushed: 2, sampledAt: now }),
			linkedRepos: [
				linked("core", ws({ uncommitted: 1, sampledAt: now })),
				linked("docs", ws({ sampledAt: now })),
			],
		};
		const lines = workStateDetails(t, src, now).split("\n");
		expect(lines).toHaveLength(2);
		expect(lines[0]).toMatch(/^2 个提交未推送 · /);
		expect(lines[1]).toMatch(/^core: 1 个文件未提交 · /);
	});
});
