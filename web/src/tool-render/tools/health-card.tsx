/**
 * 健康卡片（M57）的 `health_card`：直出，不套工具卡外壳、不随批次开合。没有通过校验时与视图一样只留一行提示。
 */
import { type ReactNode, useMemo } from "react";
import { HealthCard } from "../../components/health/HealthCard";
import { normalizeHealthCard } from "../../lib/health-card";
import type { ToolInlineProps, ToolRenderer, ToolRenderProps } from "../types";
import { str } from "../util";
import { ViewFailed, ViewPending } from "./render-view";

function Summary({ args }: ToolRenderProps): ReactNode {
	const title = str(args.title);
	return title ? <span className="tv-muted">{title}</span> : null;
}

function Inline(p: ToolInlineProps): ReactNode {
	const args = p.liveArgs ?? p.args;
	const card = useMemo(() => normalizeHealthCard(args), [args]);
	if (p.result?.isError) return <ViewFailed p={p} />;
	if (!card)
		return p.result || p.started ? <ViewFailed p={p} /> : <ViewPending p={p} />;
	return (
		<div
			ref={p.rootRef}
			data-testid="health-card"
			data-view-call={p.toolCallId}
			className="min-w-0"
		>
			<HealthCard card={card} />
		</div>
	);
}

export const healthCardRenderer: ToolRenderer = { Summary, Inline };
