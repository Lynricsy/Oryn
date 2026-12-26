/**
 * 整轮折叠行上的本轮改动芯片（T02 第一阶段，经 `TurnFoldSlotContext` 挂上，不改 Transcript.tsx）：
 * K = 改动文件数，M = 改动次数（`lib/run-changes.ts`）。K=0 不显示；K=1 只写「M 次改动」；
 * K≥2 写「K 个文件 · M 次改动」，此时折叠行自己的「编辑了 N 个文件」让给芯片（`ownsFileCount`），文件数只出现一次。
 * 线程页里只在回合进行中显示，停下后交给回答末尾的改动卡；协调对话没有改动卡，一直显示。
 * 点按在右栏 Changes 标签里打开这一轮的回看（`RunReview`）；对话没有右栏或右栏没有 Changes 标签时开在弹层里
 * （`RunReviewDialog`，由 `ThreadScreen` 挂载）。进行中的回合有了新改动、而打开的正是这一轮时，回看跟着更新。
 * 改动计数与折叠行同一口径（`facts.ts`）：部分操作被拒、其余已落地的编辑也算改动。
 */
import { type ReactNode, useContext, useEffect, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { collectRunChanges } from "../../lib/run-changes";
import { useThread } from "../../state/stores";
import { type RunReviewSel, uiStore, useUi } from "../../state/ui";
import { sessionCwdBefore } from "../embeds/atoms";
import { useTranscriptContext } from "../transcript/context";
import type {
	TurnFoldSlot,
	TurnFoldSlotProps,
} from "../transcript/TurnFoldLine";
import { TurnTailContext } from "../transcript/turn-tail";
import { Icon } from "../ui/icons";
import { useRunReviewHost } from "./RunReviewDialog";
import { hasToolCall, withTurn } from "./turn-snapshot";
import { useUndoneIn } from "./turn-undo";

function RunChangesChip({
	fold,
	facts,
	panel,
}: TurnFoldSlotProps & { panel: boolean }): ReactNode {
	const { t } = useTranslation();
	const { threadId } = useTranscriptContext();
	// 与内嵌引用同一口径：Core 会话的工作目录（session 条目）优先，没有时取线程 cwd（runner）；普通 orb 线程靠前者
	const cwd = useThread(
		threadId,
		(s) => sessionCwdBefore(s.entries, undefined) ?? s.thread?.cwd,
	);
	const { dialog } = useRunReviewHost(threadId, panel);
	const run = useMemo(
		() => collectRunChanges(fold.calls, facts, cwd),
		[fold.calls, facts, cwd],
	);
	const sel = useMemo<RunReviewSel>(
		() => ({
			key: fold.key,
			startedAt: fold.startedAt,
			cwd,
			run,
			...(dialog ? { dialog } : {}),
		}),
		[fold.key, fold.startedAt, cwd, run, dialog],
	);
	const open = useUi((s) => s.runReview[threadId]?.key === fold.key);
	useEffect(() => {
		if (open) uiStore.getState().refreshRunReview(threadId, sel);
	}, [open, threadId, sel]);
	const undone = useUndoneIn(threadId, fold.calls[0]?.id);
	const hasCard = useContext(TurnTailContext) !== null;
	const files = run.files.length;
	// 说完一段答复后由它下面的改动卡列出（`TurnChangesCard`），又动起来时卡片也还在，这里不再写一遍
	if (
		(hasCard && (!fold.live || fold.settled)) ||
		(files === 0 && undone === 0)
	)
		return null;
	return (
		<button
			type="button"
			data-run-changes=""
			aria-current={open || undefined}
			title={t("runReview.open")}
			className={`inline-flex h-6 shrink-0 items-center gap-1 rounded-full border px-2 text-2xs tabular-nums transition-colors duration-150 ${open ? "border-accent/40 bg-accent/10 text-fg" : "border-border text-muted hover:bg-hover hover:text-fg"}`}
			onClick={() =>
				withTurn(threadId, hasToolCall(fold.calls[0]?.id), (ref) =>
					uiStore
						.getState()
						.openRunReview(threadId, { ...sel, turn: ref?.turn }),
				)
			}
		>
			<Icon name={undone > 0 ? "undo" : "diff"} size={12} aria-hidden />
			{undone > 0 ? (
				t("turnUndo.chip", { count: undone })
			) : (
				<>
					{files > 1 && t("toolRender.meta.files", { count: files })}
					{/* 折叠行窄时多个文件只写文件数，把地方让给摘要 */}
					<span className={files > 1 ? "@max-md/fold:hidden" : undefined}>
						{files > 1 && " · "}
						{t("runReview.chipEdits", { count: run.edits })}
					</span>
				</>
			)}
		</button>
	);
}

/** 线程页给整轮折叠行的插槽：进行中是本轮改动芯片，停下后文件由改动卡列出；回看开在右栏 Changes 标签（没有该标签时开在弹层）。 */
export const runChangesSlot: TurnFoldSlot = Object.assign(
	(props: TurnFoldSlotProps): ReactNode => <RunChangesChip {...props} panel />,
	{ ownsFileCount: true, listsFiles: true },
);

/** 没有右栏的协调对话用的插槽：回看总开在弹层里。 */
export const runChangesDialogSlot: TurnFoldSlot = Object.assign(
	(props: TurnFoldSlotProps): ReactNode => (
		<RunChangesChip {...props} panel={false} />
	),
	{ ownsFileCount: true },
);
