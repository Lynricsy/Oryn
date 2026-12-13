/**
 * 线程工作是否还只在它的 orb 里：侧栏状态图标、Space 卡片、改动面板共用的判定与提示文字。
 * 主仓库看 `Thread.workState`，关联仓库（M53）看各自的 `linkedRepos[].workState`：任一仓库没推送就提醒，
 * 摘要里的数字是各仓库之和，详情按仓库分行（关联仓库的行以挂载名开头）。
 * 改动面板只看当前选中的那个仓库：传 `{ workState: <该仓库的采样> }` 即可。
 */
import type { TFunction } from "i18next";
import type { Thread, ThreadState, ThreadWorkState } from "../api/client";
import { formatRelative } from "./format";

/** `push`：有未推送的提交或未提交的改动（琥珀色）；`checking`：只是还在与远端核对（淡色）。 */
export type WorkAlert = "push" | "checking";

/** 线程里各仓库的推送采样来源。 */
export type WorkRepos = Pick<Thread, "workState" | "linkedRepos">;

interface RepoWork {
	/** 关联仓库的挂载名；主仓库省略 */
	mount?: string;
	work: ThreadWorkState;
}

/** 有采样的仓库：主仓库在前，关联仓库按线程给出的顺序。 */
function repoWorks(src: WorkRepos): RepoWork[] {
	const out: RepoWork[] = src.workState ? [{ work: src.workState }] : [];
	for (const r of src.linkedRepos ?? [])
		if (r.workState) out.push({ mount: r.mountName, work: r.workState });
	return out;
}

function repoAlert(work: ThreadWorkState): WorkAlert | null {
	if (work.state === "unpushed" || work.uncommitted > 0) return "push";
	if (work.state === "pending") return "checking";
	// pushed / unverified 且没有未提交的改动：不提醒
	return null;
}

/** 只看推送状态本身，不管线程在做什么（改动面板用）：任一仓库要推送即 `push`，否则任一在核对即 `checking`。 */
export function workAlertOf(src: WorkRepos): WorkAlert | null {
	let alert: WorkAlert | null = null;
	for (const { work } of repoWorks(src)) {
		const a = repoAlert(work);
		if (a === "push") return a;
		alert ??= a;
	}
	return alert;
}

/** 侧栏与卡片：只在线程空闲时提醒；工作中、等输入、出错、准备中时采样已过时或另有更要紧的状态，保持原图标。 */
export function workAlert(
	state: ThreadState,
	src: WorkRepos,
): WorkAlert | null {
	return state === "idle" ? workAlertOf(src) : null;
}

function uncommittedText(
	t: TFunction,
	count: number,
	truncated: boolean,
): string {
	return t(truncated ? "workState.uncommittedMore" : "workState.uncommitted", {
		count,
	});
}

/** 一个仓库的各段（未推送提交、未提交文件、核对中、采样时间），用「 · 」拼接。 */
function repoDetails(t: TFunction, work: ThreadWorkState, now: number): string {
	const parts: string[] = [];
	if (work.unpushed)
		parts.push(t("workState.unpushed", { count: work.unpushed }));
	else if (work.state === "unpushed") parts.push(t("workState.unpushedSome"));
	if (work.uncommitted > 0)
		parts.push(
			uncommittedText(t, work.uncommitted, work.uncommittedTruncated === true),
		);
	if (work.state === "pending") parts.push(t("workState.pending"));
	parts.push(
		t("workState.sampledAt", { when: formatRelative(work.sampledAt, now) }),
	);
	return parts.join(" · ");
}

/**
 * 详细说明：每个需要提醒的仓库一行（都不需要提醒时每个有采样的仓库一行），行内各段用「 · 」拼接，
 * 关联仓库的行以「挂载名：」开头；行之间用换行分隔。
 */
export function workStateDetails(
	t: TFunction,
	src: WorkRepos,
	now = Date.now(),
): string {
	const all = repoWorks(src);
	const alerting = all.filter((r) => repoAlert(r.work) !== null);
	return (alerting.length > 0 ? alerting : all)
		.map(({ mount, work }) => {
			const text = repoDetails(t, work, now);
			return mount ? `${mount}: ${text}` : text;
		})
		.join("\n");
}

/** 一句话摘要（Space 卡片）：提交与文件都有时优先说提交；只在核对时说「正在核对推送状态」。数字是各仓库之和。 */
export function workStateSummary(
	t: TFunction,
	src: WorkRepos,
	alert: WorkAlert,
): string {
	if (alert === "checking") return t("workState.checking");
	const works = repoWorks(src).map((r) => r.work);
	const unpushed = works.reduce((n, w) => n + (w.unpushed ?? 0), 0);
	if (unpushed > 0) return t("workState.unpushed", { count: unpushed });
	if (works.some((w) => w.state === "unpushed"))
		return t("workState.unpushedSome");
	return uncommittedText(
		t,
		works.reduce((n, w) => n + w.uncommitted, 0),
		works.some((w) => w.uncommitted > 0 && w.uncommittedTruncated === true),
	);
}
