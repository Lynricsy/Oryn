/** 向 agent 拉子 agent 快照（`get_subagents`）：派发树（`useSubagentTree`）与 task 工具卡的计时共用同一份缓存。 */
import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import type { ResponseData } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { agentGone, agentQueryable, useThread } from "../../state/stores";

const GET_SUBAGENTS = { type: "get_subagents" } as const;

/**
 * 快照只在 agent 可查询时拉取，每逢 `activityRev` 递增（live.reset、thread.snapshot、agent 就绪、orb 恢复）重取；
 * agent 进程确定不在、或快照取自已结束的进程时作废（undefined）。
 */
export function useSubagentSnapshots(
	threadId: string,
	mode: "load" | "cache" = "load",
) {
	const ready = useThread(threadId, agentQueryable) && mode === "load";
	const gone = useThread(threadId, agentGone);
	const procEndedAt = useThread(threadId, (s) => s.procEndedAt);
	const activityRev = useThread(threadId, (s) => s.activityRev);
	const q = useQuery({
		// 与 `Dialogs.tsx` 的 `useRpc` 同一种 key
		queryKey: ["rpc", threadId, GET_SUBAGENTS],
		enabled: ready,
		retry: false,
		staleTime: 30_000,
		queryFn: () =>
			realtime.cmd(threadId, GET_SUBAGENTS) as Promise<
				ResponseData<"get_subagents">
			>,
	});
	const { refetch } = q;
	const seenRev = useRef(activityRev);
	useEffect(() => {
		if (seenRev.current === activityRev) return;
		seenRev.current = activityRev;
		if (ready) void refetch({ cancelRefetch: false });
	}, [activityRev, ready, refetch]);
	const dead = gone || (procEndedAt > 0 && q.dataUpdatedAt <= procEndedAt);
	return dead ? undefined : q.data?.subagents;
}
