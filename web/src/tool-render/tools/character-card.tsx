/** 制作角色的卡片（`make_character`、`change_character`）：直出，不套工具卡外壳、不随批次开合。 */
import type { ReactNode } from "react";
import { CharacterCard } from "../../components/character/CharacterCard";
import { VIEW_SHELL, VIEW_TITLE } from "../../components/view/shell";
import type { ToolInlineProps, ToolRenderer, ToolRenderProps } from "../types";
import { detailsRecord, str } from "../util";
import { ViewFailed } from "./render-view";

const titleOf = (args: Record<string, unknown>) =>
	(str(args.title) ?? str(args.name))?.trim() ?? "";

function Summary({ args }: ToolRenderProps): ReactNode {
	const title = titleOf(args);
	return title ? <span className="tv-muted">{title}</span> : null;
}

function Inline(p: ToolInlineProps): ReactNode {
	if (p.result?.isError) return <ViewFailed p={p} />;
	const title = titleOf(p.liveArgs ?? p.args);
	const jobId = str(detailsRecord(p.result)?.characterJob);
	return (
		<div
			ref={p.rootRef}
			data-testid="character-call"
			data-view-call={p.toolCallId}
			className="min-w-0"
		>
			{/* 只读页（公开分享）取不到进度与图片，只留名字 */}
			{jobId && p.host?.libraryFileUrl ? (
				<CharacterCard jobId={jobId} title={title} />
			) : (
				<div className={`${VIEW_SHELL} max-w-[26rem]`}>
					<h3 className={VIEW_TITLE}>{title}</h3>
				</div>
			)}
		</div>
	);
}

export const characterCardRenderer: ToolRenderer = { Summary, Inline };
