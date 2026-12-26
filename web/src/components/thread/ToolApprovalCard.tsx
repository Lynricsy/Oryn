/**
 * 工具审批（Core 的 `Allow tool: …` select）的卡面：先写要紧的后果，再给原文，底栏是拒绝与批准（`ApprovalFooter`）。
 * 内容与轻重见 `lib/tool-approval.ts`；完整参数按 `toolCallId` 从对话里取，取不到又被截断的只能拒绝。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type ApprovalCall,
	foldSource,
	grantOf,
	parseToolApproval,
	sessionSubject,
	type ToolApproval,
} from "../../lib/tool-approval";
import type { ExtensionUiRequest } from "../../omp/types";
import { useThread } from "../../state/stores";
import { messageOf } from "../../state/thread-reducer";
import { CommandLine, ShowAllLines } from "../../tool-render/parts";
import "../../tool-render/tool-render.css";
import { editRenderer } from "../../tool-render/tools/edit";
import { mcpOrigin } from "../../tool-render/tools/xdev";
import { isRecord } from "../../tool-render/util";
import { CardScroll } from "../ui/CardScroll";
import { Icon, type IconName } from "../ui/icons";
import { Button } from "../ui/primitives";
import { ApprovalFooter } from "./ApprovalFooter";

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

/** 按审批帧的 `toolCallId` 从对话里取那次调用；参数以助手消息里的为准，运行帧补意图。 */
export function useApprovalCall(
	threadId: string,
	req: ExtensionUiRequest,
): ApprovalCall | undefined {
	const id =
		"toolCallId" in req && typeof req.toolCallId === "string"
			? req.toolCallId
			: undefined;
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

/** MCP 工具写成「server / tool」，与工具卡头部一致。 */
export function toolLabel(name: string): string {
	const mcp = mcpOrigin(name, undefined);
	return mcp ? `${mcp.server} / ${mcp.tool}` : name;
}

export function baseName(path: string): string {
	return path.split("/").filter(Boolean).at(-1) ?? path;
}

/** 卡片标题：「Sonnet 想运行一条命令」；不知道是谁时写「agent」。 */
export function approvalTitle(
	a: ToolApproval,
	t: TFunction,
	name?: string,
): string {
	const who = name ?? t("ui.approval.agent");
	const [first] = a.paths;
	switch (a.kind) {
		case "command":
			return t("ui.approval.title.command", { who });
		case "code":
			return t("ui.approval.title.code", { who });
		case "edit":
			return a.paths.length === 1 && first
				? t("ui.approval.title.edit", { who, name: baseName(first) })
				: a.paths.length === 0
					? t("ui.approval.title.editUnknown", { who })
					: t("ui.approval.title.edits", { who, count: a.paths.length });
		case "read":
			return a.tool === "read" && first
				? t("ui.approval.title.read", { who, name: baseName(first) })
				: t("ui.approval.title.search", { who });
		default:
			return t("ui.approval.title.tool", {
				who,
				name: toolLabel(a.tool),
			});
	}
}

const plain = (v: unknown): string =>
	typeof v === "string" ? v : JSON.stringify(v, null, 1);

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
	const [whole, setWhole] = useState(false);
	const folded = useMemo(
		() => (a.source ? foldSource(a.source.text) : null),
		[a.source],
	);
	const rest = useMemo(() => foldSource(a.detail), [a.detail]);
	const longEdit = useMemo(
		() =>
			a.edit !== undefined &&
			foldSource(Object.values(a.edit).map(plain).join("\n")).hidden > 0,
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
					{text !== undefined && (
						// `.tv-card` 只为提供命令行的配色变量
						<div
							className="tv-card"
							style={{ border: 0, background: "transparent" }}
						>
							{a.source?.lang === "bash" ? (
								<div className="rounded-lg bg-inset px-3 py-2.5">
									<CommandLine command={text} />
								</div>
							) : (
								<pre className={PRE}>{text}</pre>
							)}
						</div>
					)}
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
								<EditInput name={a.tool} args={a.edit} />
							</ShowAllLines>
						</div>
					)}
					{detail && <pre className={PRE}>{detail}</pre>}
					{a.truncated && (
						<p
							data-approval-truncated=""
							className="m-0 flex items-start gap-1.5 text-warn-ink text-xs"
						>
							<Icon
								name="alert"
								size={13}
								aria-hidden
								className="mt-px shrink-0"
							/>
							<span>{t("ui.approval.truncated")}</span>
						</p>
					)}
				</div>
			</CardScroll>
			<ApprovalFooter
				// 展开全文后按钮变成批准，重新计防误触的时间
				armKey={unread ? `${id}:unread` : id}
				said={said}
				level={a.level}
				approve={t(run ? "ui.approval.run" : "ui.approval.allow")}
				sure={t(run ? "ui.approval.sureRun" : "ui.approval.sureAllow")}
				onApprove={() => answer(a.approve)}
				onDeny={(said) => answer(a.deny, said)}
				note={note}
				blocked={a.truncated}
				instead={
					unread ? (
						<Button
							className="pointer-coarse:h-11"
							onClick={() => setWhole(true)}
						>
							{t("ui.approval.readAll")}
						</Button>
					) : undefined
				}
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
