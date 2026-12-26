import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	findCatalogModel,
	useModelCatalog,
} from "../../api/model-catalog-queries";
import { formatTokens } from "../../lib/format";
import type { AgentContextProps } from "../../tool-render/types";
import { Ring, thresholdTone } from "../ui/data";
import { SubagentContext } from "./SubagentReadout";

/** 子 agent 上下文占用的圆环 + 百分比，与线程输入框状态行里的同一种读数。 */
export function SubagentContextRing({
	tokens,
	model,
}: AgentContextProps): ReactNode {
	const { t } = useTranslation();
	const { data } = useModelCatalog();
	const window = findCatalogModel(data, model)?.contextWindow;
	if (!tokens || !window) return null;
	const pct = Math.min(100, Math.round((tokens / window) * 100));
	const label = t("subagent.context", {
		n: pct,
		used: formatTokens(tokens),
		window: formatTokens(window),
	});
	return (
		<span
			data-testid="subagent-context"
			title={label}
			className="inline-flex h-5 shrink-0 items-center gap-1 tabular-nums"
		>
			<Ring value={pct} size={12} tone={thresholdTone(pct)} label={label} />
			{pct}%
		</span>
	);
}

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
