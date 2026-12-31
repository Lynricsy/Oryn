import { type ReactNode, useContext } from "react";
import {
	findCatalogModel,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import { useThread } from "../../state/stores";
import { subagentProgress } from "../../state/subagent-tree";
import type { AgentContextProps } from "../../tool-render/types";
import { useSubagentSnapshots } from "../thread/subagent-snapshots";
import { TranscriptContext } from "./context";
import { SubagentContext } from "./SubagentReadout";

/** 子 agent 上下文占用的圆环 + 百分比，与线程输入框状态行里的同一种读数。 */
export function SubagentContextRing({
	tokens,
	model,
	compactionBoundaries,
}: AgentContextProps): ReactNode {
	const { data } = useModelCatalog();
	return (
		<SubagentContext
			variant="ring"
			tokens={tokens}
			contextWindow={findCatalogModel(data, model)?.contextWindow}
			compactionBoundaries={compactionBoundaries}
		/>
	);
}

/** task 进度通常不含帧外的压缩位置，只从同一次派工、同一模型的实时帧或已有快照补。 */
function TaskContext({
	id,
	toolCallId,
	model,
	tokens,
	contextWindow,
}: AgentContextProps & { id: string; contextWindow: number }): ReactNode {
	const threadId = useContext(TranscriptContext)?.threadId ?? "";
	const live = useThread(threadId, (s) => s.subagents[id]);
	const snapshots = useSubagentSnapshots(threadId, "cache");
	const source = live?.progress ? live : snapshots?.find((s) => s.id === id);
	const progress =
		source && source.parentToolCallId === toolCallId
			? subagentProgress(source.progress, source.compactionBoundaries)
			: undefined;
	return (
		<SubagentContext
			tokens={tokens}
			contextWindow={contextWindow}
			compactionBoundaries={
				progress?.resolvedModel === model
					? progress.compactionBoundaries
					: undefined
			}
		/>
	);
}

/** 子 agent 的上下文占用条：窗口按它实际所用的模型在中央模型目录里查，目录里没有这个模型时不画。 */
export function SubagentModelContext(props: AgentContextProps): ReactNode {
	const { data } = useModelCatalog();
	const { id, tokens, model, compactionBoundaries } = props;
	const contextWindow = findCatalogModel(data, model)?.contextWindow;
	if (!contextWindow) return null;
	if (id && props.toolCallId && compactionBoundaries === undefined)
		return <TaskContext {...props} id={id} contextWindow={contextWindow} />;
	return (
		<SubagentContext
			tokens={tokens}
			contextWindow={contextWindow}
			compactionBoundaries={compactionBoundaries}
		/>
	);
}
