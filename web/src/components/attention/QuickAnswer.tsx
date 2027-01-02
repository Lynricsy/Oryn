/**
 * 一触作答（收件箱的「等你处理」行与「Bot 等你的」卡共用）：完整问题按原文纯文本显示（不解析反引号等标记：审批要看清
 * 真正会执行的命令）+ 选项按钮，走 `POST notifications/{id}/answer`。作答成功或得到 409（`input_resolved` 已在别处作答，`input_expired` 已过期）
 * 都把这条通知记为已解决并调 `onDone`，这一块随之消失；409 另用 toast 说明。
 * 快答浮层要用键盘选项（数字键）：作答逻辑在 `useQuickAnswer`，界面在 `QuickAnswerBody`，`QuickAnswer` 是两者的组合。
 * 「提交中」按通知 id 记在组件之外：卡片卸载又挂回（浮层跳过再切回、关掉再打开、收件箱行重排）后仍是提交中，
 * 同一条通知不会在请求未返回时再提交一次。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useStore } from "zustand";
import { createStore } from "zustand/vanilla";
import { ApiError, api, type Schemas, unwrap } from "../../api/client";
import type { AttentionQuickAnswer } from "../../lib/attention";
import { gateLine } from "../../lib/gate-card";
import {
	isApprovalText,
	parseToolApproval,
	type ToolApproval,
} from "../../lib/tool-approval";
import { type GoneWhy, notificationsStore } from "../../state/notifications";
import { indexStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { Markdown } from "../markdown/Markdown";
import { LevelBadge, OutsideContext } from "../thread/ApprovalFooter";
import { approvalTitle } from "../thread/approval-title";
import { useAsker } from "../thread/asker";
import { ToolApprovalBody } from "../thread/ToolApprovalCard";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { Button, ErrorText } from "../ui/primitives";

export interface QuickAnswerState {
	/** 正在提交的选项 */
	busy: number | null;
	error: unknown;
	pick(option: number): Promise<QuickResult>;
	/** 自己写的一句，只用于 agent 的提问 */
	write(text: string): Promise<QuickResult>;
}

/** `done` 交上去了；`elsewhere` 别处先答了或已过期；`failed` 没交上去，卡留着 */
export type QuickResult = "done" | "elsewhere" | "failed";

/** 写字作答时记在 `submitting` 里的序号 */
const WRITTEN = -1;

/** 正在提交的作答：通知 id → 选项（见文件头）。 */
const submitting = createStore<ReadonlyMap<string, number>>(() => new Map());

function setSubmitting(id: string, option: number | null): void {
	const next = new Map(submitting.getState());
	if (option === null) next.delete(id);
	else next.set(id, option);
	submitting.setState(next, true);
}

/** 这条通知的作答正在提交。 */
export function useAnswering(id: string | undefined): boolean {
	return useStore(submitting, (s) => id !== undefined && s.has(id));
}

/** 一触作答的提交（见文件头）：`id` 为通知 id，`onDone` 在作答成功或已在别处作答（`elsewhere`）时调用。 */
export function useQuickAnswer(
	id: string,
	onDone?: (elsewhere: boolean) => void,
): QuickAnswerState {
	const { t } = useTranslation();
	const busy = useStore(submitting, (s) => s.get(id) ?? null);
	const [error, setError] = useState<unknown>(null);
	const submit = async (
		body: Schemas["NotificationAnswerRequest"],
	): Promise<QuickResult> => {
		if (submitting.getState().has(id)) return "failed";
		setSubmitting(id, body.option ?? WRITTEN);
		setError(null);
		// HTTP 回执可能晚于下一轮等待，不能到回执时才取轮次，也不能用客户端时钟代替服务端时间。
		const threadId = notificationsStore
			.getState()
			.items.find((n) => n.id === id)?.threadId;
		const thread = threadId
			? indexStore.getState().threads[threadId]
			: undefined;
		const localAnswerFor =
			thread?.state === "awaiting_input" ? thread.stateChangedAt : null;
		let elsewhere: GoneWhy | undefined;
		try {
			await unwrap(
				api.POST("/api/v1/notifications/{id}/answer", {
					params: { path: { id } },
					body,
				}),
			);
		} catch (e) {
			if (
				e instanceof ApiError &&
				(e.code === "input_resolved" || e.code === "input_expired")
			) {
				elsewhere = e.code === "input_expired" ? "expired" : "answered";
				showToast(
					e.code === "input_expired"
						? { text: t("ui.expired"), tone: "err" }
						: { text: t("inbox.answeredElsewhere") },
				);
			} else {
				setError(
					e instanceof ApiError && e.code === "not_answerable"
						? t("inbox.openToAnswer")
						: e,
				);
				return "failed";
			}
		} finally {
			setSubmitting(id, null);
		}
		notificationsStore
			.getState()
			.onResolved([id], { localAnswerFor }, elsewhere);
		onDone?.(elsewhere !== undefined);
		return elsewhere ? "elsewhere" : "done";
	};
	return {
		busy,
		error,
		pick: (option) => submit({ option }),
		write: (text) => submit({ text }),
	};
}

/** 「阿橘想运行一条命令」，带谁的头像。 */
function AskedBy({
	threadId,
	approval,
}: {
	threadId: string;
	approval: ToolApproval;
}): ReactNode {
	const { t } = useTranslation();
	const asker = useAsker(threadId);
	return (
		<>
			{asker && (
				<IdentityAvatar
					identity={asker.identity}
					of={asker.of}
					size={20}
					glyph={asker.glyph}
				/>
			)}
			<span className="min-w-0 font-medium text-fg text-sm">
				{approvalTitle(approval, t, asker?.name)}
			</span>
		</>
	);
}

export function QuickAnswer({
	id,
	threadId,
	quick,
	href,
	className = "",
	onDone,
}: {
	/** 通知 id */
	id: string;
	threadId: string;
	quick: AttentionQuickAnswer;
	/** 外层的内边距与底色（收件箱行与卡片各自对齐） */
	className?: string;
	/** 对话的地址：没显示全时点开看全文 */
	href?: string;
	/** 作答成功或已在别处作答 */
	onDone?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { busy, error, pick } = useQuickAnswer(id, onDone);
	const approval = useMemo(() => approvalOf(quick), [quick]);
	if (approval)
		return (
			<div
				data-inbox-quick=""
				inert={busy !== null}
				className={`flex min-h-0 flex-col gap-2 ${busy !== null ? "opacity-60" : ""} ${className}`}
			>
				<div className="flex shrink-0 flex-wrap items-center gap-2">
					<AskedBy threadId={threadId} approval={approval} />
					<LevelBadge
						level={approval.level}
						command={approval.kind === "command"}
					/>
				</div>
				<OutsideContext value={href ?? ""}>
					<ToolApprovalBody
						id={quick.question}
						approval={approval}
						note={false}
						answer={(value) => {
							const at = quick.options.find((o) => o.label === value);
							if (at) void pick(at.i);
						}}
					/>
				</OutsideContext>
				<ErrorText error={error} />
			</div>
		);
	return (
		<div
			data-inbox-quick=""
			className={`flex min-h-0 flex-col gap-2.5 ${className}`}
		>
			{quick.high && (
				<span className="flex shrink-0">
					<LevelBadge level="high" />
				</span>
			)}
			<div className="flex items-start gap-2 rounded-md bg-panel px-3 py-2 text-fg text-sm">
				<Icon
					name="question"
					size={13}
					aria-hidden
					className="mt-[3px] shrink-0 text-accent-ink"
				/>
				{quick.markdown ? (
					<div data-inbox-question="" className="min-w-0">
						<Markdown text={quick.question} />
					</div>
				) : (
					<span
						data-inbox-question=""
						className="min-w-0 whitespace-pre-wrap break-words"
					>
						{gateLine(quick.question, t) ?? quick.question}
					</span>
				)}
			</div>
			{quick.partial && (
				<p
					data-quick-partial=""
					className="m-0 flex shrink-0 items-start gap-1.5 text-warn-ink text-xs"
				>
					<Icon name="alert" size={13} aria-hidden className="mt-px shrink-0" />
					<span>
						{t("ui.approval.incomplete")}
						{/* 确认卡的参数被截断时，对话里也没有全文 */}
						{href && !quick.fullTextUnavailable && (
							<Link
								to={href}
								className="ml-1.5 underline underline-offset-2 hover:text-fg"
							>
								{t("ui.approval.openThread")}
							</Link>
						)}
					</span>
				</p>
			)}
			{/* biome-ignore lint/a11y/useSemanticElements: 一组作答按钮，不是表单字段集 */}
			<div
				role="group"
				aria-label={t("inbox.answer")}
				className="flex shrink-0 flex-wrap items-center gap-1.5"
			>
				{quick.options.map((o) => (
					<Button
						key={o.i}
						variant={
							o.role === "yes"
								? quick.high
									? "danger"
									: "accent"
								: "secondary"
						}
						busy={busy === o.i}
						disabled={busy !== null}
						onClick={() => void pick(o.i)}
					>
						{o.role
							? t(o.role === "yes" ? "common.yes" : "common.no")
							: o.label}
					</Button>
				))}
			</div>
			<ErrorText error={error} />
		</div>
	);
}

/** 工具审批按审批卡的样子排，不露出 Core 的英文提示；认不全时为 null，照原文显示。 */
function approvalOf(quick: AttentionQuickAnswer): ToolApproval | null {
	if (!isApprovalText(quick.question)) return null;
	return parseToolApproval({
		type: "extension_ui_request",
		id: "",
		method: "select",
		title: quick.question,
		options: quick.options.map((o) => o.label),
	});
}
