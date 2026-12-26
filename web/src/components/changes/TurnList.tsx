/**
 * 按轮查看：有快照的各轮，已不在当前对话里的（回退、重新生成离开的）排在前面，可以一起撤回。
 * 只列已加载的对话里的轮次；同一环境里别的线程的轮次不在这里。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatShortDateTime } from "../../lib/format";
import {
	getThreadStore,
	loadEarlierEntries,
	useThread,
} from "../../state/stores";
import { uiStore } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, EmptyState, IconButton } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import type { GitTurn } from "./git";
import { InterruptedNotice, UndoneNotices, useTurns } from "./TurnUndo";
import {
	fullyUndone,
	turnBlocked,
	turnFiles,
	turnReviewSel,
	undoneCount,
	undosOf,
	useTurnList,
	useUndoBlock,
} from "./turn-undo";
import { leftBehind, type Turn } from "./turns";

export function TurnList({
	threadId,
	onClose,
}: {
	threadId: string;
	onClose?(): void;
}): ReactNode {
	const { t } = useTranslation();
	const orb = useOrbOf(threadId);
	const query = useTurnList(threadId, false);
	const turns = useTurns(threadId);
	const block = useUndoBlock(threadId);
	const more = useThread(threadId, (s) => s.windowStart > 0);
	const [loading, setLoading] = useState(false);
	const byId = new Map((query.data?.turns ?? []).map((x) => [x.turn, x]));
	const shown = turns.filter((x) => byId.has(x.id));
	const undos = query.data?.undos ?? [];
	const here = undos.filter((u) =>
		turns.some((x) => undosOf([u], x.id).length > 0),
	);

	const rows = (list: readonly Turn[]) => (
		<ul>
			{[...list].reverse().map((turn) => (
				<TurnRow
					key={turn.id}
					turn={turn}
					git={byId.get(turn.id)}
					undone={undoneCount(undos, turn.id)}
					onOpen={() => {
						const { entries, thread } = getThreadStore(threadId).getState();
						uiStore.getState().openRunReview(threadId, {
							...turnReviewSel(turn, entries, thread?.cwd),
							list: true,
						});
					}}
				/>
			))}
		</ul>
	);
	const current = shown.filter((x) => x.current);
	const groups = leftBehind(turns)
		.map((g) => g.filter((x) => byId.has(x.id)))
		.filter((g) => g.length > 0);

	return (
		<div className="flex h-full min-h-0 flex-col" data-turn-list="">
			<div className="flex min-h-9 shrink-0 items-center gap-1.5 border-border border-b px-2 py-1">
				{onClose && (
					<IconButton
						icon="back"
						label={t("runReview.back")}
						onClick={onClose}
					/>
				)}
				<Icon name="history" size={14} className="shrink-0 text-faint" />
				<span className="min-w-0 flex-1 truncate font-medium text-sm">
					{t("turnUndo.byTurn")}
				</span>
				<IconButton
					icon="refresh"
					label={t("changes.refresh")}
					onClick={() => void query.refetch()}
				/>
			</div>
			<div className="min-h-0 flex-1 overflow-y-auto">
				{orb?.state !== "ready" ? (
					<div className="p-6">
						<EmptyState icon="history" title={t("turnUndo.notRunning")} />
					</div>
				) : query.error && !query.data ? (
					<div className="p-3">
						<LoadError query={query} />
					</div>
				) : !query.data ? (
					<div className="p-3">
						<Skeleton variant="rows" count={4} />
					</div>
				) : (
					<>
						<div className="flex flex-col gap-2 px-3 pt-3 empty:hidden">
							<InterruptedNotice list={query.data} />
							<UndoneNotices threadId={threadId} records={here} />
						</div>
						{groups.map((g) => {
							const ids = g
								.filter((x) => {
									const git = byId.get(x.id);
									return (
										!turnBlocked(git) &&
										turnFiles(git) > 0 &&
										!fullyUndone(git, undos)
									);
								})
								.map((x) => x.id);
							return (
								<section key={g[0]?.id} className="p-1.5">
									<div className="flex min-h-8 items-center gap-2 px-2 text-xs">
										<h3 className="m-0 min-w-0 flex-1 truncate font-medium text-fg">
											{t("turnUndo.leftGroup")}
											<span className="ml-1.5 font-normal text-2xs text-faint">
												{t("turnUndo.turns", { count: g.length })}
											</span>
										</h3>
										{ids.length > 0 && (
											<Button
												size="sm"
												icon="undo"
												disabled={block !== null}
												title={block ? t(`turnUndo.block.${block}`) : undefined}
												onClick={() =>
													uiStore.getState().openTurnUndo(threadId, ids)
												}
											>
												{t("turnUndo.openMany", { count: ids.length })}
											</Button>
										)}
									</div>
									{rows(g)}
								</section>
							);
						})}
						{current.length > 0 && (
							<section className="p-1.5">
								<h3 className="m-0 px-2 py-1.5 font-medium text-fg text-xs">
									{t("turnUndo.currentGroup")}
									<span className="ml-1.5 font-normal text-2xs text-faint">
										{t("turnUndo.turns", { count: current.length })}
									</span>
								</h3>
								{rows(current)}
							</section>
						)}
						{shown.length === 0 && (
							<div className="p-6">
								<EmptyState icon="history" title={t("turnUndo.noTurns")} />
							</div>
						)}
						{more && (
							<div className="flex justify-center p-3">
								<Button
									size="sm"
									variant="ghost"
									pending={loading}
									onClick={() => {
										setLoading(true);
										void loadEarlierEntries(threadId)
											.catch(() => {})
											.finally(() => setLoading(false));
									}}
								>
									{t("turnUndo.earlier")}
								</Button>
							</div>
						)}
					</>
				)}
			</div>
		</div>
	);
}

function TurnRow({
	turn,
	git,
	undone,
	onOpen,
}: {
	turn: Turn;
	git: GitTurn | undefined;
	undone: number;
	onOpen(): void;
}): ReactNode {
	const { t } = useTranslation();
	const reason = turnBlocked(git);
	const files = turnFiles(git);
	return (
		<li data-turn={turn.id}>
			<button
				type="button"
				className="flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-1.5 text-left hover:bg-hover/60"
				onClick={onOpen}
			>
				<span className="min-w-0 flex-1">
					<span className="block truncate text-sm">
						{turn.label || t("turnUndo.someTurn")}
					</span>
					<span className="block text-2xs text-muted tabular-nums">
						{formatShortDateTime(turn.at)}
						{" · "}
						{reason && files === 0
							? t(`turnUndo.reason.${reason}`)
							: t("runReview.compare.summary", { count: files })}
					</span>
				</span>
				{undone > 0 && (
					<Badge>
						{undone < files
							? t("turnUndo.done", { count: undone })
							: t("turnUndo.undone")}
					</Badge>
				)}
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			</button>
		</li>
	);
}
