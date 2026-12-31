/**
 * 本轮改动卡：挂在一轮最后一段答复下面，列出这一轮改了哪些文件、各增减几行，能就地看代码、看完整对比、撤回。
 * 一轮只有一张（`turn-tail.ts`）。最新一轮展开；后面有了新消息就收成一行，主人自己展开过的不收。
 *
 * - 文件与行数取首尾快照，与撤回动的是同一份；快照没好或拿不到时按编辑记录列文件，不写行数（`turn-card.ts`）。
 * - 撤回只开撤回清单（`openTurnUndo`），预览、确认、规则都在那边；这里不直接改文件。
 * - 收起的一行只用各轮的文件数（整条对话一次请求），展开才取这一轮的文件列表。
 */
import { useQuery } from "@tanstack/react-query";
import {
	type CSSProperties,
	type ReactNode,
	useContext,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { RunChanges, RunFile } from "../../lib/run-changes";
import { newFileDiff } from "../../lib/run-changes";
import type { JsonRecord } from "../../state/message-builder";
import { useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { CodeLines, type CodeRow, parseDiff } from "../../tool-render/parts";
import { isRecord, languageFromPath } from "../../tool-render/util";
import { sessionCwdBefore } from "../embeds/atoms";
import { useOrbOf } from "../thread/ThreadHeader";
import { useTranscriptContext } from "../transcript/context";
import { HoldRowContext, type TurnTailProps } from "../transcript/turn-tail";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import { Button, describeError, Spinner } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import type { GitTurn, GitTurnList } from "./git";
import { useRunReviewHost } from "./RunReviewDialog";
import { ShipResult, ShipStatus } from "./ShipResult";
import { useTurns } from "./TurnUndo";
import {
	CARD_MAX_ROWS,
	type CardFile,
	firstShown,
	recordedFiles,
	snapshotFiles,
	totals,
} from "./turn-card";
import {
	type ShipState,
	useShipBusy,
	useShipOffer,
	useShipState,
} from "./turn-ship";
import {
	hasSnapshots,
	openTurnCompare,
	recordedRun,
	type SnapshotRepo,
	snapshotKey,
	type TurnSnapshot,
	turnReviewOf,
	useTurnSnapshot,
} from "./turn-snapshot";
import {
	askAgentToUndo,
	turnBlocked,
	turnFiles,
	undoneCount,
	undonePaths,
	undosOf,
	useRestoreUndo,
	useTurnList,
	useUndoBlock,
} from "./turn-undo";

/** 主人对一张卡做过的展开收起。行会随虚拟列表卸载，所以记在组件外；刷新页面后回到默认。 */
interface CardUi {
	open?: boolean;
	all?: boolean;
	files?: readonly string[];
}
const cardUi = new Map<string, CardUi>();

/** 快照重拍期间（agent 又动过之后）先照上一次的清单显示，免得行数闪掉、卡片忽高忽低。 */
const lastFiles = new Map<string, readonly CardFile[]>();

/** 一轮的编辑记录：回合的消息引用不变就不重算。 */
const runs = new WeakMap<
	readonly JsonRecord[],
	{ cwd: string | undefined; run: RunChanges }
>();
export function runOf(
	messages: readonly JsonRecord[],
	toolResults: Map<string, JsonRecord>,
	cwd: string | undefined,
): RunChanges {
	const hit = runs.get(messages);
	if (hit && hit.cwd === cwd) return hit.run;
	const run = recordedRun(messages, toolResults, cwd);
	runs.set(messages, { cwd, run });
	return run;
}

function usedTools(messages: readonly JsonRecord[]): boolean {
	return messages.some(
		(m) =>
			Array.isArray(m.content) &&
			m.content.some((b) => isRecord(b) && b.type === "toolCall"),
	);
}

/** 给 `TurnTailContext`：只有动过工具的一轮才可能改文件。 */
export function TurnChangesCard(props: TurnTailProps): ReactNode {
	return usedTools(props.messages) ? <TurnChanges {...props} /> : null;
}

function TurnChanges({ entryId, messages, state }: TurnTailProps): ReactNode {
	const { threadId, toolResults } = useTranscriptContext();
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const partial = useThread(threadId, (s) => s.windowStart > 0);
	const cwd = useThread(
		threadId,
		(s) => sessionCwdBefore(s.entries, undefined) ?? s.thread?.cwd,
	);
	const orb = useOrbOf(threadId);
	const turn = useMemo(() => {
		const ref = turnReviewOf(entries, leaf, (e) => e.entryId === entryId);
		// 开头还没加载进来时不猜是哪一轮
		return ref && (ref.bounded || !partial) ? ref.turn : undefined;
	}, [entries, leaf, entryId, partial]);
	const run = runOf(messages, toolResults, cwd);
	const list = useTurnList(
		threadId,
		false,
		hasSnapshots(orb) && turn !== undefined,
	).data;
	const id = `${threadId}\0${turn ?? entryId}`;
	const [ui, setUi] = useState<CardUi>(() => cardUi.get(id) ?? {});
	const hold = useContext(HoldRowContext);
	const foldKey = `changes:${turn ?? entryId}`;
	const update = (next: CardUi) => {
		hold(foldKey);
		cardUi.set(id, next);
		setUi(next);
	};
	const touched = ui.all || (ui.files?.length ?? 0) > 0;
	const open = ui.open ?? (state !== "old" || touched);
	const git = list?.turns.find((x) => x.turn === turn);
	const ship = useShipState(threadId, turn);
	const shared = {
		id,
		foldKey,
		threadId,
		turn,
		run,
		cwd,
		git,
		undos: list?.undos ?? [],
		ui,
		update,
		ship,
	};
	return open || state !== "old" ? (
		<Card
			{...shared}
			open={open}
			held={state === "held"}
			compact={state === "old"}
			onReview={(file, dialog) =>
				openTurnCompare(threadId, { entryId, messages, toolResults }, dialog, {
					file,
				})
			}
		/>
	) : (
		<Line {...shared} />
	);
}

interface CardProps {
	id: string;
	foldKey: string;
	threadId: string;
	turn: string | undefined;
	run: RunChanges;
	cwd: string | undefined;
	git: GitTurn | undefined;
	undos: GitTurnList["undos"];
	ui: CardUi;
	update(next: CardUi): void;
	/** 交付到哪一步了；没交付过为 null */
	ship: ShipState | null;
}

const baseName = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** 前面几轮：一行带过，点开恢复原样。 */
function Line({
	foldKey,
	threadId,
	turn,
	run,
	git,
	undos,
	ui,
	update,
	ship,
}: CardProps) {
	const { t } = useTranslation();
	const known = git?.repos.some((r) => !r.reason);
	const count = known ? turnFiles(git) : run.files.length;
	const undone = turn ? undoneCount(undos, turn) : 0;
	if (count === 0 && undone === 0) return null;
	// 后来改了名的不写旧名
	const renamed = new Set(
		run.files.flatMap((f) => f.changes.map((c) => c.from)),
	);
	const names = run.files
		.filter((f) => !renamed.has(f.path))
		.slice(0, 3)
		.map((f) => baseName(f.path));
	const line = (
		<button
			type="button"
			data-turn-changes="line"
			data-fold-key={foldKey}
			aria-expanded={false}
			className="group/line flex h-7 pointer-coarse:h-9 max-w-full items-center gap-2 rounded-sm pr-2 pl-0.5 text-left text-muted text-sm transition-colors duration-150 hover:bg-hover hover:text-fg"
			onClick={() => update({ ...ui, open: true })}
		>
			<Icon
				name={undone > 0 ? "undo" : "diff"}
				size={14}
				className="shrink-0 text-faint"
				aria-hidden
			/>
			<span className="shrink-0 font-medium">
				{undone > 0
					? undone < count
						? t("turnCard.undoneSome", { undone, count })
						: t("turnUndo.chip", { count: undone })
					: t(known ? "turnCard.changed" : "turnCard.edited", { count })}
			</span>
			<span className="min-w-0 truncate text-faint text-xs">
				{names.join(t("turnCard.listSep"))}
			</span>
			<Icon
				name="chevronRight"
				size={11}
				className="shrink-0 text-faint"
				aria-hidden
			/>
		</button>
	);
	return ship ? (
		<div className="mt-2">
			<div className="flex min-w-0 items-center gap-1.5">
				{line}
				<span className="shrink-0">
					<ShipStatus threadId={threadId} state={ship} />
				</span>
			</div>
			<ShipResult threadId={threadId} state={ship} />
		</div>
	) : (
		line
	);
}

function Card({
	id,
	foldKey,
	threadId,
	turn,
	run,
	cwd,
	git,
	undos,
	ui,
	update,
	ship,
	open,
	held,
	compact,
	onReview,
}: CardProps & {
	open: boolean;
	/** agent 又在同一轮里动了起来 */
	held: boolean;
	/** 前面几轮里展开着的 */
	compact: boolean;
	onReview(
		file: { mount?: string; path: string } | undefined,
		dialog: boolean,
	): void;
}): ReactNode {
	const { t } = useTranslation();
	const { dialog } = useRunReviewHost(threadId, true);
	const snapshot = useTurnSnapshot(threadId, turn, git?.repos);
	const { files, source } = useCardFiles(id, snapshot, run, cwd);
	const undone = undosOf(undos, turn);
	const back = undonePaths(undone, turn ?? "");
	const gone = (f: CardFile) =>
		back.has(f.key) ||
		(f.change === undefined && [...back].some((k) => k.endsWith(`/${f.path}`)));
	if (files.length === 0) return null;
	const goneCount = files.filter(gone).length;
	const allGone = goneCount === files.length;
	// 部分撤回后，还留着的排在前面
	const rows =
		goneCount > 0 ? [...files].sort((a, b) => +gone(a) - +gone(b)) : files;
	const first = firstShown(rows.length);
	const shown = rows.slice(0, ui.all ? CARD_MAX_ROWS : first);
	const hidden = rows.length - shown.length;
	const { add, del } = totals(files);
	const toggleFile = (key: string) => {
		const cur = ui.files ?? [];
		update({
			...ui,
			files: cur.includes(key) ? cur.filter((k) => k !== key) : [...cur, key],
		});
	};
	const review = (f?: CardFile) =>
		onReview(f?.change && { mount: f.repo?.mount, path: f.path }, dialog);
	// 部分撤回后按撤没撤排，两组混在一起，不分组
	const mixed =
		goneCount === 0 &&
		shown.some((f) => f.known) &&
		shown.some((f) => !f.known);
	return (
		<section
			data-turn-changes="card"
			data-source={source}
			aria-label={t("turnCard.changed", { count: files.length })}
			className="change-card mt-3 flex flex-col rounded-lg p-2"
		>
			<div className="flex min-h-8 min-w-0 items-center gap-1.5 @max-md:contents">
				<button
					type="button"
					data-fold-key={foldKey}
					aria-expanded={open}
					className="flex h-7 min-w-0 items-center gap-2 rounded-sm pr-2.5 pl-1.5 text-left text-sm transition-colors duration-150 hover:bg-hover @max-md:h-9 @max-md:w-full"
					onClick={() => update({ ...ui, open: !open })}
				>
					<span className="grid w-4 shrink-0 place-items-center text-faint">
						<Icon
							name="chevronRight"
							size={13}
							className={`transition-transform duration-150 ${open ? "rotate-90" : ""}`}
							aria-hidden
						/>
					</span>
					<span className="truncate font-semibold text-fg">
						{goneCount === 0
							? t(
									source === "records" ? "turnCard.edited" : "turnCard.changed",
									{ count: files.length },
								)
							: allGone
								? t("turnUndo.chip", { count: goneCount })
								: t("turnCard.undoneSome", {
										undone: goneCount,
										count: files.length,
									})}
					</span>
					{goneCount === 0 && source === "snapshot" && (
						<Counts add={add} del={del} />
					)}
				</button>
				<span className="flex-1 @max-md:hidden" />
				<Actions
					threadId={threadId}
					turn={turn}
					git={git}
					undone={undone}
					allGone={allGone}
					held={held}
					compact={compact}
					ship={ship}
					undoable={
						source !== "records" || snapshot.repos[0]?.code === "not_ready"
					}
					onReview={() => review()}
				/>
			</div>
			{open && (
				<div className="flex flex-col pt-1 @max-md:pt-0">
					{shown.map((f, i) => (
						<div key={f.key}>
							{mixed && !f.known && shown[i - 1]?.known && (
								<p className="m-0 flex h-7 items-center gap-1.5 px-1.5 text-faint text-xs">
									{t("turnUndo.group.other")}
									<span title={t("turnUndo.unsureHint")}>
										{t("turnUndo.unsure")}
									</span>
								</p>
							)}
							<Row
								file={f}
								gone={gone(f)}
								word={
									goneCount > 0 && !allGone
										? t(gone(f) ? "turnUndo.undone" : "turnUndo.keptOne")
										: undefined
								}
								open={ui.files?.includes(f.key) ?? false}
								onToggle={() => toggleFile(f.key)}
							>
								<Preview
									file={f}
									snapshot={snapshot}
									threadId={threadId}
									turn={turn}
									onReview={() => review(f)}
								/>
							</Row>
						</div>
					))}
					{rows.length > first && (
						<More
							all={ui.all === true}
							hidden={hidden}
							total={rows.length}
							names={rows.slice(first, first + 3).map((f) => baseName(f.path))}
							onToggle={() => update({ ...ui, all: !ui.all })}
							onReview={() => review()}
						/>
					)}
				</div>
			)}
			<Note
				threadId={threadId}
				turn={turn}
				git={git}
				snapshot={snapshot}
				files={files}
				source={source}
				held={held}
				undone={goneCount > 0}
			/>
			<ShipResult threadId={threadId} state={ship} />
		</section>
	);
}

/** `snapshot`：净改动；`pending`：快照还没好，先按记录列；`records`：拿不到快照，只有记录。 */
type Source = "snapshot" | "pending" | "records";

export function useCardFiles(
	id: string,
	snapshot: TurnSnapshot,
	run: RunChanges,
	cwd: string | undefined,
): { files: readonly CardFile[]; source: Source } {
	const { repos, status } = snapshot;
	// 各仓库的文件列表引用不变就不重算；仓库可能晚到，个数会变
	const lists = useRef<readonly SnapshotRepo["files"][]>([]);
	if (
		lists.current.length !== repos.length ||
		repos.some((r, i) => r.files !== lists.current[i])
	)
		lists.current = repos.map((r) => r.files);
	const sig = lists.current;
	// biome-ignore lint/correctness/useExhaustiveDependencies: `repos` 每次都是新数组，用 `sig` 代表它
	const live = useMemo(
		() => (status === "ready" ? snapshotFiles(repos, run, cwd) : null),
		[status, run, cwd, sig],
	);
	const recorded = useMemo(() => recordedFiles(run), [run]);
	if (live && (live.length > 0 || recorded.length === 0)) {
		lastFiles.set(id, live);
		return { files: live, source: "snapshot" };
	}
	// 改完又改回去、或改的文件不在仓库里：没有净改动，照实按记录列
	if (live) return { files: recorded, source: "records" };
	const waiting =
		status === "loading" || repos.some((r) => r.code === "incomplete");
	if (!waiting || !snapshot.supported)
		return { files: recorded, source: "records" };
	const last = lastFiles.get(id);
	return last
		? { files: last, source: "snapshot" }
		: { files: recorded, source: "pending" };
}

function Counts({ add, del }: { add: number; del: number }): ReactNode {
	return (
		<span className="flex shrink-0 gap-1.5 font-medium font-mono text-2xs tabular-nums">
			{add > 0 && <span className="text-ok">{`+${add}`}</span>}
			{del > 0 && <span className="text-err">{`−${del}`}</span>}
		</span>
	);
}

/** 按钮：窄处另起一行排满，在清单下面。 */
function Actions({
	threadId,
	turn,
	git,
	undone,
	allGone,
	held,
	compact,
	undoable,
	ship,
	onReview,
}: {
	threadId: string;
	turn: string | undefined;
	git: GitTurn | undefined;
	undone: GitTurnList["undos"];
	allGone: boolean;
	held: boolean;
	compact: boolean;
	undoable: boolean;
	ship: ShipState | null;
	onReview(): void;
}): ReactNode {
	const { t } = useTranslation();
	// 只有最新一轮能从头交付；交付失败的旧卡片由状态按钮再来一次
	const offer = useShipOffer(
		threadId,
		turn,
		git,
		!compact && !allGone && !ship,
	);
	const plain = compact || offer || ship !== null;
	const block = useUndoBlock(threadId);
	const { restore, pending } = useRestoreUndo(threadId);
	const wide =
		"@max-md:h-10.5 @max-md:flex-1 @max-md:border-border @max-md:bg-panel";
	const busy = held || block === "busy";
	const shipBusy = useShipBusy(threadId);
	const canUndo =
		turn !== undefined && undoable && block !== "runner" && block !== "old_env";
	const reason = turnBlocked(git);
	return (
		<div className="flex shrink-0 items-center gap-1 @max-md:order-last @max-md:mt-1.5 @max-md:gap-2">
			{undone.length > 0 ? (
				<Button
					size="sm"
					variant={allGone ? "secondary" : "ghost"}
					className={`${wide} ${allGone ? "" : "@max-md:border"}`}
					disabled={busy || block !== null}
					disabledReason={t(`turnUndo.block.${block ?? "busy"}`)}
					busy={pending !== null}
					// 分几次撤的逐次恢复，到回看里挑
					onClick={() =>
						undone.length === 1 && undone[0]
							? restore(undone[0].id)
							: onReview()
					}
				>
					{t("turnUndo.restore")}
				</Button>
			) : (
				canUndo && (
					<Button
						size="sm"
						variant="ghost"
						className={`${wide} @max-md:border`}
						disabled={busy || reason !== undefined}
						disabledReason={
							reason ? t(`turnUndo.reason.${reason}`) : t("turnUndo.block.busy")
						}
						onClick={() => uiStore.getState().openTurnUndo(threadId, [turn])}
					>
						{t("turnUndo.open")}
					</Button>
				)
			)}
			<Button
				size="sm"
				variant={plain ? "ghost" : "secondary"}
				className={`${wide} ${plain ? "@max-md:border" : ""}`}
				onClick={onReview}
			>
				{t("turnCard.review")}
			</Button>
			{ship ? (
				<ShipStatus
					threadId={threadId}
					state={ship}
					wide="@max-md:h-10.5 @max-md:flex-1"
				/>
			) : (
				offer && (
					<Button
						size="sm"
						variant="primary"
						icon="pullRequest"
						className="@max-md:h-10.5 @max-md:flex-1"
						disabled={held || shipBusy}
						disabledReason={t("turnShip.busy")}
						onClick={() =>
							turn && uiStore.getState().openTurnShip(threadId, turn)
						}
					>
						{t("turnShip.open")}
					</Button>
				)
			)}
		</div>
	);
}

function Row({
	file,
	gone,
	word,
	open,
	onToggle,
	children,
}: {
	file: CardFile;
	gone: boolean;
	/** 撤回过一部分时每行写明撤没撤 */
	word?: string;
	open: boolean;
	onToggle(): void;
	children: ReactNode;
}): ReactNode {
	return (
		<>
			{/* 行与行相接，点得到每一处；底色收在行内，两行之间看着仍有缝 */}
			<button
				type="button"
				data-card-file={file.path}
				aria-expanded={open}
				title={file.path}
				className="group/file relative isolate flex h-8 w-full min-w-0 items-center gap-2 px-1.5 text-left text-sm before:absolute before:inset-x-0 before:inset-y-px before:-z-1 before:rounded-sm before:transition-colors before:duration-150 hover:before:bg-hover active:before:bg-active aria-expanded:before:bg-hover @max-md:h-9"
				onClick={onToggle}
			>
				<FileCells file={file} gone={gone} word={word} />
			</button>
			{open && children}
		</>
	);
}

/** 文件行的内容：图标、路径、状态、增减。外层是带 `group/file` 与 `aria-expanded` 的按钮；交付面板也用。 */
export function FileCells({
	file,
	gone = false,
	word,
}: {
	file: CardFile;
	gone?: boolean;
	word?: string;
}): ReactNode {
	const { t } = useTranslation();
	const { change, path, repo } = file;
	const slash = path.lastIndexOf("/");
	const dir = `${repo?.mount ? `${repo.label} · ` : ""}${path.slice(0, slash + 1)}`;
	return (
		<>
			<span
				className={`relative grid size-4 shrink-0 place-items-center ${gone ? "opacity-55" : ""}`}
			>
				<span className="transition-opacity duration-150 group-hover/file:opacity-0 group-focus-visible/file:opacity-0 group-aria-expanded/file:opacity-0 pointer-coarse:group-hover/file:opacity-100">
					<FileTypeIcon name={path} size={16} />
				</span>
				<Icon
					name="chevronRight"
					size={12}
					aria-hidden
					className="absolute text-faint opacity-0 transition-[opacity,rotate] duration-150 group-hover/file:opacity-100 group-focus-visible/file:opacity-100 group-aria-expanded/file:rotate-90 group-aria-expanded/file:opacity-100 pointer-coarse:group-[:not([aria-expanded=true])]/file:opacity-0"
				/>
			</span>
			<span className="flex min-w-0 whitespace-nowrap">
				{/* 目录先让位，从左边截，留住离文件最近的几级；全让完还不够才截文件名 */}
				<span
					className="min-w-0 truncate text-faint"
					style={{ direction: "rtl" } as CSSProperties}
				>
					<bdi>{dir}</bdi>
				</span>
				<span
					className={`max-w-full shrink-0 truncate ${gone ? "text-faint" : "text-fg"}`}
				>
					{path.slice(slash + 1)}
				</span>
			</span>
			{word ? (
				<span className="shrink-0 text-muted text-xs">{word}</span>
			) : (
				change && <StatusWord change={change} />
			)}
			<span className="flex-1" />
			{!gone && change && <RowCounts file={file} />}
			{!change && file.run && file.run.changes.length > 1 && (
				<span className="shrink-0 text-faint text-xs">
					{t("turnCard.times", { count: file.run.changes.length })}
				</span>
			)}
		</>
	);
}

/** 新建、删除、改名、只改了权限；普通改动不写。 */
export function StatusWord({
	change,
}: {
	change: NonNullable<CardFile["change"]>;
}): ReactNode {
	const { t } = useTranslation();
	const cls = "min-w-0 shrink truncate text-xs";
	switch (change.status) {
		case "added":
		case "untracked":
			return <span className={`${cls} text-ok`}>{t("turnCard.added")}</span>;
		case "deleted":
			return <span className={`${cls} text-err`}>{t("turnCard.deleted")}</span>;
		case "renamed":
			return (
				<span className={`${cls} text-muted`}>
					{t("turnCard.renamed", { from: baseName(change.oldPath ?? "") })}
				</span>
			);
		case "modified":
			return !change.binary &&
				change.additions === 0 &&
				change.deletions === 0 ? (
				<span className={`${cls} text-muted`}>{t("turnCard.mode")}</span>
			) : null;
		default:
			return null;
	}
}

/** 增减各占一列，上下对齐；没有的那边空着。 */
function RowCounts({ file: { change } }: { file: CardFile }): ReactNode {
	const { t } = useTranslation();
	if (change?.binary)
		return (
			<span className="shrink-0 text-faint text-xs">
				{t("turnCard.binary")}
			</span>
		);
	return (
		<span className="grid shrink-0 grid-cols-[5.6ch_4.6ch] gap-1.5 text-right font-medium font-mono text-2xs tabular-nums">
			<span className="text-ok">
				{change?.additions ? `+${change.additions}` : ""}
			</span>
			<span className="text-err">
				{change?.deletions ? `−${change.deletions}` : ""}
			</span>
		</span>
	);
}

function More({
	all,
	hidden,
	total,
	names,
	onToggle,
	onReview,
}: {
	all: boolean;
	hidden: number;
	total: number;
	names: readonly string[];
	onToggle(): void;
	onReview(): void;
}): ReactNode {
	const { t } = useTranslation();
	const cls =
		"relative isolate flex h-8 w-full min-w-0 items-center gap-2 px-1.5 text-left text-fg text-sm before:absolute before:inset-x-0 before:inset-y-px before:-z-1 before:rounded-sm before:transition-colors before:duration-150 hover:before:bg-hover active:before:bg-active @max-md:h-9";
	const icon = (name: "chevronDown" | "chevronUp" | "diff") => (
		<span className="grid w-4 shrink-0 place-items-center text-faint">
			<Icon name={name} size={13} aria-hidden />
		</span>
	);
	return (
		<>
			{all && hidden > 0 && (
				<button type="button" className={cls} onClick={onReview}>
					{icon("diff")}
					{t("turnCard.seeAll", { count: total })}
				</button>
			)}
			<button
				type="button"
				className={cls}
				data-card-more=""
				aria-expanded={all}
				onClick={onToggle}
			>
				{icon(all ? "chevronUp" : "chevronDown")}
				<span className="shrink-0">
					{all ? t("turnCard.less") : t("turnCard.more", { count: hidden })}
				</span>
				{!all && (
					<span className="min-w-0 truncate text-faint text-xs">
						{names.join(t("turnCard.listSep"))}
						{hidden > names.length && t("turnCard.etc")}
					</span>
				)}
			</button>
		</>
	);
}

/** 卡片底部最多一句：正在变、撤不了的原因，或拿不到完整对比。 */
function Note({
	threadId,
	turn,
	git,
	snapshot,
	files,
	source,
	held,
	undone,
}: {
	threadId: string;
	turn: string | undefined;
	git: GitTurn | undefined;
	snapshot: TurnSnapshot;
	files: readonly CardFile[];
	source: Source;
	held: boolean;
	undone: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const label = useTurns(threadId).find((x) => x.id === turn)?.label;
	const block = useUndoBlock(threadId);
	const undoable = block !== "runner" && block !== "old_env";
	const line = (body: ReactNode, title?: string) => (
		<p
			data-card-note=""
			title={title}
			className="m-0 flex min-h-7 items-center gap-2 px-1.5 text-muted text-xs"
		>
			{body}
		</p>
	);
	if (held)
		return line(
			<>
				<Spinner size={12} />
				{t("turnCard.running")}
			</>,
		);
	if (undone) return null;
	const first = snapshot.repos[0];
	if (source === "records")
		return !snapshot.supported ||
			snapshot.status === "ready" ||
			first?.code === "not_ready"
			? null
			: line(t("turnCard.noCompare"), snapshot.reason);
	const reason = undoable ? turnBlocked(git) : undefined;
	if (reason && reason !== "incomplete")
		return line(
			<>
				<span>
					{t("turnCard.cannot", { reason: t(`turnUndo.reason.${reason}`) })}
				</span>
				<Button
					size="sm"
					variant="ghost"
					onClick={() =>
						askAgentToUndo(threadId, [label || t("turnUndo.someTurn")], t)
					}
				>
					{t("turnUndo.ask")}
				</Button>
			</>,
		);
	const part = undoable ? git?.repos.filter((r) => r.reason) : undefined;
	if (part?.length)
		return line(
			part
				.map((r) =>
					t("turnCard.repoCannot", {
						repo: r.mount ?? t("turnCard.mainRepo"),
						reason: t(`turnUndo.reason.${r.reason ?? "missing"}`),
					}),
				)
				.join(t("turnUndo.semicolon")),
		);
	if (files.every((f) => !f.known))
		return line(t("turnUndo.unsure"), t("turnUndo.unsureHint"));
	return null;
}

/** 就地看这个文件的改动；长的先给一段。 */
export function Preview({
	file,
	snapshot,
	threadId,
	turn,
	onReview,
}: {
	file: CardFile;
	snapshot: Pick<TurnSnapshot, "load">;
	threadId: string;
	turn: string | undefined;
	/** 省略时不给「在改动里打开」 */
	onReview?(): void;
}): ReactNode {
	const { t } = useTranslation();
	const { change, repo } = file;
	const orbId = useOrbOf(threadId)?.id;
	const q = useQuery({
		queryKey: [...snapshotKey(orbId, threadId, repo?.mount, turn), file.path],
		queryFn: ({ signal }) =>
			snapshot.load(
				repo as NonNullable<typeof repo>,
				change as NonNullable<typeof change>,
				signal,
				undefined,
			),
		enabled: change !== undefined && repo !== undefined && !change.binary,
		staleTime: Number.POSITIVE_INFINITY,
		retry: false,
	});
	const patch = change ? q.data?.patch : recordedPatch(file.run);
	const lines = useMemo(() => codeRows(patch), [patch]);
	const empty =
		change?.binary || q.data?.kind === "binary"
			? t("turnCard.binaryHint")
			: q.data?.kind === "large"
				? t("turnCard.large")
				: change?.status === "renamed"
					? t("turnCard.renameOnly")
					: change
						? t("turnCard.noText")
						: t("turnCard.noRecord");
	return (
		<div
			data-card-preview=""
			className="tv-card tx-enter mt-1 mb-2 overflow-hidden rounded-md bg-panel py-1.5"
		>
			{q.isError ? (
				<p className="m-0 px-2 py-1 text-muted text-xs">
					{describeError(q.error, t)}
				</p>
			) : q.isLoading ? (
				<div className="px-2 py-1">
					<Skeleton variant="text" />
				</div>
			) : lines.length > 0 ? (
				<CodeLines
					rows={lines}
					lang={languageFromPath(file.path)}
					maxLines={22}
					signs
				/>
			) : (
				<p className="m-0 px-2 py-1 text-muted text-xs">{empty}</p>
			)}
			{change && onReview && (
				<div className="flex justify-end px-1.5 pt-1">
					<Button size="sm" variant="ghost" onClick={onReview}>
						{t("turnCard.openInReview")}
					</Button>
				</div>
			)}
		</div>
	);
}

/** 去掉文件头与 `@@` 行号（路径、改名卡片上已经写了）：开头的不画，中间的画成跳过一段，带函数名的留着。 */
function codeRows(patch: string | undefined): CodeRow[] {
	const all = parseDiff(patch ?? "");
	const rows = all.slice(
		Math.max(
			0,
			all.findIndex((r) => r.kind === "hunk"),
		),
	);
	const out: CodeRow[] = [];
	for (const r of rows)
		if (r.kind !== "hunk" || !r.text.startsWith("@@")) out.push(r);
		else if (out.length > 0) out.push({ kind: "gap", text: "" });
	return out;
}

function recordedPatch(run: RunFile | undefined): string {
	return (run?.changes ?? [])
		.map(
			(c) => c.diff ?? (c.content === undefined ? "" : newFileDiff(c.content)),
		)
		.filter(Boolean)
		.join("\n");
}
