import { type ReactNode, useContext } from "react";
import { useThread } from "../../state/stores";
import {
	type SubagentSource,
	subagentProgress,
	subagentTiming,
	subagentVisualState,
} from "../../state/subagent-tree";
import type { AgentElapsedProps } from "../../tool-render/types";
import { useSubagentSnapshots } from "../thread/subagent-snapshots";
import { TranscriptContext } from "./context";
import { SubagentTime } from "./SubagentReadout";

/**
 * task 工具卡里运行中一行的时长（`ToolRenderHost.AgentElapsed`）。卡片自己的进度帧不够用：后台任务的帧里
 * `durationMs` 一直是 0，也没有收到时刻，所以取线程里同一个子 agent 的实时状态。别的调用派出的同名子 agent 不算。
 */
export function AgentElapsed({ id, toolCallId }: AgentElapsedProps): ReactNode {
	const threadId = useContext(TranscriptContext)?.threadId ?? "";
	const live = useThread(threadId, (s) => s.subagents[id]);
	if (
		!live ||
		(toolCallId &&
			live.parentToolCallId &&
			live.parentToolCallId !== toolCallId)
	)
		return null;
	const source: SubagentSource = { ...live, id };
	const running =
		subagentVisualState({
			status: live.status ?? "",
			progress: subagentProgress(live.progress),
		}) === "running";
	// 页面刷新后重放的帧不带时刻，要向 agent 要一份快照；收到过实时帧的不必查
	return running && live.startedAt === undefined ? (
		<SnapshotElapsed threadId={threadId} live={source} />
	) : (
		<SubagentTime running={running} timing={subagentTiming(source)} />
	);
}

function SnapshotElapsed({
	threadId,
	live,
}: {
	threadId: string;
	live: SubagentSource;
}): ReactNode {
	const snapshot = useSubagentSnapshots(threadId)?.find(
		(s) => s.id === live.id,
	);
	return <SubagentTime running timing={subagentTiming(live, snapshot)} />;
}
