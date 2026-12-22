/**
 * 某个文件 diff 上方的私有评论列表（T04）与新建 / 编辑评论的对话框。
 * 评论只存在本机（`state/review-drafts`），状态：待改 / 已处理 / 已过期（重新定位不到原文），交给 agent 后标「已交给 agent」。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	addReviewComment,
	type ReviewComment,
	type ReviewSide,
	removeReviewComment,
	updateReviewComment,
} from "../../state/review-drafts";
import { Badge, type Tone } from "../ui/data";
import { Button, Dialog, IconButton, TextArea } from "../ui/primitives";

/** 正在新建（无 id）或编辑的评论。 */
export interface CommentEditor {
	id?: string;
	side: ReviewSide;
	line: number;
	quote: string;
	/** 见 `ReviewComment.context` */
	context?: number;
	body: string;
}

const STATUS_TONE: Record<ReviewComment["status"], Tone> = {
	open: "warn",
	done: "ok",
	stale: "neutral",
};

export function ReviewComments({
	reviewKey,
	path,
	comments,
	editor,
	onEditor,
	onJump,
	canJump,
}: {
	reviewKey: string;
	path: string;
	comments: readonly ReviewComment[];
	editor: CommentEditor | null;
	onEditor(e: CommentEditor | null): void;
	onJump(c: ReviewComment): void;
	canJump(c: ReviewComment): boolean;
}): ReactNode {
	const { t } = useTranslation();
	const sideLine = (c: { side: ReviewSide; line: number }) =>
		t(c.side === "old" ? "review.side.oldLine" : "review.side.newLine", {
			line: c.line,
		});
	const save = () => {
		if (!editor) return;
		const body = editor.body.trim();
		if (!body) return;
		if (editor.id) updateReviewComment(reviewKey, editor.id, { body });
		else
			addReviewComment(reviewKey, {
				path,
				side: editor.side,
				line: editor.line,
				quote: editor.quote,
				...(editor.context === undefined ? {} : { context: editor.context }),
				body,
			});
		onEditor(null);
	};
	return (
		<>
			{comments.length > 0 && (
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
								{sideLine(c)}
							</button>
							<Badge tone={STATUS_TONE[c.status]}>
								{c.status === "open" && c.sentAt !== undefined
									? t("review.status.sent")
									: t(`review.status.${c.status}`)}
							</Badge>
							<span className="min-w-0 flex-1 whitespace-pre-wrap break-words text-fg">
								{c.body}
							</span>
							<IconButton
								box="xs"
								size={13}
								icon={c.status === "done" ? "undo" : "check"}
								label={t(
									c.status === "done" ? "review.reopen" : "review.markDone",
								)}
								onClick={() =>
									updateReviewComment(reviewKey, c.id, {
										status: c.status === "done" ? "open" : "done",
									})
								}
							/>
							<IconButton
								box="xs"
								size={13}
								icon="edit"
								label={t("review.edit")}
								onClick={() =>
									onEditor({
										id: c.id,
										side: c.side,
										line: c.line,
										quote: c.quote,
										body: c.body,
									})
								}
							/>
							<IconButton
								box="xs"
								size={13}
								icon="trash"
								label={t("review.remove")}
								onClick={() => removeReviewComment(reviewKey, c.id)}
							/>
						</li>
					))}
				</ul>
			)}
			<Dialog
				open={editor !== null}
				onClose={() => onEditor(null)}
				title={t("review.dialogTitle")}
				footer={
					<>
						<Button variant="ghost" onClick={() => onEditor(null)}>
							{t("common.cancel")}
						</Button>
						<Button
							variant="primary"
							disabled={!editor?.body.trim()}
							onClick={save}
						>
							{t("common.save")}
						</Button>
					</>
				}
			>
				{editor && (
					<div className="flex flex-col gap-2">
						<p className="min-w-0 truncate font-mono text-faint text-xs">
							{`${path} · ${sideLine(editor)}`}
						</p>
						<pre className="max-h-32 overflow-auto rounded-md bg-inset px-2 py-1.5 font-mono text-2xs text-muted">
							{editor.quote}
						</pre>
						<TextArea
							mono={false}
							autoFocus
							rows={4}
							aria-label={t("review.bodyLabel")}
							placeholder={t("review.bodyPlaceholder")}
							value={editor.body}
							onChange={(e) => onEditor({ ...editor, body: e.target.value })}
							onKeyDown={(e) => {
								if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
									e.preventDefault();
									save();
								}
							}}
						/>
						<p className="text-2xs text-faint">{t("review.private")}</p>
					</div>
				)}
			</Dialog>
		</>
	);
}
