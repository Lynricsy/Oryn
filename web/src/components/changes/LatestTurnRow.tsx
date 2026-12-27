/** 信息栏里的一行：最近一轮改了几个文件、加减多少行，点开到「改动」看这一轮。没改文件时不显示。口径与答复下面的改动卡相同。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { sessionCwdBefore } from "../embeds/atoms";
import { useOrbOf } from "../thread/ThreadHeader";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { useRunReviewHost } from "./RunReviewDialog";
import { runOf, useCardFiles } from "./TurnChangesCard";
import { useTurns } from "./TurnUndo";
import { totals } from "./turn-card";
import { hasSnapshots, useTurnSnapshot } from "./turn-snapshot";
import { turnReviewSel, useTurnList } from "./turn-undo";
import type { Turn } from "./turns";

/** 行首最多叠几个文件类型图标。 */
const ICONS = 3;

export function LatestTurnRow({ threadId }: { threadId: string }): ReactNode {
	const turn = useTurns(threadId).findLast((x) => x.current);
	return turn && turn.messages.length > 0 ? (
		<TurnRow key={turn.id} threadId={threadId} turn={turn} />
	) : null;
}

function TurnRow({
	threadId,
	turn,
}: {
	threadId: string;
	turn: Turn;
}): ReactNode {
	const { t } = useTranslation();
	const entries = useThread(threadId, (s) => s.entries);
	const threadCwd = useThread(threadId, (s) => s.thread?.cwd);
	const cwd = sessionCwdBefore(entries, undefined) ?? threadCwd;
	const orb = useOrbOf(threadId);
	const git = useTurnList(threadId, false, hasSnapshots(orb)).data?.turns.find(
		(x) => x.turn === turn.id,
	);
	const snapshot = useTurnSnapshot(threadId, turn.id, git?.repos);
	const run = runOf(turn.messages, turn.toolResults, cwd);
	const { files } = useCardFiles(`${threadId}\0${turn.id}`, snapshot, run, cwd);
	const { dialog } = useRunReviewHost(threadId, true);
	if (files.length === 0) return null;
	const { add, del } = totals(files);
	const names = files
		.slice(0, ICONS)
		.map((f) => f.path.slice(f.path.lastIndexOf("/") + 1));
	return (
		<button
			type="button"
			data-testid="info-turn-changes"
			className="flex min-h-11 w-full items-center gap-2.5 rounded-lg bg-raised px-3 text-left text-[0.84375rem] transition-colors duration-150 hover:bg-hover active:bg-active"
			onClick={() =>
				uiStore.getState().openRunReview(threadId, {
					...turnReviewSel(turn, entries, threadCwd),
					...(dialog ? { dialog } : {}),
				})
			}
		>
			<span aria-hidden className="flex shrink-0 gap-0.5">
				{names.map((name, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 同名文件可能有几个
					<FileTypeIcon key={`${i}:${name}`} name={name} size={18} />
				))}
			</span>
			<span className="min-w-0 flex-1 truncate font-medium">
				{t("panel.turnChanged", { count: files.length })}
			</span>
			{add + del > 0 && (
				<span className="flex shrink-0 gap-1.5 text-xs tabular-nums">
					<span className="text-ok-ink">+{add}</span>
					<span className="text-err">−{del}</span>
				</span>
			)}
			<Icon
				name="chevronRight"
				size={12}
				aria-hidden
				className="shrink-0 text-faint"
			/>
		</button>
	);
}
