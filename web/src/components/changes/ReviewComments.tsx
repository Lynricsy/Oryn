/**
 * 行评论（T04）的列表：某个文件 diff 上方的一段，以及「全部评论」（`ReviewOverview`）共用的状态标记与操作按钮。
 * 评论只存在本机（`state/review-drafts`），状态：待改 / 已处理 / 已过期（重新定位不到原文），交给 agent 后标「已交给 agent」。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import i18n from "../../i18n";
import {
	type ReviewComment,
	type ReviewSide,
	removeReviewComment,
	updateReviewComment,
} from "../../state/review-drafts";
import { showToast } from "../../state/toasts";
import { Badge, type Tone } from "../ui/data";
import { IconButton } from "../ui/primitives";

const STATUS_TONE: Record<ReviewComment["status"], Tone> = {
	open: "warn",
	done: "ok",
	stale: "neutral",
};

/** 「新 第 12 行」。 */
export function sideLineLabel(c: { side: ReviewSide; line: number }): string {
	return i18n.t(
		c.side === "old" ? "review.side.oldLine" : "review.side.newLine",
		{ line: c.line },
	);
}

export function CommentStatus({ comment }: { comment: ReviewComment }) {
	const { t } = useTranslation();
	const { status } = comment;
	const sent = comment.sentAt !== undefined && status !== "done";
	return (
		<>
			{!(sent && status === "open") && (
				<Badge tone={STATUS_TONE[status]}>{t(`review.status.${status}`)}</Badge>
			)}
			{sent && (
				<Badge tone={STATUS_TONE[status]}>{t("review.status.sent")}</Badge>
			)}
		</>
	);
}

/** 标为已处理 / 重新打开、编辑、删除；没写进本机存储时提示，评论保持原样。 */
export function CommentActions({
	reviewKey,
	comment: c,
	onEdit,
}: {
	reviewKey: string;
	comment: ReviewComment;
	onEdit(c: ReviewComment): void;
}): ReactNode {
	const { t } = useTranslation();
	const check = (stored: boolean) => {
		if (!stored)
			showToast({ tone: "err", text: t("review.store.changeFailed") });
	};
	return (
		<>
			<IconButton
				box="xs"
				size={13}
				icon={c.status === "done" ? "undo" : "check"}
				label={t(c.status === "done" ? "review.reopen" : "review.markDone")}
				onClick={() =>
					check(
						updateReviewComment(reviewKey, c.id, {
							status: c.status === "done" ? "open" : "done",
						}),
					)
				}
			/>
			<IconButton
				box="xs"
				size={13}
				icon="edit"
				label={t("review.edit")}
				onClick={() => onEdit(c)}
			/>
			<IconButton
				box="xs"
				size={13}
				icon="trash"
				label={t("review.remove")}
				onClick={() => check(removeReviewComment(reviewKey, c.id))}
			/>
		</>
	);
}

export function ReviewComments({
	reviewKey,
	comments,
	onEdit,
	onJump,
	canJump,
}: {
	reviewKey: string;
	comments: readonly ReviewComment[];
	onEdit(c: ReviewComment): void;
	onJump(c: ReviewComment): void;
	canJump(c: ReviewComment): boolean;
}): ReactNode {
	const { t } = useTranslation();
	if (comments.length === 0) return null;
	return (
		<ul
			aria-label={t("review.comments", { n: comments.length })}
			className="max-h-40 shrink-0 overflow-y-auto border-border border-b px-2 py-1 text-xs"
		>
			{comments.map((c) => (
				<li
					key={c.id}
					data-status={c.status}
					className="flex min-w-0 items-start gap-1.5 py-1"
				>
					<button
						type="button"
						disabled={!canJump(c)}
						onClick={() => onJump(c)}
						title={t("review.jump")}
						className="mt-px shrink-0 rounded-xs font-mono text-2xs text-muted tabular-nums underline-offset-2 hover:text-fg hover:underline disabled:no-underline disabled:opacity-60"
					>
						{sideLineLabel(c)}
					</button>
					<CommentStatus comment={c} />
					<span className="min-w-0 flex-1 whitespace-pre-wrap break-words text-fg">
						{c.body}
					</span>
					<CommentActions reviewKey={reviewKey} comment={c} onEdit={onEdit} />
				</li>
			))}
		</ul>
	);
}
