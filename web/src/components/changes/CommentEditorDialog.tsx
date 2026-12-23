/**
 * 写 / 改一条行评论的对话框（T04）。由改动面板打开，不放在文件 diff 里：文件离开改动列表时 diff 会卸载，评论框要留着。
 * 正文每改一次就按「没写完」存进本机（`state/review-unsaved`），组件因任何原因卸载都能接着写；
 * 只有保存、或主人确认放弃才删掉那份。后台刷新不会改动这里的状态，也不碰焦点。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { confirmAction } from "../../lib/confirm";
import { useImeComposition } from "../../lib/ime";
import {
	dropUnsavedComment,
	putUnsavedComment,
	savedBodyOf,
	saveUnsavedComment,
	type UnsavedComment,
} from "../../state/review-unsaved";
import { CopyButton } from "../ui/CopyButton";
import { Callout } from "../ui/data";
import { Button, Dialog, TextArea } from "../ui/primitives";
import { sideLineLabel } from "./ReviewComments";

/** 放弃没保存的正文之前问一句。 */
export function confirmDiscardComment(t: TFunction): Promise<boolean> {
	return confirmAction({
		title: t("review.unsaved.discardTitle"),
		body: t("review.unsaved.discardBody"),
		action: t("review.unsaved.discard"),
	});
}

export function CommentEditorDialog({
	threadId,
	comment,
	onClose,
}: {
	threadId: string;
	/** 打开时的内容；换一条评论时用 `key` 重建 */
	comment: UnsavedComment;
	onClose(): void;
}): ReactNode {
	const { t } = useTranslation();
	const ime = useImeComposition();
	const [body, setBody] = useState(comment.body);
	const [original] = useState(() => savedBodyOf(comment));
	/** 上一次没写进本机存储的是哪一步 */
	const [failed, setFailed] = useState<"draft" | "save" | null>(null);
	const isDirty = (text: string) =>
		comment.edit ? text !== original : text.trim() !== "";

	const change = (text: string) => {
		setBody(text);
		if (isDirty(text)) {
			const stored = putUnsavedComment(threadId, { ...comment, body: text });
			setFailed(stored ? null : "draft");
		} else {
			dropUnsavedComment(threadId, comment.id);
			setFailed(null);
		}
	};
	const cancel = async () => {
		if (isDirty(body) && !(await confirmDiscardComment(t))) return;
		dropUnsavedComment(threadId, comment.id);
		onClose();
	};
	const save = () => {
		const text = body.trim();
		if (!text) return;
		if (saveUnsavedComment(threadId, { ...comment, body: text })) onClose();
		else setFailed("save");
	};
	return (
		<Dialog
			open
			unsaved={isDirty(body)}
			onClose={() => void cancel()}
			title={t("review.dialogTitle")}
			footer={
				<>
					<Button variant="ghost" onClick={() => void cancel()}>
						{t("common.cancel")}
					</Button>
					<Button variant="primary" disabled={!body.trim()} onClick={save}>
						{t("common.save")}
					</Button>
				</>
			}
		>
			<div
				className="flex flex-col gap-2"
				data-unsaved={failed ? "" : undefined}
			>
				<p className="min-w-0 truncate font-mono text-faint text-xs">
					{`${comment.path} · ${sideLineLabel(comment)}`}
				</p>
				<pre className="max-h-32 overflow-auto rounded-md bg-inset px-2 py-1.5 font-mono text-2xs text-muted">
					{comment.quote}
				</pre>
				<TextArea
					mono={false}
					autoFocus
					rows={4}
					data-draft-kept=""
					aria-label={t("review.bodyLabel")}
					placeholder={t("review.bodyPlaceholder")}
					value={body}
					onChange={(e) => change(e.target.value)}
					onCompositionStart={ime.onCompositionStart}
					onCompositionEnd={ime.onCompositionEnd}
					onBlur={ime.onBlur}
					onKeyDown={(e) => {
						if (ime.shouldIgnoreKeyDown(e)) return;
						if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
							e.preventDefault();
							save();
						}
					}}
				/>
				{failed && (
					<Callout
						tone="err"
						role="alert"
						actions={<CopyButton text={body} label={t("common.copy")} />}
					>
						{t(
							failed === "save"
								? "review.store.saveFailed"
								: "review.store.draftFailed",
						)}
					</Callout>
				)}
				<p className="text-2xs text-faint">{t("review.private")}</p>
			</div>
		</Dialog>
	);
}
