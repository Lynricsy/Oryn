/**
 * 工具审批（Core 的 `Allow tool: …` select）的卡面：先写要紧的后果，再给原文，底栏是拒绝与批准（`ApprovalFooter`）。
 * 内容与轻重见 `lib/tool-approval.ts`；完整参数按 `toolCallId` 从对话里取，取不到又被截断的只能拒绝。
 */
import { createContext, type ReactNode, use, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useHighlighted } from "../../lib/highlight";
import {
	type ApprovalCall,
	foldSource,
	grantOf,
	parseToolApproval,
	sessionSubject,
	type ToolApproval,
	textOf,
} from "../../lib/tool-approval";
import type { ExtensionUiRequest } from "../../omp/types";
import { useThread } from "../../state/stores";
import { messageOf } from "../../state/thread-reducer";
import { ShowAllLines } from "../../tool-render/parts";
import "../../tool-render/tool-render.css";
import { editRenderer } from "../../tool-render/tools/edit";
import { isRecord, languageFromPath } from "../../tool-render/util";
import { CardScroll } from "../ui/CardScroll";
import type { IconName } from "../ui/icons";
import { ApprovalFooter, OutsideContext } from "./ApprovalFooter";
import { Incomplete } from "./ApprovalParams";
import { toolLabel } from "./approval-title";
import { ShellCommand } from "./ShellCommand";
import { WorkspaceDeletionNote } from "./WorkspaceDeletionNote";

const KIND_ICON: Record<ToolApproval["kind"], IconName> = {
	command: "terminal",
	code: "code",
	edit: "edit",
	read: "fileText",
	mcp: "wrench",
	other: "wrench",
};

export function approvalIcon(a: ToolApproval): IconName {
	return KIND_ICON[a.kind];
}

const NO_CALL = undefined;

/** 审批帧对应的那次工具调用；旧 Core 不带。 */
export function callIdOf(req: ExtensionUiRequest): string | undefined {
	return "toolCallId" in req && typeof req.toolCallId === "string"
		? req.toolCallId
		: undefined;
}

/** 按审批帧的 `toolCallId` 从对话里取那次调用；参数以助手消息里的为准，运行帧补意图。 */
export function useApprovalCall(
	threadId: string,
	req: ExtensionUiRequest,
): ApprovalCall | undefined {
	const id = callIdOf(req);
	const live = useThread(threadId, (s) => (id ? s.liveTools[id] : NO_CALL));
	const block = useThread(threadId, (s) => {
		if (!id) return NO_CALL;
		for (let i = s.entries.length - 1; i >= 0; i--) {
			const entry = s.entries[i];
			const content = entry && messageOf(entry)?.content;
			if (!Array.isArray(content)) continue;
			const hit = content.find(
				(b) => isRecord(b) && b.type === "toolCall" && b.id === id,
			);
			if (hit) return hit as Record<string, unknown>;
		}
		return NO_CALL;
	});
	return useMemo(() => {
		if (!live && !block) return undefined;
		const intent = block?.intent ?? live?.intent;
		return {
			name:
				typeof block?.name === "string" ? block.name : (live?.toolName ?? ""),
			args: block?.arguments ?? live?.args,
			intent: typeof intent === "string" && intent ? intent : undefined,
		};
	}, [live, block]);
}

export function useToolApproval(
	threadId: string,
	req: ExtensionUiRequest,
): ToolApproval | null {
	const call = useApprovalCall(threadId, req);
	return useMemo(() => parseToolApproval(req, call), [req, call]);
}

const PRE =
	"m-0 whitespace-pre-wrap rounded-lg bg-inset px-3 py-2.5 font-mono text-2xs text-fg leading-relaxed [overflow-wrap:anywhere]";

function Why({ why }: { why: NonNullable<ToolApproval["why"]> }): ReactNode {
	const { t } = useTranslation();
	const text =
		why.code === "critical"
			? t("ui.approval.why.critical")
			: t(`ui.approval.why.${why.code}`, { text: why.text });
	return (
		<p
			data-approval-why={why.code}
			className={`m-0 break-words leading-relaxed ${why.code === "critical" || why.code === "folder" ? "text-fg text-sm" : "text-muted text-xs"}`}
		>
			{text}
		</p>
	);
}

/** 要执行的命令、代码，或要写进文件的内容；`shown` 是眼下露出来的前一段。 */
function Source({
	approval: { source, paths },
	shown,
}: {
	approval: ToolApproval;
	shown: string;
}): ReactNode {
	const command = source?.lang === "bash";
	const [path = ""] = paths;
	const html = useHighlighted(
		command ? "" : shown,
		command ? null : (source?.lang ?? languageFromPath(path)),
	);
	if (source && command)
		return (
			<div className="rounded-lg bg-inset px-3 py-2.5">
				<ShellCommand command={source.text} shown={shown.length} />
			</div>
		);
	return html === null ? (
		<pre className={PRE}>{shown}</pre>
	) : (
		<pre
			className={PRE}
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 内容由 highlight.js 转义过
			dangerouslySetInnerHTML={{ __html: html }}
		/>
	);
}

/** 几件一起等时各件写了一半的说明（请求 id → 文字）：换到别的件再回来还在。 */
export const NoteDraftsContext = createContext<Map<string, string> | null>(
	null,
);

export function ToolApprovalBody({
	id,
	approval: a,
	answer,
	note = true,
	said,
}: {
	/** 请求的 id */
	id: string;
	approval: ToolApproval;
	answer: (value: string, note?: string) => void;
	/** 能不能附说明拒绝 */
	note?: boolean;
	/** 上次没送到的说明 */
	said?: string;
}): ReactNode {
	const { t } = useTranslation();
	const notes = use(NoteDraftsContext);
	const outside = use(OutsideContext) !== null;
	const blocked = a.truncated && !outside;
	const [whole, setWhole] = useState(false);
	const folded = useMemo(
		() => (a.source ? foldSource(a.source.text) : null),
		[a.source],
	);
	const rest = useMemo(() => foldSource(a.detail), [a.detail]);
	const longEdit = useMemo(
		() => a.edit !== undefined && foldSource(textOf(a.edit)).hidden > 0,
		[a.edit],
	);
	const hidden = whole ? 0 : (folded?.hidden ?? 0) + rest.hidden;
	const text = whole ? a.source?.text : folded?.shown;
	const detail = whole ? a.detail : rest.shown;
	const unread = hidden > 0 || (longEdit && !whole);
	const run = a.kind === "command" || a.kind === "code";
	const EditInput = editRenderer.Input;
	return (
		<div // 列表比这一件高时底栏贴在卡底
			data-testid="tool-approval"
			className="flex min-h-0 flex-1 flex-col justify-between gap-3"
		>
			<CardScroll inset>
				<div className="flex flex-col gap-2.5">
					{a.wipe && <WorkspaceDeletionNote wipe={a.wipe} />}
					{a.why && <Why why={a.why} />}
					{a.paths.length > 0 && !a.edit && (
						<ul className="m-0 flex list-none flex-col gap-0.5 p-0 font-mono text-fg text-xs">
							{a.paths.map((p) => (
								<li key={p} className="[overflow-wrap:anywhere]">
									{p}
								</li>
							))}
						</ul>
					)}
					{text !== undefined && <Source approval={a} shown={text} />}
					{hidden > 0 && (
						<p className="m-0 text-faint text-xs">
							{t("ui.approval.hidden", { count: hidden })}
						</p>
					)}
					{a.edit && EditInput && (
						<div
							className={`tv-card ${longEdit && !whole ? "max-h-40 overflow-hidden [mask-image:linear-gradient(to_bottom,#000_calc(100%-2.5rem),transparent)]" : ""}`}
							style={{ border: 0, background: "transparent" }}
						>
							<ShowAllLines value>
								<EditInput name={a.tool} args={a.edit} plainOps />
							</ShowAllLines>
						</div>
					)}
					{detail && <pre className={PRE}>{detail}</pre>}
					{a.truncated && <Incomplete denyOnly={blocked} inThread />}
				</div>
			</CardScroll>
			<ApprovalFooter
				// 展开全文后按钮变成批准，重新计防误触的时间
				armKey={unread ? `${id}:unread` : id}
				said={notes?.get(id) ?? said}
				onNote={(text) => notes?.set(id, text)}
				level={a.level}
				approve={t(run ? "ui.approval.run" : "ui.approval.allow")}
				sure={t(run ? "ui.approval.sureRun" : "ui.approval.sureAllow")}
				onApprove={() => answer(a.approve)}
				onDeny={(said) => answer(a.deny, said)}
				note={note}
				blocked={blocked}
				onReadAll={unread ? () => setWhole(true) : undefined}
				more={a.more.map((opt) => {
					const subject = sessionSubject(opt);
					const name = subject && toolLabel(subject);
					const grant = name ? null : grantOf(opt);
					const span = grant?.always ? "always" : "session";
					return {
						key: opt,
						label: name
							? t("ui.approval.session")
							: !grant
								? opt
								: grant.what === "folder"
									? t(`ui.approval.grant.${span}Folder`)
									: t(`ui.approval.grant.${span}`),
						scope: name
							? t("ui.approval.sessionScope", { name })
							: grant
								? t(`ui.approval.grant.${span}Scope`, {
										name:
											grant.name ??
											t(
												`ui.approval.grant.${grant.what === "file" ? "file" : "target"}`,
											),
									})
								: opt,
						onConfirm: () => answer(opt),
					};
				})}
			/>
		</div>
	);
}
