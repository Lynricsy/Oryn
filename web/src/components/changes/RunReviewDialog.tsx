/**
 * 本轮改动回看的弹层宿主（T02）：回看是转录功能，不依赖右栏。没有可用的右栏 Changes 标签的对话——协调对话
 * （助手分支对话、主线「查看过程」、Space 聊天）没有右栏，未声明 Git 特性的 runner orb 没有 Changes 标签——
 * 里，芯片与回合菜单把回看开在这个弹层里（`RunReviewSel.dialog`）。由 `ThreadScreen` 挂载，只在打开的回看是弹层时显示。
 */
import { lazy, type ReactNode, Suspense } from "react";
import { useTranslation } from "react-i18next";
import { contentTabs } from "../../lib/orb-features";
import { uiStore, useUi } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Dialog } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";

const TurnReview = lazy(() => import("./TurnReview"));

/**
 * 回看开在哪里：`panel` 为这个对话有没有右栏（协调对话没有）；有右栏时还要 orb 有 Changes 标签，否则用弹层。
 * `files`：右栏有 Files 标签，弹层里的「打开当前文件」可以关掉弹层、在那里打开。
 */
export function useRunReviewHost(
	threadId: string,
	panel: boolean,
): { dialog: boolean; files: boolean } {
	const orb = useOrbOf(threadId);
	// 与右栏标签同一口径（`useThreadTabs`）：已删除的 orb 按缺省标签算
	const tabs = contentTabs(orb?.state !== "deleted" ? orb : undefined);
	return {
		dialog: !panel || !tabs.includes("changes"),
		files: panel && tabs.includes("files"),
	};
}

export function RunReviewDialog({
	threadId,
	panel,
}: {
	threadId: string;
	/** 这个对话有没有右栏 */
	panel: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const review = useUi((s) => {
		const r = s.runReview[threadId];
		return r?.dialog ? r : undefined;
	});
	const { files } = useRunReviewHost(threadId, panel);
	if (!review) return null;
	const close = () => uiStore.getState().closeRunReview(threadId);
	return (
		<Dialog open onClose={close} title={t("runReview.open")} size="xl">
			<div className="h-[min(70dvh,40rem)] overflow-hidden rounded-lg border border-border">
				<Suspense
					fallback={
						<div className="p-3">
							<Skeleton variant="rows" count={5} />
						</div>
					}
				>
					<TurnReview
						key={`${threadId}:${review.key}`}
						threadId={threadId}
						review={review}
						openFile={
							files
								? (path) => {
										close();
										uiStore.getState().openFile(threadId, path);
									}
								: null
						}
					/>
				</Suspense>
			</div>
		</Dialog>
	);
}
