/**
 * 线程的全部行评论（T04）：跨仓库、范围、基线列出保存的与没写完的，不论文件是否还在当前改动列表里、能不能定位到原文，
 * 都能查看、复制、编辑、删除，再一起交给 agent。各组写明来自哪个仓库、范围与基线。
 * 打开时按各视图当前的 diff 核对一次位置；核对不了的标「位置可能已变化」。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	commentsByPath,
	formatComment,
	isMoved,
	isPending,
	isUnresolved,
	parseReviewKey,
	reviewViewLabel,
	useReviewGroups,
} from "../../state/review-drafts";
import {
	type CommentTarget,
	dropUnsavedComment,
	editTarget,
	type UnsavedComment,
	useUnsavedComments,
	useUnsavedCount,
} from "../../state/review-unsaved";
import { CopyButton } from "../ui/CopyButton";
import { Badge, Callout } from "../ui/data";
import { Button, Dialog, EmptyState, IconButton } from "../ui/primitives";
import { confirmDiscardComment } from "./CommentEditorDialog";
import { CommentActions, CommentStatus, sideLineLabel } from "./ReviewComments";

/** 改动面板头部的评论入口：全部评论、接着写没写完的、交给 agent。都没有时不占位。 */
export function ReviewBar({
	threadId,
	editingId,
	handing,
	onOpen,
	onResume,
	onHandOff,
}: {
	threadId: string;
	/** 评论框正开着的那条，不算「没写完」 */
	editingId: string | undefined;
	handing: boolean;
	onOpen(): void;
	onResume(): void;
	onHandOff(): void;
}): ReactNode {
	const { t } = useTranslation();
	const comments = useReviewGroups(threadId).flatMap((g) => g.comments);
	const pending = comments.filter(isPending).length;
	const unsaved = useUnsavedCount(threadId, editingId);
	if (comments.length === 0 && unsaved === 0) return null;
	return (
		<div className="ml-auto flex flex-wrap items-center gap-1">
			{unsaved > 0 && (
				<Button size="sm" variant="ghost" icon="edit" onClick={onResume}>
					{t("review.unsaved.resume", { n: unsaved })}
				</Button>
			)}
			{comments.length > 0 && (
				<Button size="sm" variant="ghost" icon="message" onClick={onOpen}>
					{t("review.comments", { n: comments.length })}
				</Button>
			)}
			{pending > 0 && (
				<Button
					size="sm"
					variant="secondary"
					icon="send"
					pending={handing}
					title={t("review.private")}
					onClick={onHandOff}
				>
					{t("review.handoff.button", { n: pending })}
				</Button>
			)}
		</div>
	);
}

const ITEM = "flex min-w-0 flex-col gap-1.5 rounded-lg bg-inset p-2.5 text-xs";
const QUOTE =
	"max-h-24 overflow-auto rounded-md bg-panel px-2 py-1.5 font-mono text-2xs text-muted";

export function ReviewOverview({
	threadId,
	locate,
	handing,
	onComment,
	onResume,
	onHandOff,
	onClose,
}: {
	threadId: string;
	/** 按各视图当前的 diff 重新定位待交付的评论，返回没能核对的 */
	locate(signal: AbortSignal): Promise<ReadonlySet<string>>;
	handing: boolean;
	onComment(target: CommentTarget): void;
	onResume(c: UnsavedComment): void;
	/** `again`：把交付过、未处理的再交一次 */
	onHandOff(again: boolean): void;
	onClose(): void;
}): ReactNode {
	const { t } = useTranslation();
	const groups = useReviewGroups(threadId);
	const unsaved = useUnsavedComments(threadId);
	const [unlocated, setUnlocated] = useState<ReadonlySet<string>>(new Set());
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在打开时核对一次
	useEffect(() => {
		const ctl = new AbortController();
		void locate(ctl.signal).then((ids) => {
			if (!ctl.signal.aborted) setUnlocated(ids);
		});
		return () => ctl.abort();
	}, []);
	const unresolved = groups.flatMap((g) => g.comments).filter(isUnresolved);
	const pending = unresolved.filter(isPending).length;
	const moved = unresolved.filter((c) => isMoved(c, unlocated)).length;
	// 都交付过了：输入框里的内容可能已被清掉，允许再交一次
	const again = pending === 0 && unresolved.length > 0;
	const viewLabel = (key: string) => {
		const view = parseReviewKey(key);
		return view ? reviewViewLabel(view, true) : "";
	};
	return (
		<Dialog
			open
			wide
			divided
			onClose={onClose}
			title={t("review.overview.title")}
			footer={
				<>
					<Button variant="ghost" onClick={onClose}>
						{t("common.close")}
					</Button>
					<Button
						variant="primary"
						icon="send"
						busy={handing}
						disabled={unresolved.length === 0}
						onClick={() => onHandOff(again)}
					>
						{again
							? t("review.handoff.again", { n: unresolved.length })
							: t("review.handoff.button", { n: pending })}
					</Button>
				</>
			}
		>
			<div className="flex flex-col gap-4">
				<p className="text-2xs text-faint">{t("review.private")}</p>
				{moved > 0 && (
					<Callout tone="warn" role="status">
						{t("review.overview.moved", { n: moved })}
					</Callout>
				)}
				{groups.length === 0 && unsaved.length === 0 && (
					<EmptyState icon="message" title={t("review.overview.empty")} />
				)}
				{unsaved.length > 0 && (
					<section className="flex flex-col gap-2">
						<h3 className="font-medium text-fg text-sm">
							{t("review.unsaved.title")}
						</h3>
						<ul className="flex flex-col gap-2">
							{unsaved.map((c) => (
								<li key={c.id} data-unsaved-comment="" className={ITEM}>
									<p className="break-words text-faint">{viewLabel(c.key)}</p>
									<p className="break-all font-mono text-muted">{c.path}</p>
									<div className="flex flex-wrap items-center gap-1.5">
										<span className="font-mono text-2xs text-muted tabular-nums">
											{sideLineLabel(c)}
										</span>
										<span className="ml-auto flex items-center gap-1">
											<CopyButton text={c.body} />
											<IconButton
												box="xs"
												size={13}
												icon="trash"
												label={t("review.unsaved.discard")}
												onClick={async () => {
													if (await confirmDiscardComment(t))
														dropUnsavedComment(threadId, c.id);
												}}
											/>
											<Button
												size="sm"
												variant="secondary"
												onClick={() => onResume(c)}
											>
												{t("review.unsaved.continue")}
											</Button>
										</span>
									</div>
									<p className="whitespace-pre-wrap break-words text-fg">
										{c.body}
									</p>
								</li>
							))}
						</ul>
					</section>
				)}
				{groups.map(({ key, view, comments }) => (
					<section key={key} className="flex flex-col gap-2">
						<h3 className="break-words font-medium text-fg text-sm">
							{viewLabel(key)}
						</h3>
						{commentsByPath(comments).map(([path, list]) => (
							<div key={path} className="flex flex-col gap-1.5">
								<p className="break-all font-mono text-muted text-xs">{path}</p>
								<ul aria-label={path} className="flex flex-col gap-2">
									{list.map((c) => (
										<li key={c.id} data-status={c.status} className={ITEM}>
											<div className="flex flex-wrap items-center gap-1.5">
												<span className="font-mono text-2xs text-muted tabular-nums">
													{sideLineLabel(c)}
												</span>
												<CommentStatus comment={c} />
												{c.status !== "stale" && unlocated.has(c.id) && (
													<Badge tone="warn">{t("review.moved")}</Badge>
												)}
												<span className="ml-auto flex items-center gap-1">
													<CopyButton
														text={formatComment(view, c, unlocated)}
													/>
													<CommentActions
														reviewKey={key}
														comment={c}
														onEdit={(e) => onComment(editTarget(key, e))}
													/>
												</span>
											</div>
											<pre className={QUOTE}>{c.quote}</pre>
											<p className="whitespace-pre-wrap break-words text-fg">
												{c.body}
											</p>
										</li>
									))}
								</ul>
							</div>
						))}
					</section>
				))}
			</div>
		</Dialog>
	);
}
