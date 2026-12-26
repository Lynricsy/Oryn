/** 这条对话现在在做什么：输入框上方的状态行与页头共用一套判定。 */
import type { ParseKeys, TFunction } from "i18next";
import type { Orb } from "../../api/client";
import { useOwnerQuestions } from "../../api/owner-question-queries";
import { orbStatus } from "../../lib/orb-status";
import { isThreadBusy } from "../../state/actions";
import { useAutoContinuing, useStopping } from "../../state/stop-run";
import { useThread } from "../../state/stores";
import {
	type SubagentRow,
	subagentRows,
	subagentVisualState,
} from "../../state/subagent-tree";
import {
	dockPendingUi,
	type SubagentLive,
	type ThreadViewState,
} from "../../state/thread-reducer";

export type RunStatus =
	| "waiting"
	| "stopping"
	| "retrying"
	| "working"
	| "background";

export interface AgentRow {
	row: SubagentRow;
	failed: boolean;
	/** 本页收到它最后一帧的时刻；快照重放出来的缺失 */
	updatedAt?: number;
}

const rowsCache = new WeakMap<object, readonly AgentRow[]>();

/** 在跑的与失败的子 agent，失败的在前。只看实时状态，不向 agent 要快照。 */
export function activeAgents(
	subs: Readonly<Record<string, SubagentLive>>,
): readonly AgentRow[] {
	let out = rowsCache.get(subs);
	if (!out) {
		const live = Object.values(subs).flatMap((s) =>
			s.id ? [{ ...s, id: s.id }] : [],
		);
		const seenAt = new Map(live.map((s) => [s.id, s.updatedAt]));
		const rows = subagentRows(live, [], []).flatMap((row): AgentRow[] => {
			const state = subagentVisualState(row);
			const failed = state === "failed";
			return failed || state === "running" || state === "pending"
				? [{ row, failed, updatedAt: seenAt.get(row.id) }]
				: [];
		});
		out = rows.sort((a, b) => Number(b.failed) - Number(a.failed));
		rowsCache.set(subs, out);
	}
	return out;
}

export function useRunStatus(threadId: string): RunStatus | null {
	const waiting = useThread(
		threadId,
		(s) => dockPendingUi(s).length > 0 || s.planProposal !== null,
	);
	const asked = useOwnerQuestions().some((q) => q.threadId === threadId);
	const stopping = useStopping(threadId);
	const retrying = useThread(threadId, (s) => s.retry !== null);
	const busy = useThread(threadId, (s) => s.running);
	const settling = useThread(threadId, isThreadBusy);
	const soon = useAutoContinuing(threadId);
	const gone = useThread(
		threadId,
		(s) => s.agentStatus === "exited" || s.thread?.state === "provisioning",
	);
	const background = useThread(threadId, (s) =>
		activeAgents(s.subagents).some((x) => !x.failed),
	);
	if (waiting || asked) return "waiting";
	if (gone) return null;
	if (stopping) return "stopping";
	if (retrying) return "retrying";
	if (busy || soon) return "working";
	if (background) return "background";
	// 回合刚结束、线程还没静下来：可能有后台命令没跑完，照旧算在工作
	return settling ? "working" : null;
}

/** 模型多久没有回应才说明在等什么：有些模型本来就要想很久，短的停顿不提。 */
export const SILENT_AFTER = 30_000;

/**
 * 正在等模型开口时，从哪一刻等起；不是在等模型（有工具在跑、已经有输出、在重试或压缩、断着线）时为 null。
 * 起点取最后一条消息的时刻，重开页面也对得上。
 */
export function modelWaitSince(s: ThreadViewState): number | null {
	if (!s.running || s.thread?.state !== "working" || s.agentStatus !== "ready")
		return null;
	if (s.retry || s.compaction) return null;
	const live = s.liveMessage;
	if (live && !live.ended) {
		const content = live.message.content;
		if (live.role !== "assistant" || (Array.isArray(content) && content.length))
			return null;
	}
	// 后台任务的进度也在 liveTools 里，只有真正在跑的调用才进次序表
	if (s.liveToolOrder.some((id) => !s.liveTools[id]?.ended)) return null;
	// 从活动分支的末端往回找：最新的条目可能是子 agent 的。刚压缩完就从压缩算起
	let id = s.leafEntryId;
	for (let i = s.entries.length - 1; id && i >= 0; i--) {
		const e = s.entries[i];
		if (e?.entryId !== id) continue;
		if (e.type === "compaction") return e.ts ?? null;
		if (e.type !== "message") {
			id = e.parentId;
			continue;
		}
		const m = e.payload.message as { role?: unknown } | undefined;
		// 停在助手消息上：它要的工具还没开始跑，或在等后台任务
		return m?.role === "assistant" ? null : (e.ts ?? null);
	}
	return null;
}

const HEADER_KEY = {
	waiting: "statusLine.waiting",
	stopping: "statusLine.stopping",
	retrying: "statusLine.retryingShort",
	working: "statusLine.working",
	background: "statusLine.backgroundShort",
} as const satisfies Record<RunStatus, ParseKeys>;

/** 页头写什么：机器没就绪或环境失败时写机器；就绪时有事写事，空闲才写「环境就绪」。 */
export function headerStatus(
	orb: Orb,
	run: RunStatus | null,
	t: TFunction,
): { failed: boolean; label: string } {
	const env = orbStatus(orb, t);
	if (env.failed || orb.state !== "ready") return env;
	return {
		failed: false,
		label: t(run ? HEADER_KEY[run] : "statusLine.envReady"),
	};
}
