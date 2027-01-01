/**
 * 本轮完整对比（T02 第二阶段）的数据：某一轮在 orb 里首尾两次工作区快照的差异（`git/snapshot-diff`），含 bash 改动。
 *
 * - `turnReviewOf`：从转录条目定位一轮——快照用的回合 id 与回合键。规则与 orb 里拍快照的扩展一致：沿活动分支回溯，
 *   连续的用户消息共用第一条的 entryId，中间隔着助手消息或工具结果即是另一轮；技能开启的回合没有用户消息，也就没有快照。
 * - `useTurnReviewMenu`：回合脚注「⋯」菜单里的入口。不依赖改动芯片（只用 bash 改文件的一轮没有芯片），点开时才请求快照。
 * - `useTurnSnapshot`：主仓库与各就绪的关联仓库各请求一次文件列表。只读，不唤醒 orb；拿不到时给出原因，
 *   绝不拿当前工作区的 diff 代替。
 */
import { useQueries } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Entry, type Orb } from "../../api/client";
import { isSkillPromptCustomMessage } from "../../lib/custom-messages";
import { contentTabs } from "../../lib/orb-features";
import { collectRunChanges, type RunChanges } from "../../lib/run-changes";
import { reviewRepoLabel } from "../../state/review-drafts";
import {
	getThreadStore,
	loadEarlierEntries,
	useIndex,
	useThread,
} from "../../state/stores";
import { activeBranch } from "../../state/transcript";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { toolFacts } from "../../tool-render/facts";
import { isRecord } from "../../tool-render/util";
import { sessionCwdBefore } from "../embeds/atoms";
import { isOrbdOutdated } from "../files/hooks";
import { useOrbOf } from "../thread/ThreadHeader";
import type { TurnMenuTurn } from "../transcript/context";
import { toolResultLike } from "../transcript/MessageView";
import { describeError, type MenuItem } from "../ui/primitives";
import {
	type GitFileChange,
	type GitFileDiff,
	type GitRepo,
	type GitSnapshotReason,
	getSnapshotDiff,
} from "./git";
import { useRunReviewHost } from "./RunReviewDialog";

/** 这个对话有没有回合快照：要有 orb，且 orb 能用 Git（runner 看声明的特性）。 */
export function hasSnapshots(orb: Orb | undefined): boolean {
	return (
		orb !== undefined &&
		orb.state !== "deleted" &&
		contentTabs(orb).includes("changes")
	);
}

function roleOf(e: Entry): string | undefined {
	const m = e.type === "message" ? e.payload.message : undefined;
	return isRecord(m) && typeof m.role === "string" ? m.role : undefined;
}

export interface TurnRef {
	/** 快照的回合 id（首条用户消息的 entryId）；找不到时省略 */
	turn?: string;
	/** 回合第一条助手消息（没有时为命中的那条）的 seq */
	seq: number;
	/** 离回合最近的那条用户消息的时间 */
	startedAt?: number;
	/** 走到了上一轮，回合开头确定；为假时更早的条目可能还没加载 */
	bounded: boolean;
}

/** `inTurn` 命中这一轮里的任意一条条目（取活动分支上最靠后的）；不在活动分支上时为 null。 */
export function turnReviewOf(
	entries: readonly Entry[],
	leafEntryId: string | undefined,
	inTurn: (e: Entry) => boolean,
): TurnRef | null {
	for (const branch of activeBranch(entries, leafEntryId).toReversed()) {
		const at = branch.findLastIndex(inTurn);
		if (at < 0) continue;
		let first = branch[at] as Entry;
		let turn: string | undefined;
		let startedAt: number | undefined;
		let bounded = false;
		for (let i = at; i >= 0; i--) {
			const e = branch[i] as Entry;
			if (
				e.type === "custom_message" &&
				isSkillPromptCustomMessage(e.payload)
			) {
				bounded = true;
				break;
			}
			const role = roleOf(e);
			if (role === "user") {
				turn = e.entryId;
				startedAt ??= e.ts;
			} else if (role === "assistant" || role === "toolResult") {
				if (turn !== undefined) {
					bounded = true;
					break;
				}
				if (role === "assistant") first = e;
			}
		}
		return { turn, seq: first.seq, startedAt, bounded };
	}
	return null;
}

/** 条目是不是带着某次工具调用的助手消息。 */
export function hasToolCall(callId: string | undefined) {
	return (e: Entry): boolean => {
		const m = e.type === "message" ? e.payload.message : undefined;
		return (
			isRecord(m) &&
			Array.isArray(m.content) &&
			m.content.some(
				(b) => isRecord(b) && b.type === "toolCall" && b.id === callId,
			)
		);
	};
}

/**
 * 定位一轮后调用 `open`。转录只加载了末尾一段、回合开头还在更早的条目里时先往前翻到为止
 * （否则会认错或找不到开头的用户消息）；其余情况同步调用。
 */
export function withTurn(
	threadId: string,
	inTurn: (e: Entry) => boolean,
	open: (ref: TurnRef | null) => void,
): void {
	const store = getThreadStore(threadId);
	const locate = () => {
		const { entries, leafEntryId } = store.getState();
		return turnReviewOf(entries, leafEntryId, inTurn);
	};
	const partial = (ref: TurnRef | null) =>
		ref !== null && !ref.bounded && store.getState().windowStart > 0;
	const now = locate();
	if (!partial(now)) {
		open(now);
		return;
	}
	void (async () => {
		let ref = now;
		try {
			while (partial(ref)) {
				const before = store.getState().windowStart;
				await loadEarlierEntries(threadId);
				ref = locate();
				if (store.getState().windowStart >= before) break;
			}
		} catch {
			// 翻不到更早的条目
		}
		// 开头仍不确定时不猜回合 id
		open(ref && partial(ref) ? { ...ref, turn: undefined } : ref);
	})();
}

/** 正在进行的回合目前最后一条助手消息的 entryId；线程没在跑、或新回合还没有助手消息时为 undefined。 */
function runningTail(s: {
	running: boolean;
	entries: readonly Entry[];
}): string | undefined {
	if (!s.running) return undefined;
	const last = s.entries.findLast((e) => {
		const role = roleOf(e);
		return role === "assistant" || role === "user";
	});
	return last && roleOf(last) === "assistant" ? last.entryId : undefined;
}

/** 这些助手消息里的工具调用记录到的改动。 */
export function recordedRun(
	messages: TurnMenuTurn["messages"],
	toolResults: TurnMenuTurn["toolResults"],
	cwd: string | undefined,
): RunChanges {
	const { calls, facts } = recordedCalls(messages, toolResults);
	return collectRunChanges(calls, facts, cwd);
}

/** 各次工具调用与它们的结果；`rawPaths` 见 `ToolCallInput`。 */
function recordedCalls(
	messages: TurnMenuTurn["messages"],
	toolResults: TurnMenuTurn["toolResults"],
	rawPaths = false,
) {
	const calls = messages.flatMap((m) =>
		Array.isArray(m.content)
			? m.content.filter(
					(b) =>
						isRecord(b) && b.type === "toolCall" && typeof b.id === "string",
				)
			: [],
	);
	const facts = calls.map((c) =>
		toolFacts({
			name: typeof c.name === "string" ? c.name : "tool",
			args: c.arguments,
			result: toolResultLike(toolResults.get(c.id)),
			rawPaths,
		}),
	);
	return { calls, facts };
}

/** 编辑工具确实改动了的路径，照结果里的写法（多为绝对路径）。 */
export function recordedPaths(
	messages: TurnMenuTurn["messages"],
	toolResults: TurnMenuTurn["toolResults"],
): string[] {
	return recordedCalls(messages, toolResults, true).facts.flatMap((f) =>
		(f.changes ?? []).flatMap((c) => (c.from ? [c.path, c.from] : [c.path])),
	);
}

/**
 * 整条对话（活动分支上已加载的部分）里工具记录到的改动：工作目录不是 git 仓库、没有改动列表可看时用。
 * 条目不变时结果不变。
 */
export function useRecordedChanges(threadId: string): RunReviewSel {
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const threadCwd = useThread(threadId, (s) => s.thread?.cwd);
	return useMemo(() => {
		const cwd = sessionCwdBefore(entries, undefined) ?? threadCwd;
		const messages: TurnMenuTurn["messages"][number][] = [];
		const results = new Map<string, unknown>();
		for (const e of activeBranch(entries, leaf).flat()) {
			const m = e.type === "message" ? e.payload.message : undefined;
			if (!isRecord(m)) continue;
			if (m.role === "assistant") messages.push(m as (typeof messages)[number]);
			else if (m.role === "toolResult" && typeof m.toolCallId === "string")
				results.set(m.toolCallId, m);
		}
		return {
			key: "recorded",
			cwd,
			run: recordedRun(messages, results as TurnMenuTurn["toolResults"], cwd),
		};
	}, [entries, leaf, threadCwd]);
}

/** 打开某一轮的回看并直接看完整对比；工具改动记录一并算好，快照不可用时作降级视图。 */
export function openTurnCompare(
	threadId: string,
	{ entryId, messages, toolResults }: TurnMenuTurn,
	dialog: boolean,
	{
		undo = false,
		file,
	}: {
		/** 直接到撤回清单；找不到这一轮的开头时仍停在回看，那里写着原因 */
		undo?: boolean;
		/** 完整对比里先看哪个文件 */
		file?: RunReviewSel["file"];
	} = {},
): void {
	const { entries, thread } = getThreadStore(threadId).getState();
	const cwd = sessionCwdBefore(entries, undefined) ?? thread?.cwd;
	const run = recordedRun(messages, toolResults, cwd);
	withTurn(
		threadId,
		(e) => e.entryId === entryId,
		(ref) => {
			const { rowKeys } = getThreadStore(threadId).getState();
			uiStore.getState().openRunReview(threadId, {
				// 与整轮折叠的 `fold.key`（回合首行的行键）相同，芯片据此认出打开的是自己这一轮
				key: ref ? (rowKeys[ref.seq] ?? `e${ref.seq}`) : entryId,
				turn: ref?.turn,
				startedAt: ref?.startedAt,
				cwd,
				run,
				compare: true,
				...(file ? { file } : {}),
				...(dialog ? { dialog } : {}),
				...(undo && ref?.turn ? { undo: [ref.turn] } : {}),
			});
		},
	);
}

/** 回合「⋯」菜单里的「完整对比」（给 `TurnMenuContext`）；对话没有 orb 或 orb 没有 Git 时为 null。 */
export function useTurnReviewMenu(
	threadId: string,
	panel: boolean,
): ((turn: TurnMenuTurn) => MenuItem[]) | null {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const supported = hasSnapshots(orb);
	const readOnly = orb?.kind === "runner" || orb?.coordinator === true;
	const { dialog } = useRunReviewHost(threadId, panel);
	// 还没结束的一轮没有收拍，不给入口
	const open = useThread(threadId, runningTail);
	return useMemo(
		() =>
			supported
				? (turn) =>
						turn.entryId === open
							? []
							: [
									{
										key: "turnCompare",
										icon: "diff",
										label: t("runReview.compare.toggle"),
										onSelect: () => openTurnCompare(threadId, turn, dialog),
									},
									...(readOnly
										? []
										: [
												{
													key: "turnUndo",
													icon: "undo" as const,
													label: t("turnUndo.menu"),
													onSelect: () =>
														openTurnCompare(threadId, turn, dialog, {
															undo: true,
														}),
												},
											]),
								]
				: null,
		[supported, readOnly, threadId, dialog, open, t],
	);
}

export type Unavailable =
	| GitSnapshotReason
	| "no_turn"
	| "not_ready"
	| "outdated";

/** 重新请求可能有结果的原因；其余是这一轮的定局。 */
const RETRYABLE: Partial<Record<Unavailable, true>> = {
	incomplete: true,
	git_error: true,
	not_ready: true,
};

export interface SnapshotRepo {
	/** 关联仓库的挂载名；缺省 = 主仓库 */
	mount?: string;
	label: string;
	/** 可用时的文件；加载中为 null */
	files: GitFileChange[] | null;
	/** `files` 里 agent 自己写过的，含在命令里写的；旧环境没有 */
	byAgent?: readonly string[];
	truncated: boolean;
	/** 不可用的原因（已翻译） */
	unavailable?: string;
	/** 同上，未翻译；请求本身出错时没有 */
	code?: Unavailable;
	/** 重新请求可能有结果 */
	retryable?: boolean;
}

export interface TurnSnapshot {
	/** 对话没有 orb / Git 时为假：不显示完整对比 */
	supported: boolean;
	/** `ready`：至少一个仓库可用；`unavailable`：全部不可用 */
	status: "loading" | "ready" | "unavailable";
	repos: SnapshotRepo[];
	/** 全部不可用时给主仓库的原因 */
	reason?: string;
	refreshing: boolean;
	refresh(): void;
	/** 单文件的首尾 diff */
	load(
		repo: SnapshotRepo,
		file: GitFileChange,
		signal: AbortSignal,
		context: number | undefined,
	): Promise<GitFileDiff>;
	/** 单文件 diff 的请求对象（不含回合） */
	target(repo: SnapshotRepo): GitRepo | null;
}

/** 请求出错时对应的原因；不是已知情况时为 null（按错误本身显示）。 */
function errorReason(e: unknown): Unavailable | null {
	if (isOrbdOutdated(e) || (e instanceof ApiError && e.code === "orb_too_old"))
		return "outdated";
	return e instanceof ApiError && e.code === "orb_not_ready"
		? "not_ready"
		: null;
}

function reasonText(reason: Unavailable, t: TFunction): string {
	return t(`runReview.compare.reason.${reason}`);
}

/** 一次活动（可能好几轮）里单个文件的首尾 diff；不唤醒环境，取不到时抛出写好的原因。 */
export async function loadRangeDiff(
	range: { from: string; to: string },
	target: GitRepo,
	file: Pick<GitFileChange, "path" | "oldPath">,
	signal: AbortSignal,
	t: TFunction,
): Promise<GitFileDiff> {
	const r = await getSnapshotDiff(
		range.to,
		target,
		file,
		signal,
		undefined,
		range.from === range.to ? undefined : range.from,
	).catch((e: unknown) => {
		const reason = errorReason(e);
		throw reason === "not_ready"
			? new Error(t("inbox.done.asleep"))
			: reason
				? new Error(reasonText(reason, t))
				: e;
	});
	if (!r.available || !r.diff)
		throw new Error(reasonText(r.reason ?? "missing", t));
	return r.diff;
}

/** 等结束快照拍完的询问间隔；通常不到一秒就好，头两次问得勤一点。 */
export const SNAPSHOT_POLL_MS = 3000;
const SNAPSHOT_FIRST_POLL_MS = 700;
/** 最多自动问几次：有的回合没有起始快照，永远等不到；之后仍可手动刷新。 */
const SNAPSHOT_POLLS = 40;

/** 某一轮在某个仓库里的快照请求；单文件的在后面接路径，回合重新收拍时一起作废。 */
export function snapshotKey(
	orbId: string | undefined,
	threadId: string,
	mount: string | undefined,
	turn: string | undefined,
): readonly unknown[] {
	return ["git-snapshot", orbId, threadId, turn, mount ?? null];
}

/** `recorded`：环境里记着这一轮改动的仓库。撤回按它来，所以线程上没挂着的也要取，数字才对得上。 */
export function useTurnSnapshot(
	threadId: string,
	turn: string | undefined,
	recorded?: readonly { mount?: string; files: number }[],
): TurnSnapshot {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const supported = hasSnapshots(orb);
	const orbId = orb?.id;
	const linked = useIndex((s) => s.threads[threadId]?.linkedRepos);
	const mounts = useMemo<(string | undefined)[]>(
		() => [
			undefined,
			...[
				...new Set([
					...(linked ?? [])
						.filter((r) => r.state === "ready")
						.map((r) => r.mountName),
					...(recorded ?? []).flatMap((r) =>
						r.mount && r.files > 0 ? [r.mount] : [],
					),
				]),
			].sort((a, b) => a.localeCompare(b)),
		],
		[linked, recorded],
	);
	const enabled = supported && orbId !== undefined && turn !== undefined;
	const queries = useQueries({
		queries: mounts.map((mount) => ({
			queryKey: snapshotKey(orbId, threadId, mount, turn),
			queryFn: ({ signal }: { signal: AbortSignal }) =>
				getSnapshotDiff(
					turn as string,
					{ orbId: orbId as string, threadId, mount },
					undefined,
					signal,
				),
			enabled,
			retry: false,
			// 结束快照还没拍完（刚跑完或仍在跑）：开着回看时自己接着问；标签页在后台时不问
			refetchInterval: (q: {
				state: {
					data?: { reason?: GitSnapshotReason };
					dataUpdateCount: number;
				};
			}) =>
				q.state.data?.reason === "incomplete" &&
				q.state.dataUpdateCount <= SNAPSHOT_POLLS
					? q.state.dataUpdateCount <= 2
						? SNAPSHOT_FIRST_POLL_MS
						: SNAPSHOT_POLL_MS
					: false,
			// 收拍后的快照不再变；不可用的每次打开都重新问
			staleTime: (q: { state: { data?: { available: boolean } } }) =>
				q.state.data?.available ? Number.POSITIVE_INFINITY : 0,
		})),
	});

	const repos = mounts.map((mount, i): SnapshotRepo => {
		const q = queries[i];
		const repo = { mount, label: reviewRepoLabel({ mount }) };
		const fail = (reason: Unavailable | null): SnapshotRepo => ({
			...repo,
			files: null,
			truncated: false,
			unavailable:
				reason === null ? describeError(q?.error, t) : reasonText(reason, t),
			...(reason ? { code: reason } : {}),
			retryable: reason === null || RETRYABLE[reason] === true,
		});
		if (turn === undefined) return fail("no_turn");
		if (q?.error) return fail(errorReason(q.error));
		if (q?.data && !q.data.available) return fail(q.data.reason ?? "missing");
		return {
			...repo,
			files: q?.data?.files ?? null,
			byAgent: q?.data?.byAgent,
			truncated: q?.data?.truncated ?? false,
		};
	});
	const status = repos.some((r) => r.files !== null)
		? "ready"
		: repos.every((r) => r.unavailable !== undefined)
			? "unavailable"
			: "loading";
	const target = (repo: SnapshotRepo): GitRepo | null =>
		orbId === undefined ? null : { orbId, threadId, mount: repo.mount };
	return {
		supported,
		status,
		repos,
		reason: status === "unavailable" ? repos[0]?.unavailable : undefined,
		refreshing: queries.some((q) => q.isFetching),
		refresh: () => {
			for (const q of queries) if (!q.data?.available) void q.refetch();
		},
		target,
		load: async (repo, file, signal, context) => {
			const r = await getSnapshotDiff(
				turn as string,
				target(repo) as GitRepo,
				file,
				signal,
				context,
			);
			// 列表之后快照被清理等：说明原因，不退回当前工作区的 diff
			if (!r.available || !r.diff)
				throw new Error(reasonText(r.reason ?? "missing", t));
			return r.diff;
		},
	};
}
