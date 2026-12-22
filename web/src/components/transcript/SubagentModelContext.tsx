import type { ReactNode } from "react";
import {
	findCatalogModel,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import type { AgentContextProps } from "../../tool-render/types";
import { SubagentContext } from "./SubagentReadout";

/** 子 agent 的上下文占用条：窗口按它实际所用的模型在中央模型目录里查，目录里没有这个模型时不画。 */
export function SubagentModelContext({
	tokens,
	model,
}: AgentContextProps): ReactNode {
	const { data } = useModelCatalog();
	return (
		<SubagentContext
			tokens={tokens}
			contextWindow={findCatalogModel(data, model)?.contextWindow}
		/>
	);
}
