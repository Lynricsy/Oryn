/**
 * 一轮的回看（右栏 Changes 标签与弹层共用）：工具改动记录（`RunReview`）加上「完整对比（含 bash 改动）」开关。
 * 打开回看时才请求快照：能用就直接显示完整对比，用户关掉开关后看工具改动记录。全部仓库都不可用时开关禁用、写明原因，
 * 显示工具改动记录；只是结束快照还没拍完时会自己接着问，好了就换上。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useBreakpoint } from "../../lib/viewport";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Callout } from "../ui/data";
import { Button, Toggle } from "../ui/primitives";
import RunReview, { ReviewTitle } from "./RunReview";
import { ShipPanel } from "./ShipPanel";
import { SnapshotReview } from "./SnapshotReview";
import { TurnList } from "./TurnList";
import {
	InterruptedNotice,
	UndoBar,
	UndoButton,
	UndoneNotices,
	UndoReview,
	useTurns,
} from "./TurnUndo";
import { useTurnSnapshot } from "./turn-snapshot";
import {
	fileKey,
	fullyUndone,
	turnBlocked,
	undonePaths,
	undosOf,
	useTurnList,
} from "./turn-undo";

export default function TurnReview(props: {
	threadId: string;
	review: RunReviewSel;
	onClose?(): void;
	openFile?: ((path: string) => void) | null;
	/** 手机上返回和标题在外面那一行里，这里给出那一行留的位置（没有时为 null） */
	bar?: HTMLElement | null;
}): ReactNode {
	const { threadId, review, onClose } = props;
	if (review.undo) return <UndoReview key={review.undo.join()} {...props} />;
	if (review.ship) return <ShipPanel key={review.ship} {...props} />;
	if (!review.list) return <OneTurn {...props} />;
	if (review.turn === undefined)
		return <TurnList threadId={threadId} onClose={onClose} />;
	// 从「按轮查看」点进来的，返回时回到列表
	return (
		<OneTurn
			{...props}
			onClose={() => uiStore.getState().openTurnList(threadId)}
		/>
	);
}

function OneTurn({
	threadId,
	review,
	onClose,
	openFile,
	bar,
}: {
	threadId: string;
	review: RunReviewSel;
	onClose?(): void;
	openFile?: ((path: string) => void) | null;
	bar?: HTMLElement | null;
}): ReactNode {
	const { t } = useTranslation();
	const phone = useBreakpoint() === "compact";
	const hosted = bar !== undefined;
	const base = {
		threadId,
		review,
		openFile,
		...(hosted ? { title: "" } : { onClose }),
	};
	const list = useTurnList(threadId, false, review.turn !== undefined);
	const git = list.data?.turns.find((x) => x.turn === review.turn);
	const snapshot = useTurnSnapshot(threadId, review.turn, git?.repos);
	const turns = useTurns(threadId);
	const coordinator = useOrbOf(threadId)?.coordinator;
	if (!snapshot.supported) return <RunReview {...base} />;
	const { status, reason, refreshing } = snapshot;
	const off = status === "unavailable";
	const on = (review.compare ?? status === "ready") && !off;
	const files = snapshot.repos.reduce((n, r) => n + (r.files?.length ?? 0), 0);
	const undone = undosOf(list.data?.undos ?? [], review.turn);
	const back = undonePaths(undone, review.turn ?? "");
	const left =
		undone.length > 0
			? snapshot.repos.flatMap((r) =>
					(r.files ?? [])
						.filter((f) => !back.has(fileKey(r.mount, f.path)))
						.map((f) => f.path),
				)
			: [];
	// 快照本身不可用的原因以上面读到的为准；还没收拍、环境冻结的都不算撤不了，点了再说
	const blocked = turnBlocked(git);
	const why =
		review.turn === undefined
			? t("turnUndo.noTurn")
			: blocked === "head_moved" ||
					blocked === "legacy" ||
					blocked === "resumed"
				? t(`turnUndo.reason.${blocked}`)
				: off && !snapshot.repos.some((r) => r.retryable)
					? reason
					: undefined;
	const label =
		turns.find((x) => x.id === review.turn)?.label || t("turnUndo.someTurn");
	const notices = (off || undone.length > 0 || list.data?.interrupted) && (
		<div className="flex flex-col gap-2 empty:hidden">
			<InterruptedNotice list={list.data} turn={review.turn} />
			<UndoneNotices
				threadId={threadId}
				records={undone}
				left={left}
				// 文件就在下面，撤了哪几个标在文件上
				listed={on}
			/>
			{off && (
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
			)}
		</div>
	);
	// 一处也没改过、或都已经撤回的一轮没什么可撤；恢复在上面的说明里
	const empty =
		(status === "ready" && files === 0 && blocked !== "resumed") ||
		fullyUndone(git, list.data?.undos ?? []);
	const entry = !empty &&
		!coordinator && {
			threadId,
			turns: [{ id: review.turn ?? "", label }],
			reason: why,
		};
	const setCompare = (v: boolean) =>
		uiStore.getState().setRunReviewCompare(threadId, v);
	if (on && review.turn !== undefined)
		return (
			<div data-run-review={review.key} className="flex h-full min-h-0">
				<SnapshotReview
					key={review.file && fileKey(review.file.mount, review.file.path)}
					threadId={threadId}
					file={review.file}
					turn={review.turn}
					snapshot={snapshot}
					undone={left.length > 0 ? back : undefined}
					lead={
						hosted
							? undefined
							: (compact) => (
									<ReviewTitle
										review={review}
										compact={compact}
										onClose={onClose}
									/>
								)
					}
					bar={bar}
					action={
						entry
							? (compact) => <UndoButton {...entry} compact={compact} />
							: undefined
					}
					menu={[
						{
							key: "recorded",
							icon: "list",
							label: t("runReview.compare.off"),
							onSelect: () => setCompare(false),
						},
					]}
					notice={notices}
					footer={entry && <UndoBar {...entry} bare />}
				/>
			</div>
		);
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="min-h-0 flex-1">
				<RunReview
					{...base}
					headerExtra={
						<>
							<span title={off ? reason : undefined}>
								<Toggle
									checked={on}
									disabled={off}
									onChange={setCompare}
									label={
										<span className="text-xs">
											{t("runReview.compare.toggle")}
										</span>
									}
								/>
							</span>
							{!phone && entry && <UndoButton {...entry} />}
						</>
					}
					notice={notices}
				/>
			</div>
			{phone && entry && <UndoBar {...entry} />}
		</div>
	);
}
