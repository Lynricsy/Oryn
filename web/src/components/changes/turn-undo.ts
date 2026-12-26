/**
 * 撤回某几轮的文件改动：能不能撤、撤过哪些、恢复，以及从转录里认出哪些文件有编辑记录。
 * 判断与写入都在 orb 里（`git/turn-undo`），这里只决定默认勾哪些、把结果说清楚。
 */
import {
	type QueryClient,
	type UseQueryResult,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Entry, type Orb } from "../../api/client";
import { runFileAbsPath } from "../../lib/run-changes";
import { insertIntoComposer } from "../../state/composer-drafts";
import { useIndex, useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import type { RunReviewSel } from "../../state/ui";
import { sessionCwdBefore } from "../embeds/atoms";
import { useOrbOf } from "../thread/ThreadHeader";
import { describeError } from "../ui/primitives";
import {
	type GitTurn,
	type GitTurnList,
	listTurns,
	restoreTurnUndo,
	type TurnUndoReason,
	type TurnUndoRecord,
	type TurnUndoRepo,
} from "./git";
import { hasToolCall, recordedRun, turnReviewOf } from "./turn-snapshot";
import type { Turn } from "./turns";

const FEATURE = "turn-undo";

/** 环境能不能撤回；冻结的环境不带特性列表，当作可以，点了由它自己回答。 */
export function canUndo(orb: Orb | undefined): boolean {
	return (
		orb !== undefined &&
		orb.state !== "deleted" &&
		orb.kind !== "runner" &&
		(orb.features?.includes(FEATURE) ?? true)
	);
}

/** 现在不能撤的原因，与这一轮本身无关；`busy` 会自己好。 */
export function useUndoBlock(
	threadId: string,
): "runner" | "old_env" | "busy" | null {
	const orb = useOrbOf(threadId);
	// 与控制面同一口径：同一环境里任何线程在跑都不行
	const busy = useIndex(
		(s) =>
			orb !== undefined &&
			Object.values(s.threads).some(
				(t) => t.orbId === orb.id && t.state !== "idle" && t.state !== "error",
			),
	);
	if (orb?.kind === "runner") return "runner";
	if (!canUndo(orb)) return "old_env";
	return busy ? "busy" : null;
}

const turnsKey = (orbId: string | undefined) => ["git-turns", orbId];

/** 各轮与撤回记录；`undos` 只要后者（便宜，转录里每一轮的标记都用它）。环境没在跑时不请求，也不唤醒它。 */
export function useTurnList(
	threadId: string,
	undos: boolean,
	enabled = true,
): UseQueryResult<GitTurnList> {
	const orb = useOrbOf(threadId);
	const orbId = orb?.id;
	return useQuery({
		queryKey: [...turnsKey(orbId), threadId, undos],
		queryFn: ({ signal }) =>
			listTurns({ orbId: orbId as string, threadId }, undos, signal),
		enabled: enabled && canUndo(orb) && orb?.state === "ready",
		staleTime: 10_000,
		retry: false,
	});
}

export function refreshTurns(client: QueryClient, orbId: string): void {
	void client.invalidateQueries({ queryKey: turnsKey(orbId) });
}

/** 这一轮在哪个仓库都撤不了时的原因（取主仓库的）；还有能撤的、或列表里没有它时为 undefined。 */
export function turnBlocked(
	turn: GitTurn | undefined,
): TurnUndoReason | undefined {
	return turn?.repos.every((r) => r.reason) ? turn.repos[0]?.reason : undefined;
}

export function fileKey(mount: string | undefined, path: string): string {
	return `${mount ?? ""}\0${path}`;
}

/** 这几次撤回涉及的全部路径（改名的新旧名字都算），键见 `fileKey`。 */
export function undonePaths(records: readonly TurnUndoRecord[]): Set<string> {
	const out = new Set<string>();
	for (const rec of records)
		for (const r of rec.repos)
			for (const f of r.files)
				for (const p of f.paths) out.add(fileKey(r.mount, p));
	return out;
}

/** 某次工具调用所在的那一轮，已经撤回的文件数；没撤过为 0。 */
export function useUndoneIn(
	threadId: string,
	callId: string | undefined,
): number {
	const undos = useTurnList(threadId, true).data?.undos;
	const any = !!undos?.length && callId !== undefined;
	const turn = useThread(threadId, (s) =>
		any
			? turnReviewOf(s.entries, s.leafEntryId, hasToolCall(callId))?.turn
			: undefined,
	);
	if (!undos || !turn) return 0;
	return undos
		.flatMap((u) => u.repos.flatMap((r) => r.files))
		.filter((f) => f.turns.includes(turn)).length;
}

export function countFiles(rec: TurnUndoRecord): number {
	return rec.repos.reduce((n, r) => n + r.files.length, 0);
}

/** 这几轮里编辑工具改过的文件（绝对路径）；命令改的、子 agent 改的不在其中。 */
export function editedPaths(
	turns: readonly Turn[],
	cwd: string | undefined,
): Set<string> {
	const out = new Set<string>();
	for (const t of turns)
		for (const f of turnRun(t, cwd).files) {
			out.add(runFileAbsPath(f.path, cwd));
			for (const c of f.changes)
				if (c.from) out.add(runFileAbsPath(c.from, cwd));
		}
	return out;
}

export function turnRun(turn: Turn, cwd: string | undefined) {
	return recordedRun(
		turn.messages as Parameters<typeof recordedRun>[0],
		turn.toolResults as Parameters<typeof recordedRun>[1],
		cwd,
	);
}

export function turnReviewSel(
	turn: Turn,
	entries: readonly Entry[],
	threadCwd: string | undefined,
): RunReviewSel {
	const cwd = sessionCwdBefore(entries, undefined) ?? threadCwd;
	return {
		key: turn.id,
		turn: turn.id,
		startedAt: turn.at,
		cwd,
		run: turnRun(turn, cwd),
		compare: true,
	};
}

/**
 * 这些路径里有编辑工具改过的。长对话只加载了末尾时不知道工作目录，记录里的相对路径补不全：agent 默认就在主仓库里，按主仓库算。
 */
export function wasEdited(
	repo: Pick<TurnUndoRepo, "root" | "mount">,
	paths: readonly string[],
	edited: ReadonlySet<string>,
): boolean {
	return paths.some(
		(p) => edited.has(`${repo.root}/${p}`) || (!repo.mount && edited.has(p)),
	);
}

/** 撤回接口的错误：`stale` 表示清单过期、一个文件也没写，应当重看；其余给一句话。 */
export function undoError(
	error: unknown,
	t: TFunction,
): { stale: boolean; text: string } {
	const code = error instanceof ApiError ? error.code : undefined;
	if (code === "turn_undo_stale" || code === "turn_undo_changed")
		return { stale: true, text: t("turnUndo.stale") };
	if (code === "agent_working")
		return { stale: false, text: t("turnUndo.block.busy") };
	return { stale: false, text: describeError(error, t) };
}

/** 恢复一次撤回；结果用提示条说明，撤回之后又改过的文件不动。 */
export function useRestoreUndo(threadId: string): {
	restore(id: string): void;
	pending: string | null;
} {
	const { t } = useTranslation();
	const client = useQueryClient();
	const orbId = useOrbOf(threadId)?.id;
	const [pending, setPending] = useState<string | null>(null);
	const restore = useCallback(
		(id: string) => {
			if (!orbId) return;
			setPending(id);
			restoreTurnUndo({ orbId, threadId }, id)
				.then(({ restored, kept }) => {
					const left = kept.reduce((n, r) => n + r.paths.length, 0);
					showToast({
						text:
							left > 0
								? t("turnUndo.restoredSome", { count: restored, left })
								: t("turnUndo.restored", { count: restored }),
					});
				})
				.catch((e: unknown) =>
					showToast({ tone: "err", text: undoError(e, t).text }),
				)
				.finally(() => {
					setPending(null);
					refreshTurns(client, orbId);
				});
		},
		[client, orbId, t, threadId],
	);
	return { restore, pending };
}

/** 撤不了时改由 agent 动手：把话写进输入框，发不发由主人定。 */
export function askAgentToUndo(
	threadId: string,
	labels: readonly string[],
	t: TFunction,
): void {
	insertIntoComposer(
		threadId,
		labels.length === 1
			? t("turnUndo.askText", { turn: labels[0] })
			: t("turnUndo.askTextMany", {
					turns: labels.map((l) => `「${l}」`).join("、"),
				}),
	);
}
