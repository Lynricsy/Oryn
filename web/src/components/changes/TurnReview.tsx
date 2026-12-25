/**
 * 一轮的回看（右栏 Changes 标签与弹层共用）：工具改动记录（`RunReview`）加上「完整对比（含 bash 改动）」开关。
 * 打开回看时才请求快照：能用就直接显示完整对比，用户关掉开关后看工具改动记录。全部仓库都不可用时开关禁用、写明原因，
 * 显示工具改动记录；只是结束快照还没拍完时会自己接着问，好了就换上。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { Callout } from "../ui/data";
import { Button, Toggle } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import RunReview from "./RunReview";
import { SnapshotReview } from "./SnapshotReview";
import { useTurnSnapshot } from "./turn-snapshot";

export default function TurnReview({
	threadId,
	review,
	onClose,
	openFile,
}: {
	threadId: string;
	review: RunReviewSel;
	onClose?(): void;
	openFile?: ((path: string) => void) | null;
}): ReactNode {
	const { t } = useTranslation();
	const snapshot = useTurnSnapshot(threadId, review.turn);
	const base = { threadId, review, onClose, openFile };
	if (!snapshot.supported) return <RunReview {...base} />;
	const { status, reason, refreshing } = snapshot;
	const off = status === "unavailable";
	const on = (review.compare ?? status === "ready") && !off;
	const files = snapshot.repos.reduce((n, r) => n + (r.files?.length ?? 0), 0);
	return (
		<RunReview
			{...base}
			headerExtra={
				<span title={off ? reason : undefined}>
					<Toggle
						checked={on}
						disabled={off}
						onChange={(v) =>
							uiStore.getState().setRunReviewCompare(threadId, v)
						}
						label={
							<span className="text-xs">{t("runReview.compare.toggle")}</span>
						}
					/>
				</span>
			}
			notice={
				off && (
					<Callout
						tone="neutral"
						icon="info"
						actions={
							snapshot.repos.some((r) => r.retryable) && (
								<Button
									size="sm"
									icon="refresh"
									pending={refreshing}
									onClick={snapshot.refresh}
								>
									{t("runReview.compare.refresh")}
								</Button>
							)
						}
					>
						{t("runReview.compare.unavailable", { reason })}
					</Callout>
				)
			}
			compare={
				on && review.turn !== undefined
					? {
							summary:
								status === "ready"
									? t("runReview.compare.summary", { count: files })
									: null,
							note: t("runReview.compare.note"),
							body:
								status === "ready" ? (
									<SnapshotReview turn={review.turn} snapshot={snapshot} />
								) : (
									<div className="p-3">
										<Skeleton variant="rows" count={4} />
									</div>
								),
						}
					: undefined
			}
		/>
	);
}
