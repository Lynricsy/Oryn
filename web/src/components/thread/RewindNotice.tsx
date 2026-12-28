/**
 * 对话回退之后的说明条：回退只动对话，离开的几轮改过的文件还在工作区里，从这里去看、去撤。
 * 主人再发一条消息、撤销回退、或点叉之后收起；之后仍能在「改动 → 按轮查看」里找到。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useThread } from "../../state/stores";
import { TURN_LIST, uiStore, useUi } from "../../state/ui";
import { useTurns } from "../changes/TurnUndo";
import {
	canUndo,
	fullyUndone,
	turnBlocked,
	turnRun,
	useTurnList,
} from "../changes/turn-undo";
import type { Turn } from "../changes/turns";
import { Icon } from "../ui/icons";
import { Button, IconButton } from "../ui/primitives";
import { spokeSince } from "./rewind";
import { useOrbOf } from "./ThreadHeader";

export function RewindNotice({ threadId }: { threadId: string }): ReactNode {
	const left = useUi((s) => s.rewound[threadId]);
	const orb = useOrbOf(threadId);
	const spoke = useThread(
		threadId,
		(s) => left !== undefined && spokeSince(s.entries, left.seq),
	);
	if (!left || spoke || !canUndo(orb)) return null;
	return <LeftTurns threadId={threadId} ids={left.turns} />;
}

function LeftTurns({
	threadId,
	ids,
}: {
	threadId: string;
	ids: readonly string[];
}): ReactNode {
	const { t } = useTranslation();
	const turns = useTurns(threadId).filter(
		(x) => ids.includes(x.id) && !x.current,
	);
	const list = useTurnList(threadId, false);
	const orb = useOrbOf(threadId);
	if (turns.length === 0) return null;
	const git = new Map(list.data?.turns.map((x) => [x.turn, x]));
	// 有快照的按快照算（含命令改的），否则看编辑记录；还在问环境时先不出现，免得闪一下
	const changed = (x: Turn) =>
		git.get(x.id)?.repos.some((r) => r.files > 0 || r.reason) ??
		turnRun(x, undefined).files.length > 0;
	if (orb?.state === "ready" && list.isPending) return null;
	const undos = list.data?.undos ?? [];
	const touched = turns.filter(
		(x) => changed(x) && !fullyUndone(git.get(x.id), undos),
	);
	if (touched.length === 0) return null;
	const can = touched.filter((x) => !turnBlocked(git.get(x.id)));
	return (
		<div
			role="status"
			data-testid="rewind-notice"
			className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 bg-accent/6 py-2 pr-2 pl-3.5 text-sm first:rounded-t-[calc(var(--r-xl)-1px)]"
		>
			<Icon
				name="undo"
				size={16}
				aria-hidden
				className="shrink-0 text-accent"
			/>
			<div className="min-w-0 flex-1 basis-36">
				<span className="font-medium">{t("turnUndo.rewound")}</span>{" "}
				<span className="text-muted text-xs">
					{t("turnUndo.rewoundTurns", { count: touched.length })}
				</span>
			</div>
			<Button
				size="sm"
				onClick={() =>
					can.length > 0
						? uiStore.getState().openTurnUndo(
								threadId,
								can.map((x) => x.id),
								TURN_LIST,
							)
						: uiStore.getState().openTurnList(threadId)
				}
			>
				{t("turnUndo.review")}
			</Button>
			<IconButton
				icon="close"
				size={14}
				box="sm"
				label={t("common.dismiss")}
				onClick={() => uiStore.getState().setRewound(threadId, null)}
			/>
		</div>
	);
}
