/**
 * 房间的共享白板（M46）：侧栏「白板」页的内容。
 * - 查看：Markdown 渲染当前版本，标明最近一次是谁、何时改的（恢复的版本注明恢复自哪一版）；空白板一句话加「编辑」。
 * - 编辑：整体改写，按字符计数（去首尾空白后至多 4000，超出禁用保存）；保存带上开始编辑时的版本作 `baseVersion`。
 *   ⌘ / Ctrl + Enter 保存，Esc 取消编辑；改过之后取消先确认。改过没存的草稿留在组件外（`useKeptDraft`）：换分页、收起侧栏、
 *   换页后回来接着写；保存途中又改过就留在编辑。
 * - 冲突（409 `board_conflict`，或编辑中白板已被别人更新）：草稿保留，提示后二选一：「载入最新版」丢掉草稿换成最新正文，
 *   「基于最新版继续」把 `baseVersion` 换成最新、草稿不动。
 * - 历史：保留的版本（至多 20 版）从新到旧，可展开看正文；非当前版本可「恢复这一版」（作为新的一版，`baseVersion` = 当前版本）。
 * - 房间已归档时只读：没有编辑与恢复。
 */
import { type ReactNode, useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	isBoardConflict,
	ROOM_BOARD_MAX,
	type Room,
	type RoomBoard,
	useRestoreRoomBoard,
	useRoomBoard,
	useRoomBoardVersions,
} from "../../api/room-queries";
import { confirmDiscard } from "../../lib/dialog-draft";
import { formatDateTime, formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import { useKeptDraft } from "../../state/kept-drafts";
import { Markdown } from "../markdown/Markdown";
import { RailEmpty } from "../rail/parts";
import { MD_SIZE } from "../transcript/NoticeLine";
import { Icon } from "../ui/icons";
import { Button, describeError, IconButton, TextArea } from "../ui/primitives";
import {
	EmptyLine,
	LoadError,
	type ReadQuery,
	Skeleton,
} from "../ui/QueryState";
import { useRoomEmbeds } from "./room-embeds";
import { useRoomBoardWrite } from "./room-writes";

/** 编辑中的白板。 */
interface Edit {
	text: string;
	/** 保存时带的 `baseVersion` */
	base: number;
	/** 开始编辑（或上次保存、换到最新版）时的正文，据此判断改没改过 */
	baseText: string;
}

const editOf = (b: RoomBoard, text = b.text): Edit => ({
	text,
	base: b.version,
	baseText: b.text,
});

export function RoomBoardPane({
	room,
	nameOf,
}: {
	room: Room;
	nameOf: (botId: string) => string;
}): ReactNode {
	const { t } = useTranslation();
	const archived = room.archivedAt !== undefined;
	const board = useRoomBoard(room.id);
	const [history, setHistory] = useState(false);
	const versions = useRoomBoardVersions(room.id, history);
	const put = useRoomBoardWrite(room.id);
	const restore = useRestoreRoomBoard(room.id);
	const [kept, setKept] = useKeptDraft<Edit | null>(
		`room-board:${room.id}`,
		null,
	);
	// 打开了编辑、还没改过：不算草稿，离开就算了
	const [fresh, setFresh] = useState<Edit | null>(null);
	const fieldId = useId();
	const latest = board.data;
	const { refetch } = board;

	// 房间说白板已有更新的版本（实时推送之外的兜底）：重拉白板
	const behindRoom = latest !== undefined && room.boardVersion > latest.version;
	useEffect(() => {
		if (behindRoom) void refetch();
	}, [behindRoom, refetch]);

	const authorOf = (b: RoomBoard) =>
		b.authorKind === "bot" ? nameOf(b.botId ?? "") : t("rooms.owner");
	const edit = archived ? null : (kept ?? fresh);
	const dirty = edit !== null && edit.text !== edit.baseText;
	const hold = (next: Edit | null) => {
		const changed = next !== null && next.text !== next.baseText;
		setKept(changed ? next : null);
		setFresh(changed ? null : next);
	};
	const close = () => {
		put.reset();
		hold(null);
	};
	const cancel = async () => {
		if (!dirty || (await confirmDiscard(t))) close();
	};
	const count = [...(edit?.text ?? "").trim()].length;
	const over = count - ROOM_BOARD_MAX;
	const save = () => {
		if (!edit || over > 0 || put.pending) return;
		if (!dirty) return close();
		const { text, base } = edit;
		// 草稿在组件外：等结果时离开了这一页，存好后也要去掉
		void put.run({ text, baseVersion: base })?.then(
			(saved) => {
				// 保存途中又改过：留在编辑，从刚存下的这一版接着改
				const rest = (now: Edit | null) =>
					now && now.text !== text
						? { text: now.text, base: saved.version, baseText: text }
						: null;
				setKept(rest);
				setFresh(rest);
			},
			// 原因由 `put.error` 显示，离开再回来也在
			() => undefined,
		);
	};

	if (!latest)
		return (
			<div className="px-4 pt-2">
				{board.isPending ? (
					<Skeleton variant="text" count={5} />
				) : (
					<LoadError query={board} />
				)}
			</div>
		);

	if (edit) {
		// 编辑中白板已被别人更新（推送重拉，或保存撞了 409 之后重拉到的）
		const behind = !put.pending && latest.version !== edit.base;
		return (
			<div className="flex flex-col gap-2 px-4 pt-1">
				{(behind || isBoardConflict(put.error)) && (
					<div
						role="alert"
						data-testid="room-board-conflict"
						className="flex flex-col gap-2 rounded-lg border border-border bg-inset px-3 py-2.5 text-sm"
					>
						<p className="flex items-start gap-1.5 text-fg">
							<Icon name="alert" size={13} className="mt-[3px] shrink-0" />
							{behind
								? t("rooms.board.conflict", { n: latest.version })
								: t("rooms.board.conflictFetching")}
						</p>
						{behind && (
							<>
								<details className="text-muted">
									<summary className="cursor-pointer text-xs">
										{t("rooms.board.latestPreview")}
									</summary>
									<BoardText text={latest.text} botId={latest.botId} />
								</details>
								<div className="flex flex-wrap gap-2">
									<Button
										size="sm"
										onClick={() => {
											put.reset();
											hold(editOf(latest));
										}}
									>
										{t("rooms.board.loadLatest")}
									</Button>
									<Button
										size="sm"
										onClick={() => {
											put.reset();
											hold(editOf(latest, edit.text));
										}}
									>
										{t("rooms.board.keepDraft")}
									</Button>
								</div>
							</>
						)}
					</div>
				)}
				<label htmlFor={fieldId} className="sr-only">
					{t("rooms.board.label")}
				</label>
				<TextArea
					id={fieldId}
					mono={false}
					autoFocus
					rows={14}
					data-draft-kept=""
					value={edit.text}
					placeholder={t("rooms.board.placeholder")}
					className="min-h-48 resize-y text-sm leading-relaxed"
					onChange={(e) => hold({ ...edit, text: e.target.value })}
					onKeyDown={(e) => {
						if (isImeKeyEvent(e.nativeEvent)) return;
						if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
							e.preventDefault();
							save();
						} else if (e.key === "Escape") {
							// 只退出编辑
							e.preventDefault();
							e.stopPropagation();
							void cancel();
						}
					}}
				/>
				{put.error && !isBoardConflict(put.error) && (
					<p role="alert" className="text-err text-xs">
						{t("rooms.saveFailed")} · {describeError(put.error, t)}
					</p>
				)}
				<div className="flex items-center gap-2">
					<span
						data-testid="room-board-count"
						className={`mr-auto text-2xs tabular-nums ${over > 0 ? "text-err" : "text-faint"}`}
					>
						{over > 0
							? t("rooms.board.tooLong", { n: over })
							: t("rooms.board.count", { n: count, max: ROOM_BOARD_MAX })}
					</span>
					<Button onClick={() => void cancel()}>{t("common.cancel")}</Button>
					<Button
						variant="primary"
						busy={put.pending}
						disabled={over > 0}
						onClick={save}
					>
						{t("rooms.save")}
					</Button>
				</div>
			</div>
		);
	}

	if (history)
		return (
			<div className="flex flex-col gap-2 px-4">
				<div>
					<Button
						size="sm"
						variant="ghost"
						icon="back"
						className="-ml-2"
						onClick={() => setHistory(false)}
					>
						{t("rooms.board.back")}
					</Button>
				</div>
				<BoardHistory
					query={versions}
					current={latest.version}
					archived={archived}
					authorOf={authorOf}
					restoring={restore.isPending ? restore.variables?.version : undefined}
					restoreError={restore.error}
					onRestore={(version) =>
						restore.mutate(
							{ version, baseVersion: latest.version },
							{ onSuccess: () => setHistory(false) },
						)
					}
				/>
			</div>
		);

	const start = () => {
		put.reset();
		hold(editOf(latest));
	};
	return (
		<div data-testid="room-board-view">
			{latest.version > 0 && (
				<div className="flex min-h-8 items-center gap-1 pr-2 pl-4">
					<div className="min-w-0 flex-1">
						<BoardMeta board={latest} author={authorOf(latest)} />
					</div>
					<IconButton
						icon="history"
						label={t("rooms.board.history")}
						onClick={() => setHistory(true)}
					/>
					{!archived && (
						<IconButton
							icon="edit"
							label={t("rooms.board.edit")}
							onClick={start}
						/>
					)}
				</div>
			)}
			{latest.text ? (
				<div className="px-4 pt-2">
					<BoardText text={latest.text} botId={latest.botId} />
				</div>
			) : (
				<RailEmpty
					{...(latest.version === 0 && !archived
						? { action: t("rooms.board.edit"), onAction: start }
						: {})}
				>
					{t("rooms.board.empty")}
				</RailEmpty>
			)}
		</div>
	);
}

function BoardText({
	text,
	botId,
}: {
	text: string;
	/** 写这一版的 Bot；主人写的不给 */
	botId?: string;
}): ReactNode {
	const embedsOf = useRoomEmbeds();
	return (
		<div className={`min-w-0 text-fg ${MD_SIZE}`}>
			<Markdown text={text} embeds={embedsOf(botId)} />
		</div>
	);
}

/** 一版的出处：`v3 · 写手 · 5 分钟前`，恢复的另注「恢复自 v2」。 */
function BoardMeta({
	board,
	author,
}: {
	board: RoomBoard;
	author: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<p
			data-testid="room-board-meta"
			className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-faint text-xs"
		>
			<span className="font-medium text-muted tabular-nums">
				{t("rooms.board.version", { n: board.version })}
			</span>
			<span
				title={
					board.updatedAt !== undefined
						? formatDateTime(board.updatedAt)
						: undefined
				}
			>
				{board.updatedAt !== undefined
					? t("rooms.board.updated", {
							name: author,
							time: formatRelative(board.updatedAt),
						})
					: author}
			</span>
			{board.restoredFrom !== undefined && (
				<span>{t("rooms.board.restoredFrom", { n: board.restoredFrom })}</span>
			)}
		</p>
	);
}

function BoardHistory({
	query,
	current,
	archived,
	authorOf,
	restoring,
	restoreError,
	onRestore,
}: {
	query: ReadQuery<{ items: RoomBoard[] }>;
	current: number;
	archived: boolean;
	authorOf: (b: RoomBoard) => string;
	/** 正在恢复的版本 */
	restoring: number | undefined;
	restoreError: unknown;
	onRestore: (version: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [shown, setShown] = useState<ReadonlySet<number>>(() => new Set());
	const toggle = (v: number) =>
		setShown((s) => {
			const next = new Set(s);
			if (!next.delete(v)) next.add(v);
			return next;
		});
	const items = query.data?.items;
	if (!items)
		return query.error ? (
			<LoadError query={query} />
		) : (
			<Skeleton variant="rows" />
		);
	return (
		<div className="flex flex-col gap-2">
			<LoadError query={query} />
			{restoreError !== null && (
				<p role="alert" className="text-err text-xs">
					{isBoardConflict(restoreError)
						? t("rooms.board.restoreConflict")
						: `${t("rooms.board.restoreFailed")} · ${describeError(restoreError, t)}`}
				</p>
			)}
			{items.length === 0 ? (
				<EmptyLine>{t("rooms.board.versionsEmpty")}</EmptyLine>
			) : (
				<ul
					data-testid="room-board-versions"
					className="flex flex-col divide-y divide-border"
				>
					{items.map((v) => {
						const open = shown.has(v.version);
						const isCurrent = v.version === current;
						return (
							<li
								key={v.version}
								data-version={v.version}
								className="flex flex-col gap-2 py-2.5"
							>
								<div className="flex min-w-0 items-center gap-2">
									<button
										type="button"
										aria-expanded={open}
										aria-label={
											open
												? t("rooms.board.hideText", { n: v.version })
												: t("rooms.board.showText", { n: v.version })
										}
										className="flex min-w-0 flex-1 items-center gap-1.5 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-accent/40"
										onClick={() => toggle(v.version)}
									>
										<Icon
											name={open ? "chevronDown" : "chevronRight"}
											size={12}
											className="shrink-0 text-faint"
										/>
										<BoardMeta board={v} author={authorOf(v)} />
									</button>
									{isCurrent ? (
										<span className="shrink-0 rounded-sm border border-border px-1.5 text-2xs text-muted leading-4">
											{t("rooms.board.current")}
										</span>
									) : (
										!archived && (
											<Button
												size="sm"
												icon="rotateCcw"
												disabled={restoring !== undefined}
												onClick={() => onRestore(v.version)}
											>
												{t("rooms.board.restore")}
											</Button>
										)
									)}
								</div>
								{open &&
									(v.text ? (
										<div className="rounded-lg bg-inset px-3 py-2">
											<BoardText text={v.text} botId={v.botId} />
										</div>
									) : (
										<p className="text-faint text-xs">
											{t("rooms.board.blank")}
										</p>
									))}
							</li>
						);
					})}
				</ul>
			)}
		</div>
	);
}
