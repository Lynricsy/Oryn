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
import {
	type RefObject,
	useCallback,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { ApiError, type Entry, type Orb, type Thread } from "../../api/client";
import { runFileAbsPath } from "../../lib/run-changes";
import { insertIntoComposer } from "../../state/composer-drafts";
import { getThreadStore, useIndex, useThread } from "../../state/stores";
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
	type TurnUndoItem,
	type TurnUndoReason,
	type TurnUndoRecord,
	type TurnUndoRepo,
	type UndoTarget,
} from "./git";
import {
	hasToolCall,
	recordedPaths,
	recordedRun,
	turnReviewOf,
} from "./turn-snapshot";
import type { Turn } from "./turns";

const FEATURE = "turn-undo";

/** 环境能不能撤回；冻结的环境不带特性列表，当作可以，点了由它自己回答。 */
export function canUndo(orb: Orb | undefined): boolean {
	return (
		orb !== undefined &&
		orb.state !== "deleted" &&
		orb.kind !== "runner" &&
		!orb.coordinator &&
		(orb.features?.includes(FEATURE) ?? true)
	);
}

/** 现在不能撤的原因，与这一轮本身无关；`busy` 会自己好。 */
export function useUndoBlock(
	threadId: string,
): "runner" | "old_env" | "busy" | null {
	const orb = useOrbOf(threadId);
	const busy = useOrbBusy(threadId);
	if (orb?.kind === "runner") return "runner";
	if (!canUndo(orb)) return "old_env";
	return busy ? "busy" : null;
}

/** 与控制面同一口径：同一环境里任何线程在跑都算忙；`free` 挑出不算的。 */
export function useOrbBusy(
	threadId: string,
	free?: (t: Thread) => boolean,
): boolean {
	const orb = useOrbOf(threadId);
	return useIndex(
		(s) =>
			orb !== undefined &&
			Object.values(s.threads).some(
				(t) =>
					t.orbId === orb.id &&
					t.state !== "idle" &&
					t.state !== "error" &&
					!free?.(t),
			),
	);
}

const turnsKey = (orbId: string | undefined) => ["git-turns", orbId];
/** 形状和清单不同（一轮一条），另立一个前缀：`patchUndos` 会改写清单那个前缀下的全部 */
const linesKey = (orbId: string | undefined) => ["git-turn-lines", orbId];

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

/** 一次请求数几轮：小一点，先看到的先出来 */
const LINES_BATCH = 8;
interface LinesJob {
	resolve: (turn: GitTurn | undefined) => void;
	reject: (error: unknown) => void;
}
const waiting = new Map<
	string,
	{
		target: UndoTarget;
		turns: Map<string, LinesJob>;
	}
>();
let counting = false;

/** 攒着一批批数：每一问各自来要，不各发一个请求，也不同时发几个。 */
function countLines(
	target: UndoTarget,
	turn: string,
): Promise<GitTurn | undefined> {
	const key = `${target.orbId} ${target.threadId}`;
	const queue = waiting.get(key) ?? { target, turns: new Map() };
	waiting.set(key, queue);
	if (!counting) {
		counting = true;
		setTimeout(() => void drainLines(), 30);
	}
	return new Promise((resolve, reject) => {
		queue.turns.set(turn, { resolve, reject });
	});
}

/** 快照在，只是这次没比成 */
const missed = (turn: GitTurn | undefined) =>
	turn?.repos.some((r) => r.reason === "timeout" || r.reason === "git_error");

async function drainLines(): Promise<void> {
	for (;;) {
		const next = waiting.entries().next();
		if (next.done) break;
		const [key, { target, turns }] = next.value;
		const batch = [...turns].slice(0, LINES_BATCH);
		for (const [turn] of batch) turns.delete(turn);
		if (turns.size === 0) waiting.delete(key);
		try {
			const list = await listTurns(
				target,
				false,
				undefined,
				batch.map(([turn]) => turn),
			);
			for (const [turn, job] of batch) {
				const got = list.turns.find((x) => x.turn === turn);
				if (missed(got)) job.reject(new Error("turn diff unavailable"));
				else job.resolve(got);
			}
		} catch (error) {
			for (const [, job] of batch) job.reject(error);
		}
	}
	counting = false;
}

/**
 * 一轮增减几行、改得最多的是哪几个文件；`enabled` 为假时只用已经取过的。没有快照时为 `null`，不再问；
 * 断网、没比成的不记，下次打开再问。
 */
export function useTurnLines(
	threadId: string,
	turn: string,
	enabled: boolean,
): GitTurn | null | undefined {
	const orb = useOrbOf(threadId);
	const orbId = orb?.id;
	return useQuery({
		queryKey: [...linesKey(orbId), threadId, turn],
		queryFn: async () =>
			(await countLines({ orbId: orbId as string, threadId }, turn)) ?? null,
		enabled: enabled && canUndo(orb) && orb?.state === "ready",
		staleTime: Number.POSITIVE_INFINITY,
		retry: false,
	}).data;
}

export function refreshTurns(client: QueryClient, orbId: string): void {
	void client.invalidateQueries({ queryKey: turnsKey(orbId) });
	void client.invalidateQueries({ queryKey: linesKey(orbId) });
}

/**
 * agent 停下后，它刚做完的那一轮重新取快照：同一轮里又动起来过的话，先前取到的已经过时。
 * 收拍比回合结束晚一点，这时问到「没拍完」会自己接着问。
 */
export function useRefreshSnapshots(threadId: string): void {
	const client = useQueryClient();
	const orbId = useOrbOf(threadId)?.id;
	const running = useThread(threadId, (s) => s.running);
	const was = useRef(running);
	useEffect(() => {
		const ended = was.current && !running;
		was.current = running;
		if (!ended || !orbId) return;
		const { entries, leafEntryId } = getThreadStore(threadId).getState();
		const turn = turnReviewOf(entries, leafEntryId, () => true)?.turn;
		if (turn)
			void client.invalidateQueries({
				queryKey: ["git-snapshot", orbId, threadId, turn],
			});
		void client.invalidateQueries({
			queryKey: ["turn-ship", orbId, threadId],
		});
		refreshTurns(client, orbId);
	}, [client, orbId, running, threadId]);
}

/** 撤回、恢复成功后先把结果写进已有的列表，不等重新读取：大仓库逐轮数文件要一会儿。 */
export function patchUndos(
	client: QueryClient,
	orbId: string,
	patch: (undos: TurnUndoRecord[]) => TurnUndoRecord[],
): void {
	client.setQueriesData<GitTurnList>({ queryKey: turnsKey(orbId) }, (list) =>
		list ? { ...list, undos: patch(list.undos) } : list,
	);
}

/** 所在的组件还在不在：面板关掉、切到别的标签都会卸载它，请求回来时据此决定要不要另弹提示条。 */
export function useOnScreen(): RefObject<boolean> {
	const ref = useRef(false);
	useEffect(() => {
		ref.current = true;
		return () => {
			ref.current = false;
		};
	}, []);
	return ref;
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

/** 还没恢复的撤回里，真撤了这一轮文件的那几次：一起选了几轮、只勾了其中一轮的文件时，别的轮次不算撤过。 */
export function undosOf(
	records: readonly TurnUndoRecord[],
	turn: string | undefined,
): TurnUndoRecord[] {
	return records.filter((u) =>
		u.repos.some((r) =>
			r.files.some((f) => turn !== undefined && f.turns.includes(turn)),
		),
	);
}

/** 这一轮已经撤回的全部路径（改名的新旧名字都算），键见 `fileKey`。 */
export function undonePaths(
	records: readonly TurnUndoRecord[],
	turn: string,
): Set<string> {
	const out = new Set<string>();
	for (const rec of records)
		for (const r of rec.repos)
			for (const f of r.files)
				if (f.turns.includes(turn))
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
	return undos && turn ? undoneCount(undos, turn) : 0;
}

/** 这一轮此刻撤回着的文件数：先后撤过两次的只算一个，绑成一项的逐个算，改名算一个（与快照的文件数同一口径）。 */
export function undoneCount(
	undos: readonly TurnUndoRecord[],
	turn: string,
): number {
	const seen = new Set<string>();
	for (const u of undos)
		for (const r of u.repos)
			for (const f of r.files)
				if (f.turns.includes(turn))
					for (const p of f.action === "rename" ? [f.path] : f.paths)
						seen.add(fileKey(r.mount, p));
	return seen.size;
}

/** 这一轮改动的文件数（各仓库合计）。 */
export function turnFiles(git: GitTurn | undefined): number {
	return git?.repos.reduce((n, r) => n + r.files, 0) ?? 0;
}

/** 这一轮改的文件都已经撤回了。 */
export function fullyUndone(
	git: GitTurn | undefined,
	undos: readonly TurnUndoRecord[],
): boolean {
	const files = turnFiles(git);
	return !!git && files > 0 && undoneCount(undos, git.turn) >= files;
}

export function countFiles(rec: TurnUndoRecord): number {
	return rec.repos.reduce((n, r) => n + r.files.length, 0);
}

/**
 * 每一轮里编辑工具改过的文件（绝对路径）；命令改的、子 agent 改的不在其中。
 * 相对路径只在知道那一轮的工作目录时才补全，补不全的宁可当作没有记录。
 */
export function editedPaths(
	turns: readonly Turn[],
	entries: readonly Entry[],
	threadCwd: string | undefined,
): Map<string, Set<string>> {
	return new Map(
		turns.map((turn) => {
			const cwd = sessionCwdBefore(entries, turn.id) ?? threadCwd;
			const paths = recordedPaths(
				turn.messages as Parameters<typeof recordedPaths>[0],
				turn.toolResults as Parameters<typeof recordedPaths>[1],
			);
			return [
				turn.id,
				new Set(
					paths
						.map((p) => runFileAbsPath(p, cwd))
						.filter((p) => p.startsWith("/")),
				),
			];
		}),
	);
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

/** 要撤的这几轮里，有没有哪一轮是用编辑工具改它的。只看真改动了它的轮次：别的轮次的记录说明不了这处改动是谁的。 */
export function wasEdited(
	repo: Pick<TurnUndoRepo, "root">,
	file: TurnUndoItem["file"],
	edited: ReadonlyMap<string, ReadonlySet<string>>,
): boolean {
	return file.turns.some((turn) =>
		file.paths.some((p) => edited.get(turn)?.has(`${repo.root}/${p}`)),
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

/**
 * 恢复一次撤回，撤回之后又改过的文件不动。全部恢复时卡片消失就是结果；
 * 有文件没动、或卡片已经不在眼前时用提示条说明。
 */
export function useRestoreUndo(threadId: string): {
	restore(id: string): void;
	pending: string | null;
} {
	const { t } = useTranslation();
	const client = useQueryClient();
	const orbId = useOrbOf(threadId)?.id;
	const [pending, setPending] = useState<string | null>(null);
	const onScreen = useOnScreen();
	const restore = useCallback(
		(id: string) => {
			if (!orbId) return;
			setPending(id);
			restoreTurnUndo({ orbId, threadId }, id)
				.then(({ restored, kept }) => {
					const left = kept.reduce((n, r) => n + r.paths.length, 0);
					if (left === 0) {
						patchUndos(client, orbId, (list) =>
							list.filter((u) => u.id !== id),
						);
						if (onScreen.current) return;
					}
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
		[client, onScreen, orbId, t, threadId],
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
