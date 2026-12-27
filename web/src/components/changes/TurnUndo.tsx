/**
 * 撤回某几轮文件改动的界面：确认前的清单（`UndoReview`）、撤过之后的说明与恢复（`UndoneNotices`）、
 * 回看底部的入口（`UndoBar`）。清单在回看原来的位置展开，不另弹窗；窄屏同一份布局，按钮固定在底部。
 */
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type ReactNode, type Ref, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatShortDateTime } from "../../lib/format";
import { reviewRepoLabel } from "../../state/review-drafts";
import { useThread } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { type RunReviewSel, uiStore } from "../../state/ui";
import { useOrbOf } from "../thread/ThreadHeader";
import { Callout } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button, Checkbox, EmptyState, IconButton } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { FileChangeLabel, FileDiff } from "./FileDiff";
import {
	type GitFileChange,
	type GitTurnList,
	getTurnUndoDiff,
	previewTurnUndo,
	STATUS_LETTER,
	STATUS_TONE,
	type TurnUndoItem,
	type TurnUndoRecord,
	type TurnUndoRepo,
	undoTurns,
} from "./git";
import { PopNote } from "./PopNote";
import {
	askAgentToUndo,
	countFiles,
	editedPaths,
	fileKey,
	patchUndos,
	refreshTurns,
	undoError,
	useOnScreen,
	useRestoreUndo,
	useTurnList,
	useUndoBlock,
	wasEdited,
} from "./turn-undo";
import { type Turn, turnsOf } from "./turns";

const REFRESH = { n: 0, bg: false };

/** 清单里写的是这一轮做过什么，撤回动作正好相反。 */
const TURN_STATUS: Record<
	TurnUndoItem["file"]["action"],
	GitFileChange["status"]
> = {
	modify: "modified",
	delete: "added",
	create: "deleted",
	rename: "renamed",
};

interface Row {
	key: string;
	repo: TurnUndoRepo;
	item: TurnUndoItem;
	edited: boolean;
	/** 默认勾不勾 */
	on: boolean;
}

export function useTurns(threadId: string): Turn[] {
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	return useMemo(() => turnsOf(entries, leaf), [entries, leaf]);
}

function rowsOf(
	repos: readonly TurnUndoRepo[],
	edited: ReadonlyMap<string, ReadonlySet<string>>,
): Row[] {
	return repos.flatMap((repo) =>
		repo.items.map((item) => {
			const known = !!item.byAgent || wasEdited(repo, item.file, edited);
			return {
				key: fileKey(repo.mount, item.file.path),
				repo,
				item,
				edited: known,
				// 没有记录的多半是命令启动的程序改的，默认也撤；这期间主人存过文件、或有别的线程在跑，就说不准是谁改的
				on: known || !repo.mixed,
			};
		}),
	);
}

export function UndoReview({
	threadId,
	review,
}: {
	threadId: string;
	review: RunReviewSel;
}): ReactNode {
	const { t } = useTranslation();
	const client = useQueryClient();
	const ids = review.undo ?? [];
	const orbId = useOrbOf(threadId)?.id;
	const block = useUndoBlock(threadId);
	const all = useTurns(threadId);
	const threadCwd = useThread(threadId, (s) => s.thread?.cwd);
	const entries = useThread(threadId, (s) => s.entries);
	const preview = useQuery({
		queryKey: ["turn-undo-preview", orbId, threadId, ...ids],
		queryFn: ({ signal }) =>
			previewTurnUndo({ orbId: orbId as string, threadId }, ids, signal),
		enabled: orbId !== undefined && block === null,
		// 每次打开都重新看；打开着的时候不悄悄换掉主人正在看的清单，过期由确认时的核对发现
		staleTime: Number.POSITIVE_INFINITY,
		gcTime: 0,
		retry: false,
	});
	const [choice, setChoice] = useState<Record<string, boolean>>({});
	const [open, setOpen] = useState<string | null>(null);
	const [sending, setSending] = useState(false);
	const [failure, setFailure] = useState<string | null>(null);

	const turns = all.filter((x) => ids.includes(x.id));
	const edited = editedPaths(turns, entries, threadCwd);
	const repos = preview.data?.repos ?? [];
	const rows = rowsOf(repos, edited);
	const kept = rows.filter(
		(r) => r.item.status === "conflict" || r.item.status === "blocked",
	);
	const ready = rows.filter((r) => r.item.status === "ready");
	const picked = ready.filter((r) => choice[r.key] ?? r.on);
	const label = (id: string) =>
		turns.find((x) => x.id === id)?.label || t("turnUndo.someTurn");
	const missing = repos.flatMap((r) =>
		r.unavailable.map((m) => ({ ...m, mount: r.mount })),
	);
	const close = () => {
		// 写入期间主人可能已经打开了别的清单，那份不关
		const ui = uiStore.getState();
		if (ui.runReview[threadId]?.undo === review.undo)
			ui.closeTurnUndo(threadId);
	};
	const { restore } = useRestoreUndo(threadId);
	const onScreen = useOnScreen();
	// 撤完回到的页面靠它显示结果卡片：从菜单直接进来时还没读过，先读好
	const list = useTurnList(threadId, false);
	const listed = useRef(false);
	listed.current = list.data !== undefined;

	const submit = async () => {
		if (!orbId || !preview.data) return;
		setSending(true);
		setFailure(null);
		try {
			const select = repos.flatMap((r) => {
				const paths = picked
					.filter((x) => x.repo === r)
					.map((x) => x.item.file.path);
				return paths.length > 0 ? [{ mount: r.mount, paths }] : [];
			});
			const rec = await undoTurns(
				{ orbId, threadId },
				{ turns: ids, token: preview.data.token, select },
			);
			patchUndos(client, orbId, (undos) => [...undos, rec]);
			// 清单还开着时，关掉它就看到带「恢复」的结果卡片；写入期间把面板关了、切走了，或列表没读到时才另外提示
			if (!onScreen.current || !listed.current)
				showToast({
					text: t("turnUndo.done", { count: countFiles(rec) }),
					action: { label: t("turnUndo.restore"), run: () => restore(rec.id) },
				});
			uiStore.getState().setRewound(threadId, null);
			close();
		} catch (e) {
			const { stale, text } = undoError(e, t);
			if (stale) {
				setOpen(null);
				const { error } = await preview.refetch();
				setFailure(t(error ? "turnUndo.staleOnly" : "turnUndo.stale"));
			} else setFailure(text);
		} finally {
			// 等不到应答时也可能已经写完了
			refreshTurns(client, orbId);
			setSending(false);
		}
	};

	const shown = rows.find((r) => r.key === open);
	if (shown && orbId)
		return (
			<UndoFile
				threadId={threadId}
				orbId={orbId}
				row={shown}
				onBack={() => setOpen(null)}
			/>
		);

	// 主人这期间存过文件，或同一环境有别的线程在跑
	const mixed = repos.some((r) => r.mixed);
	const group = (
		title: string,
		list: Row[],
		{ note, hint, off }: { note?: string; hint?: string; off?: boolean } = {},
	) =>
		list.length > 0 && (
			<section className="px-1.5 pt-2.5 pb-1">
				<div className="flex items-baseline gap-2 px-2 pb-1 text-xs">
					<h3 className="m-0 font-medium text-fg" title={hint}>
						{title}
					</h3>
					<span className="min-w-0 flex-1 text-2xs text-muted" title={hint}>
						{note}
					</span>
					<span className="text-2xs text-faint tabular-nums">
						{off
							? list.length
							: `${list.filter((r) => picked.includes(r)).length} / ${list.length}`}
					</span>
				</div>
				<ul>
					{list.map((r) => (
						<UndoRow
							key={r.key}
							row={r}
							checked={off ? undefined : picked.includes(r)}
							disabled={sending}
							onCheck={(v) => setChoice((c) => ({ ...c, [r.key]: v }))}
							onOpen={() => setOpen(r.key)}
						/>
					))}
				</ul>
			</section>
		);

	return (
		<div className="flex h-full min-h-0 flex-col" data-turn-undo="">
			<div className="flex min-h-9 shrink-0 items-center gap-1.5 border-border border-b px-2 py-1">
				<IconButton
					icon="back"
					label={t("common.cancel")}
					disabled={sending}
					onClick={close}
				/>
				<Icon name="undo" size={14} className="shrink-0 text-faint" />
				<span className="min-w-0 truncate font-medium text-sm">
					{ids.length === 1
						? t("turnUndo.title")
						: t("turnUndo.titleMany", { count: ids.length })}
				</span>
			</div>
			<div className="min-h-0 flex-1 overflow-y-auto">
				{(failure || missing.length > 0) && (
					<div className="flex flex-col gap-2 px-3 pt-3">
						{failure && (
							<Callout tone="err" role="alert">
								{failure}
							</Callout>
						)}
						{missing.length > 0 && (
							<Callout
								tone="neutral"
								icon="info"
								title={t("turnUndo.missingTitle")}
								actions={
									<Button
										size="sm"
										onClick={() =>
											askAgentToUndo(
												threadId,
												[...new Set(missing.map((m) => m.turn))].map(label),
												t,
											)
										}
									>
										{t("turnUndo.ask")}
									</Button>
								}
							>
								{missing.map((m) => (
									<p key={`${m.mount ?? ""}\0${m.turn}`} className="m-0">
										{[
											repos.length > 1 && reviewRepoLabel({ mount: m.mount }),
											ids.length > 1 && `「${label(m.turn)}」`,
											t(`turnUndo.reason.${m.reason}`),
										]
											.filter(Boolean)
											.join(t("turnUndo.colon"))}
									</p>
								))}
							</Callout>
						)}
					</div>
				)}
				{block && !preview.data ? (
					<div className="p-6">
						<EmptyState icon="undo" title={t(`turnUndo.block.${block}`)} />
					</div>
				) : preview.error ? (
					<div className="p-3">
						<LoadError query={preview} />
					</div>
				) : !preview.data ? (
					<div className="p-3" aria-busy="true">
						<p className="mt-0 mb-2 text-muted text-xs">
							{t("turnUndo.checking")}
						</p>
						<Skeleton variant="rows" count={4} />
					</div>
				) : (
					<>
						{group(t("turnUndo.group.kept"), kept, { off: true })}
						{group(
							t("turnUndo.group.edited"),
							ready.filter((r) => r.edited),
						)}
						{group(
							t(mixed ? "turnUndo.group.mixed" : "turnUndo.group.other"),
							ready.filter((r) => !r.edited),
							mixed
								? { hint: t("turnUndo.mixedHint") }
								: {
										note: t("turnUndo.unsure"),
										hint: t("turnUndo.unsureHint"),
									},
						)}
						{ready.length === 0 && kept.length === 0 && (
							<div className="p-6">
								<EmptyState
									icon="undo"
									title={t(
										rows.length > 0
											? "turnUndo.alreadyBack"
											: "turnUndo.nothing",
									)}
								/>
							</div>
						)}
					</>
				)}
			</div>
			<div className="flex shrink-0 items-center gap-2 border-border border-t px-3 py-2.5">
				<Button size="sm" disabled={sending} onClick={close}>
					{t("common.cancel")}
				</Button>
				<span className="min-w-0 flex-1 text-right text-2xs text-muted">
					{block && preview.data
						? t(`turnUndo.block.${block}`)
						: picked.length > 0 && picked.length < ready.length + kept.length
							? t("turnUndo.partial")
							: null}
				</span>
				<Button
					size="sm"
					variant="primary"
					busy={sending || preview.isFetching}
					disabled={
						picked.length === 0 || block !== null || preview.error !== null
					}
					title={t("turnUndo.scope")}
					onClick={() => void submit()}
				>
					{t("turnUndo.submit", { count: picked.length })}
				</Button>
			</div>
		</div>
	);
}

function UndoRow({
	row,
	checked,
	disabled,
	onCheck,
	onOpen,
}: {
	row: Row;
	disabled: boolean;
	/** 不能撤的不给勾选框 */
	checked: boolean | undefined;
	onCheck(v: boolean): void;
	onOpen(): void;
}): ReactNode {
	const { t } = useTranslation();
	const { file, status, reason, merged, saved } = row.item;
	const s = TURN_STATUS[file.action];
	const blocked = status === "blocked";
	const notes = [
		status === "conflict" && t("turnUndo.conflict"),
		blocked && t(`turnUndo.blocked.${reason ?? "content"}`),
		merged && t("turnUndo.merged"),
		saved && t("turnUndo.saved"),
		// 文件和同名目录互换过的，几个路径绑在一起：全部写出来
		file.paths.length > (file.oldPath ? 2 : 1) &&
			t("turnUndo.bound", { files: file.paths.join("、") }),
		row.repo.mount && t("turnUndo.linked", { name: row.repo.mount }),
	].filter(Boolean);
	return (
		<li
			className="flex min-h-8 pointer-coarse:min-h-11 items-center gap-2 rounded-md px-2 py-1 hover:bg-hover/60"
			data-undo-file={file.path}
		>
			{checked === undefined ? (
				<span aria-hidden className="w-4 shrink-0" />
			) : (
				<Checkbox
					checked={checked}
					disabled={disabled}
					aria-label={file.path}
					onChange={(e) => onCheck(e.currentTarget.checked)}
				/>
			)}
			<span
				role="img"
				aria-label={t(`changes.status.${s}`)}
				title={t(`changes.status.${s}`)}
				className={`inline-grid h-4 w-4 shrink-0 place-items-center rounded-xs font-mono font-semibold text-2xs ${STATUS_TONE[s]}`}
			>
				{STATUS_LETTER[s]}
			</span>
			<button
				type="button"
				disabled={blocked}
				title={
					blocked
						? t(`turnUndo.blockedHint.${reason ?? "content"}`)
						: t("turnUndo.openDiff")
				}
				className="min-w-0 flex-1 text-left"
				onClick={onOpen}
			>
				<span className="flex min-w-0">
					<FileChangeLabel
						file={{ path: file.path, oldPath: file.oldPath } as GitFileChange}
					/>
				</span>
				{notes.length > 0 && (
					<span className="block text-2xs text-muted">
						{notes.join(t("turnUndo.semicolon"))}
					</span>
				)}
			</button>
			<span
				className="shrink-0 text-2xs text-muted"
				title={file.action === "create" ? t("turnUndo.modeNote") : undefined}
			>
				{status === "conflict"
					? t("turnUndo.seeBoth")
					: blocked
						? null
						: t(`turnUndo.action.${file.action}`)}
			</span>
		</li>
	);
}

/** 点开一个文件：能撤的看撤回会带来的变化，冲突的看这一轮之后又改了什么。 */
function UndoFile({
	threadId,
	orbId,
	row: { repo, item },
	onBack,
}: {
	threadId: string;
	orbId: string;
	row: Row;
	onBack(): void;
}): ReactNode {
	const { t } = useTranslation();
	const { path, oldPath, action } = item.file;
	const later = item.status === "conflict";
	const from = later ? item.end : repo.now;
	const to = later ? repo.now : repo.target;
	// 从现在改回原来：新旧名字对调
	const file = {
		path: later ? path : (oldPath ?? path),
		oldPath: later ? undefined : oldPath && path,
		status: later
			? "modified"
			: ((
					{ delete: "deleted", create: "added" } as Partial<
						Record<typeof action, GitFileChange["status"]>
					>
				)[action] ?? TURN_STATUS[action]),
	} as GitFileChange;
	const target = { orbId, threadId, mount: repo.mount };
	return (
		<div className="flex h-full min-h-0 flex-col">
			<div className="flex shrink-0 items-center gap-1.5 border-border border-b px-3 py-1.5 text-2xs text-muted">
				{t(later ? "turnUndo.diffLater" : "turnUndo.diffAfter")}
			</div>
			<div className="min-h-0 flex-1">
				<FileDiff
					target={{ ...target, scope: { scope: "all" } }}
					file={file}
					refresh={REFRESH}
					onBack={onBack}
					source={{
						key: `undo:${from}:${to}`,
						repo: reviewRepoLabel({ mount: repo.mount }),
						load: (f, signal, context) =>
							getTurnUndoDiff(
								target,
								{ from: from as string, to: to as string },
								f,
								signal,
								context,
							),
					}}
				/>
			</div>
		</div>
	);
}

/** 上次撤回做到一半中断过：已经退回，说一声；中断后又被改过的没有动。 */
export function InterruptedNotice({
	list,
	turn,
}: {
	list: GitTurnList | undefined;
	/** 只在涉及这一轮时说 */
	turn?: string;
}): ReactNode {
	const { t } = useTranslation();
	const cut = list?.interrupted;
	if (!cut || (turn && !cut.turns.includes(turn))) return null;
	const left = cut.left.flatMap((r) => r.paths);
	return (
		<Callout
			tone="warn"
			title={t(
				cut.restore
					? "turnUndo.interruptedRestore"
					: "turnUndo.interruptedTitle",
				{ time: formatShortDateTime(cut.at) },
			)}
		>
			{left.length > 0
				? t("turnUndo.interruptedLeft", { files: left.join("、") })
				: t("turnUndo.interruptedDone")}
		</Callout>
	);
}

/** 还没恢复的撤回：撤了几个、什么时候，以及「恢复」。`left` 是这一轮里没撤的文件。 */
export function UndoneNotices({
	threadId,
	records,
	left = [],
	listed,
}: {
	threadId: string;
	records: readonly TurnUndoRecord[];
	left?: readonly string[];
	/** 文件已经列在旁边：只有一次撤回、又只涉及这一轮时，不再写一遍 */
	listed?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { restore, pending } = useRestoreUndo(threadId);
	const block = useUndoBlock(threadId);
	return records.map((rec, i) => (
		<Callout
			key={rec.id}
			tone="neutral"
			icon="check"
			title={t("turnUndo.undoneAt", {
				count: countFiles(rec),
				time: formatShortDateTime(rec.at),
			})}
			actions={
				<Button
					size="sm"
					icon="redo"
					pending={pending === rec.id}
					// 一次只恢复一份：别的卡片等这次有了结果再点
					disabled={block !== null || pending !== null}
					title={block ? t(`turnUndo.block.${block}`) : undefined}
					onClick={() => restore(rec.id)}
				>
					{t("turnUndo.restore")}
				</Button>
			}
		>
			{listed && records.length === 1 && turnsIn(rec) === 1 ? null : (
				<>
					<RecordFiles rec={rec} />
					{!listed && i === 0 && left.length > 0 && (
						<p className="m-0">
							{t("turnUndo.leftFiles", {
								count: left.length,
								files: left.slice(0, 3).join("、"),
							})}
						</p>
					)}
				</>
			)}
		</Callout>
	));
}

const turnsIn = (rec: TurnUndoRecord) =>
	new Set(rec.repos.flatMap((r) => r.files.flatMap((f) => f.turns))).size;

/** 这次撤回了哪些文件：几个的直接写出来，多了收起。恢复是整次一起恢复，点之前要能看清。 */
function RecordFiles({ rec }: { rec: TurnUndoRecord }): ReactNode {
	const { t } = useTranslation();
	const files = rec.repos.flatMap((r) =>
		r.files.map((f) => {
			// 改名写成「旧 → 新」；几个路径绑在一起的全部写出来
			const name =
				f.paths.length > (f.oldPath ? 2 : 1)
					? f.paths.join(" + ")
					: f.oldPath
						? `${f.oldPath} → ${f.path}`
						: f.path;
			return r.mount ? `${r.mount}: ${name}` : name;
		}),
	);
	const turns = turnsIn(rec);
	const note = turns > 1 && t("turnUndo.together", { count: turns });
	if (files.length <= 3)
		return (
			<p className="m-0 break-all">
				{[note, files.join("、")].filter(Boolean).join(t("turnUndo.semicolon"))}
			</p>
		);
	return (
		<details>
			<summary className="w-fit cursor-pointer select-none">
				{note
					? `${note}${t("turnUndo.semicolon")}${t("turnUndo.showFiles")}`
					: t("turnUndo.showFiles")}
			</summary>
			<ul className="mt-0.5 max-h-40 overflow-y-auto break-all font-mono text-2xs">
				{files.map((f) => (
					<li key={f}>{f}</li>
				))}
			</ul>
		</details>
	);
}

interface UndoEntry {
	threadId: string;
	turns: readonly Pick<Turn, "id" | "label">[];
	/** 这几轮本身撤不了的原因（已翻译） */
	reason?: string;
}

/** 入口的状态：`text` 是现在撤不了的原因；`ask` 给出时可以让 agent 去撤。 */
function useUndoEntry({ threadId, turns, reason }: UndoEntry) {
	const { t } = useTranslation();
	const block = useUndoBlock(threadId);
	const why = block && block !== "busy" ? t(`turnUndo.block.${block}`) : reason;
	return {
		text: why ?? (block ? t("turnUndo.block.busy") : undefined),
		label:
			turns.length === 1
				? t("turnUndo.open")
				: t("turnUndo.openMany", { count: turns.length }),
		open: () =>
			uiStore.getState().openTurnUndo(
				threadId,
				turns.map((x) => x.id),
			),
		ask:
			why !== undefined &&
			(() =>
				askAgentToUndo(
					threadId,
					turns.map((x) => x.label),
					t,
				)),
	};
}

/** 回看抬头里的入口；撤不了时按钮还在，点了说原因。 */
export function UndoButton({
	compact,
	...entry
}: UndoEntry & {
	/** 只留图标 */
	compact?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { text, label, open, ask } = useUndoEntry(entry);
	const button = (p: {
		onClick(): void;
		ref?: Ref<HTMLButtonElement>;
		"aria-expanded"?: boolean;
	}) => {
		const dim = text === undefined ? "" : "text-faint";
		return compact ? (
			<IconButton icon="undo" label={label} className={dim} {...p} />
		) : (
			<Button size="sm" variant="ghost" icon="undo" className={dim} {...p}>
				{label}
			</Button>
		);
	};
	if (text === undefined) return button({ onClick: open });
	return (
		<PopNote align="end" trigger={button}>
			{text}
			{ask && (
				<Button size="sm" onClick={ask}>
					{t("turnUndo.ask")}
				</Button>
			)}
		</PopNote>
	);
}

/** 底部的入口（手机的回看、按轮列表）；撤不了时按钮还在，原因写在旁边。 */
export function UndoBar({
	bare,
	...entry
}: UndoEntry & {
	/** 放进已有的底栏里：不带自己的边框 */
	bare?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { text, label, open, ask } = useUndoEntry(entry);
	return (
		<div
			className={`flex items-center gap-2 ${bare ? "min-w-0 flex-1" : "shrink-0 border-border border-t px-3 py-2"}`}
		>
			<span className="min-w-0 flex-1 text-2xs text-muted">{text}</span>
			{ask && (
				<Button size="sm" variant="ghost" onClick={ask}>
					{t("turnUndo.ask")}
				</Button>
			)}
			<Button
				size="sm"
				icon="undo"
				disabled={text !== undefined}
				onClick={open}
			>
				{label}
			</Button>
		</div>
	);
}
