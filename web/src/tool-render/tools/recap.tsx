/**
 * 每日回顾（M54）的 `post_recap`：直出成回顾卡（`components/transcript/RecapCard`），不套工具卡外壳。
 * 回顾卡在渲染时才取用（转录模块之间有环引用，注册表求值时不碰它）。
 */
import type { ReactNode } from "react";
import { RecapCard } from "../../components/transcript/RecapCard";
import { normalizeRecap } from "../../lib/recap";
import type { ToolInlineProps, ToolRenderer, ToolRenderProps } from "../types";

/** 头部摘要（直出时不显示；其它列出工具调用的地方用）：导语。 */
function Summary({ args }: ToolRenderProps): ReactNode {
	const { headline } = normalizeRecap(args);
	return headline ? <span className="tv-muted">{headline}</span> : null;
}

function Inline(p: ToolInlineProps): ReactNode {
	return <RecapCard {...p} />;
}

export const recapRenderer: ToolRenderer = { Summary, Inline };
