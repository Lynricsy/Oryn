/**
 * 后台任务的 React 入口：`get_jobs` 快照的查询与轮询、合成后的任务列表（`state/jobs.ts`）。
 *
 * 快照与 `/jobs` 报告对话框共用一个查询 key；有运行中的任务时每 2 秒轮询，转录里有任务启动或结束时立刻重取。
 * 合成结果按线程缓存一份：同一帧里多张工具卡、面板与对话框读到的是同一个对象，不各算一遍。
 */
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import type { StoreApi } from "zustand";
import { realtime } from "../../realtime/socket";
import {
	type JobsSnapshot,
	type JobView,
	jobKeyOfEntry,
	jobsSignature,
	mergeJobs,
	type ThreadJobs,
} from "../../state/jobs";
import {
	agentGone,
	agentQueryable,
	getThreadStore,
	type ThreadStore,
	useThread,
} from "../../state/stores";
import { uiStore } from "../../state/ui";
import { JOBS_POLL_MS, jobsRunning } from "./reports/JobsReport";

const JOBS_FRAME = { type: "get_jobs" } as const;

/** 进程已结束时的快照：当前且为空，`mergeJobs` 据此把转录里仍记为运行中的任务判为已结束。 */
const NO_JOBS: JobsSnapshot = { jobs: [] };

/** 每份快照请求发出时转录里的任务指纹：快照取到时转录已经见过的任务，快照没列出才能判为已结束。 */
const snapshotSigs = new WeakMap<JobsSnapshot, string>();

/**
 * `get_jobs` 快照：agent 可查询时取；有运行中的任务时轮询；转录里的任务集合变化或 `activityRev` 递增时重取。
 * agent 进程确定不在、或快照取自已结束的进程时作废，按「进程没了，任务都结束了」给出空的当前快照。
 */
export function useJobsSnapshot(threadId: string): {
	data: JobsSnapshot | undefined;
	current: boolean;
} {
	const ready = useThread(threadId, agentQueryable);
	const gone = useThread(threadId, agentGone);
	const procEndedAt = useThread(threadId, (s) => s.procEndedAt);
	const rev = useThread(threadId, (s) => s.activityRev);
	const sig = useThread(threadId, (s) => jobsSignature(s.entries));
	const q = useQuery({
		queryKey: ["rpc", threadId, JOBS_FRAME],
		enabled: ready,
		retry: false,
		staleTime: 15_000,
		refetchOnWindowFocus: false,
		// 指纹按数据对象记：结构共享会把内容相同的新快照换回旧对象（带着旧指纹）
		structuralSharing: false,
		refetchInterval: (query) =>
			jobsRunning(query.state.data as JobsSnapshot | undefined)
				? JOBS_POLL_MS
				: false,
		queryFn: async () => {
			const at = jobsSignature(getThreadStore(threadId).getState().entries);
			const data = (await realtime.cmd(threadId, JOBS_FRAME)) as JobsSnapshot;
			snapshotSigs.set(data, at);
			return data;
		},
	});
	const { refetch } = q;
	const seen = useRef(sig);
	useEffect(() => {
		if (seen.current === sig) return;
		seen.current = sig;
		// 多个订阅者同时看到变化：并入在途请求，不互相取消
		if (ready) void refetch({ cancelRefetch: false });
	}, [sig, ready, refetch]);
	const seenRev = useRef(rev);
	useEffect(() => {
		if (seenRev.current === rev) return;
		seenRev.current = rev;
		if (ready) void refetch({ cancelRefetch: false });
	}, [rev, ready, refetch]);
	if (gone || (procEndedAt > 0 && q.dataUpdatedAt <= procEndedAt))
		return { data: NO_JOBS, current: true };
	return {
		data: q.data,
		current: q.data !== undefined && snapshotSigs.get(q.data) === sig,
	};
}

interface MergeSlot {
	entries: unknown;
	liveTools: unknown;
	snapshot: unknown;
	current: boolean;
	out: ThreadJobs;
}

/**
 * 每个线程最近一次的合成结果（同一帧多处读取拿到同一个对象）。以线程 store 为键：store 被 LRU 淘汰或丢弃后，
 * 槽位连同它持有的转录随之可回收，不比 store 活得更久（WH2-05）。
 */
const mergeSlots = new WeakMap<StoreApi<ThreadStore>, MergeSlot>();

/** 线程合成后的后台任务。 */
export function useThreadJobs(threadId: string): ThreadJobs {
	const entries = useThread(threadId, (s) => s.entries);
	const liveTools = useThread(threadId, (s) => s.liveTools);
	const { data, current } = useJobsSnapshot(threadId);
	const store = getThreadStore(threadId);
	const slot = mergeSlots.get(store);
	if (
		slot &&
		slot.entries === entries &&
		slot.liveTools === liveTools &&
		slot.snapshot === data &&
		slot.current === current
	)
		return slot.out;
	const out = mergeJobs(entries, liveTools, data, current);
	mergeSlots.set(store, {
		entries,
		liveTools,
		snapshot: data,
		current,
		out,
	});
	return out;
}

/** 按对话框参数找任务：指定 key 时取那一次，否则取同 id 最近的一次。 */
export function findJob(
	jobs: ThreadJobs,
	id: string,
	key?: string,
): JobView | undefined {
	if (key) {
		const hit = jobs.byKey.get(key);
		if (hit) return hit;
	}
	return jobs.jobs.findLast((j) => j.id === id);
}

/** 打开后台任务详情对话框。给了 `key` 就原样带上（第一次运行的 key 就是 id，也不能丢，否则落到同 id 最近的一次）。 */
export function openJob(id: string, key?: string) {
	uiStore.getState().open(key ? { kind: "job", id, key } : { kind: "job", id });
}

/** 从转录事件条目（交付 / 提醒）打开它报告的那次运行；查不到归属（在途消息）时取同 id 最近的一次。 */
export function openJobOfEntry(
	threadId: string,
	id: string,
	entryId: string | undefined,
) {
	const entries = getThreadStore(threadId).getState().entries;
	openJob(id, entryId ? jobKeyOfEntry(entries, entryId, id) : undefined);
}
