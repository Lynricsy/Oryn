/**
 * 本轮完整对比的主体（T02 第二阶段）：回合首尾快照之间变了的文件，按仓库（主仓库、各关联仓库）排好连成一页
 * （`DiffStack`，来源是快照）。某个仓库没有快照时在上面写明原因，不影响其它仓库。
 * 历史记录是只读的：有精确引用，没有行评论与「已看」（它们属于当前工作区的视图）。
 */
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Badge, Callout } from "../ui/data";
import { Button, EmptyState, type MenuItem } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import { type DiffGroup, DiffStack } from "./DiffStack";
import type { TurnSnapshot } from "./turn-snapshot";
import { fileKey } from "./turn-undo";

export function SnapshotReview({
	threadId,
	turn,
	snapshot,
	undone,
	file,
	lead,
	bar,
	action,
	menu,
	notice,
	footer,
}: {
	threadId: string;
	turn: string;
	snapshot: TurnSnapshot;
	/** 打开时先看的文件；换一个文件打开时由调用方换 `key` 重挂。 */
	file?: { mount?: string; path: string };
	/** 只撤回了一部分时，已经撤掉的文件（键见 `fileKey`）。 */
	undone?: ReadonlySet<string>;
	/** 见 `DiffStack` 的同名参数 */
	lead?: ReactNode | ((compact: boolean) => ReactNode);
	bar?: HTMLElement | null;
	action?(compact: boolean): ReactNode;
	menu?: MenuItem[];
	notice?: ReactNode;
	footer?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const { repos } = snapshot;
	const groups = useMemo(
		() =>
			repos.flatMap((repo): DiffGroup[] =>
				repo.files?.length
					? [
							{
								source: {
									key: `turn:${turn}`,
									repo: repo.label,
									load: (f, signal, context) =>
										snapshot.load(repo, f, signal, context),
								},
								files: repo.files,
								truncated: repo.truncated,
								badge: (f) =>
									undone?.has(fileKey(repo.mount, f.path)) && (
										<Badge>{t("turnUndo.undone")}</Badge>
									),
							},
						]
					: [],
			),
		[repos, snapshot, turn, undone, t],
	);
	const missing = repos.filter((r) => r.unavailable !== undefined);
	const loading = repos.some(
		(r) => r.unavailable === undefined && r.files === null,
	);
	return (
		<DiffStack
			groups={groups}
			threadId={threadId}
			lead={lead}
			bar={bar}
			action={action}
			menu={menu}
			footer={footer}
			countHint={t("runReview.compare.noteHint")}
			initial={
				file && {
					path: file.path,
					repo: repos.find((r) => r.mount === file.mount)?.label,
				}
			}
			notice={
				<div className="flex shrink-0 flex-col gap-2 border-border border-b px-3 py-2 empty:hidden">
					{notice}
					{snapshot.status === "ready" &&
						missing.map((repo) => (
							<section
								key={repo.mount ?? ""}
								aria-label={repo.label}
								className="contents"
							>
								<Callout
									tone="neutral"
									icon="info"
									actions={
										repo.retryable && (
											<Button
												size="sm"
												icon="refresh"
												pending={snapshot.refreshing}
												onClick={snapshot.refresh}
											>
												{t("runReview.compare.refresh")}
											</Button>
										)
									}
								>
									{t("diffStack.missing", {
										repo: repo.label,
										reason: repo.unavailable,
									})}
								</Callout>
							</section>
						))}
				</div>
			}
			empty={
				loading || snapshot.status !== "ready" ? (
					<div className="p-3">
						<Skeleton variant="rows" count={4} />
					</div>
				) : missing.length < repos.length ? (
					<div className="flex h-full items-center justify-center p-6">
						<EmptyState
							icon="checkCircle"
							title={t("runReview.compare.repoEmpty")}
						/>
					</div>
				) : null
			}
		/>
	);
}
