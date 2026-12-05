/**
 * 线程页的 fleet（`transcript/fleet.tsx`）：本线程的后台任务（`useThreadJobs`）与子 agent 派发树（`useSubagentTree`）
 * 合成「名字 → 各次运行」。同一个任务 id 复用过时每次运行各占一项（带 key 与启动时刻），由提及按回复时间定到其中一次；
 * 任务与子 agent 同名时两边都不当提及。内容没变时返回同一个对象，轮询换来的新快照不让正文重渲染。
 */
import { useMemo } from "react";
import type { JobStatus } from "../../state/jobs";
import { subagentVisualState } from "../../state/subagent-tree";
import { uiStore } from "../../state/ui";
import type {
	Fleet,
	FleetItem,
	FleetRun,
	FleetStatus,
} from "../transcript/fleet";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import { useSubagentTree } from "./Dialogs";
import { openJob, useThreadJobs } from "./jobs-hooks";

const JOB_STATUS: Record<JobStatus, FleetStatus> = {
	running: "running",
	completed: "done",
	failed: "failed",
	cancelled: "stopped",
	ended: "ended",
};

const AGENT_STATUS: Record<AgentVisualState, FleetStatus> = {
	running: "running",
	pending: "queued",
	done: "done",
	failed: "failed",
	aborted: "stopped",
	archived: "ended",
	unknown: "ended",
};

function openRun(name: string, kind: FleetItem["kind"], run: FleetRun) {
	if (kind === "job") openJob(name, run.key);
	else
		uiStore
			.getState()
			.open(
				run.file
					? { kind: "subagent", id: name, file: run.file }
					: { kind: "subagent", id: name },
			);
}

export function useThreadFleet(threadId: string): Fleet {
	const { jobs } = useThreadJobs(threadId);
	const { nodes } = useSubagentTree(threadId);
	const { items, sig } = useMemo(() => {
		const map = new Map<
			string,
			{ kind: FleetItem["kind"]; runs: FleetRun[] }
		>();
		const clashes = new Set<string>();
		const add = (name: string, kind: FleetItem["kind"], run: FleetRun) => {
			const item = map.get(name);
			if (!item) map.set(name, { kind, runs: [run] });
			else if (item.kind !== kind) clashes.add(name);
			else item.runs.push(run);
		};
		for (const { row } of nodes)
			add(row.id, "agent", {
				status: AGENT_STATUS[subagentVisualState(row)],
				...(row.file ? { file: row.file } : {}),
			});
		// 列表按启动顺序：复用的 id 各次运行依次排下
		for (const job of jobs)
			add(job.id, "job", {
				status: JOB_STATUS[job.status],
				key: job.key,
				...(job.startedAt !== undefined ? { startedAt: job.startedAt } : {}),
			});
		for (const name of clashes) map.delete(name);
		return { items: map, sig: map.size === 0 ? "" : JSON.stringify([...map]) };
	}, [jobs, nodes]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: 按内容签名缓存，items 每次渲染都是新对象
	return useMemo(() => ({ items, open: openRun }), [sig]);
}
