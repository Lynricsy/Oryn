/**
 * 线程工作是否还只在它的 orb 里（`Thread.workState`）：侧栏状态图标、Space 卡片、改动面板共用的判定与提示文字。
 */
import type { TFunction } from "i18next";
import type { ThreadState, ThreadWorkState } from "../api/client";
import { formatRelative } from "./format";

/** `push`：有未推送的提交或未提交的改动（琥珀色）；`checking`：只是还在与远端核对（淡色）。 */
export type WorkAlert = "push" | "checking";

/** 只看推送状态本身，不管线程在做什么（改动面板用）。 */
export function workAlertOf(
	work: ThreadWorkState | undefined,
): WorkAlert | null {
	if (!work) return null;
	if (work.state === "unpushed" || work.uncommitted > 0) return "push";
	if (work.state === "pending") return "checking";
	// pushed / unverified 且没有未提交的改动：不提醒
	return null;
}

/** 侧栏与卡片：只在线程空闲时提醒；工作中、等输入、出错、准备中时采样已过时或另有更要紧的状态，保持原图标。 */
export function workAlert(
	state: ThreadState,
	work: ThreadWorkState | undefined,
): WorkAlert | null {
	return state === "idle" ? workAlertOf(work) : null;
}

function uncommittedText(t: TFunction, work: ThreadWorkState): string {
	return t(
		work.uncommittedTruncated
			? "workState.uncommittedMore"
			: "workState.uncommitted",
		{ count: work.uncommitted },
	);
}

/** 详细说明的各段（未推送提交、未提交文件、核对中、采样时间），调用方用「 · 」拼接。 */
export function workStateDetails(
	t: TFunction,
	work: ThreadWorkState,
	now = Date.now(),
): string[] {
	const parts: string[] = [];
	if (work.unpushed)
		parts.push(t("workState.unpushed", { count: work.unpushed }));
	else if (work.state === "unpushed") parts.push(t("workState.unpushedSome"));
	if (work.uncommitted > 0) parts.push(uncommittedText(t, work));
	if (work.state === "pending") parts.push(t("workState.pending"));
	parts.push(
		t("workState.sampledAt", { when: formatRelative(work.sampledAt, now) }),
	);
	return parts;
}

/** 一句话摘要（Space 卡片）：提交与文件都有时优先说提交；只在核对时说「正在核对推送状态」。 */
export function workStateSummary(
	t: TFunction,
	work: ThreadWorkState,
	alert: WorkAlert,
): string {
	if (alert === "checking") return t("workState.checking");
	if (work.unpushed) return t("workState.unpushed", { count: work.unpushed });
	if (work.state === "unpushed") return t("workState.unpushedSome");
	return uncommittedText(t, work);
}
