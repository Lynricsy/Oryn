/**
 * 线程页的 fleet（`transcript/fleet.tsx`）：本线程的后台任务（`useThreadJobs`）与子 agent 派发树（`useSubagentTree`）
 * 合成「名字 → 状态」。内容没变时返回同一个对象，轮询换来的新快照不让正文重渲染。
 */
import { useMemo } from "react";
import type { JobStatus } from "../../state/jobs";
import { subagentVisualState } from "../../state/subagent-tree";
import { uiStore } from "../../state/ui";
import type { Fleet, FleetItem, FleetStatus } from "../transcript/fleet";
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

function openItem(name: string, item: FleetItem) {
	if (item.kind === "job") openJob(name);
	else
		uiStore
			.getState()
			.open(
				item.file
					? { kind: "subagent", id: name, file: item.file }
					: { kind: "subagent", id: name },
			);
}

export function useThreadFleet(threadId: string): Fleet {
	const { jobs } = useThreadJobs(threadId);
	const { nodes } = useSubagentTree(threadId);
	const entries: [string, FleetItem][] = [];
	for (const { row } of nodes)
		entries.push([
			row.id,
			{
				kind: "agent",
				status: AGENT_STATUS[subagentVisualState(row)],
				...(row.file ? { file: row.file } : {}),
			},
		]);
	// 同一个 id 复用过时取最近一次运行（列表按启动顺序）
	for (const job of jobs)
		entries.push([job.id, { kind: "job", status: JOB_STATUS[job.status] }]);
	const sig = entries
		.map(
			([name, it]) =>
				`${name}\u0000${it.kind}\u0000${it.status}\u0000${it.file ?? ""}`,
		)
		.join("\u0001");
	// biome-ignore lint/correctness/useExhaustiveDependencies: 按内容签名缓存，entries 每次渲染都是新数组
	return useMemo(() => ({ items: new Map(entries), open: openItem }), [sig]);
}
