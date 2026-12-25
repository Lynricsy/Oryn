/**
 * 房间的共享白板（M46）：页头的入口钮（写过时带 `v{n}` 小标记）与白板对话框。
 * - 查看：Markdown 渲染当前版本，标明最近一次是谁、何时改的（恢复的版本注明恢复自哪一版）；空白板给一句引导。
 * - 编辑：整体改写，按字符计数（去首尾空白后至多 4000，超出禁用保存）；保存带上开始编辑时的版本作 `baseVersion`。
 *   ⌘ / Ctrl + Enter 保存，Esc 取消编辑（不关对话框）。改过之后取消与关闭都先确认；保存途中又改过就留在编辑。
 * - 冲突（409 `board_conflict`，或编辑中白板已被别人更新）：草稿保留，提示后二选一：「载入最新版」丢掉草稿换成最新正文，
 *   「基于最新版继续」把 `baseVersion` 换成最新、草稿不动。
 * - 历史：保留的版本（至多 20 版）从新到旧，可展开看正文；非当前版本可「恢复这一版」（作为新的一版，`baseVersion` = 当前版本）。
 * - 房间已归档时只读：没有编辑与恢复。
 */
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	isBoardConflict,
	ROOM_BOARD_MAX,
	type Room,
	type RoomBoard,
	usePutRoomBoard,
	useRestoreRoomBoard,
	useRoomBoard,
	useRoomBoardVersions,
} from "../../api/room-queries";
import { confirmDiscard, useDialogDraft } from "../../lib/dialog-draft";
import { formatDateTime, formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import { Markdown } from "../markdown/Markdown";
import { MD_SIZE } from "../transcript/NoticeLine";
import { GLASS_PILL_BTN } from "../ui/glass";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	describeError,
	Spinner,
	TextArea,
} from "../ui/primitives";

/** 页头的白板入口：写过时带 `v{n}`。 */
export function RoomBoardButton({
	room,
	compact,
	onOpen,
}: {
	room: Room;
	compact: boolean;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const n = room.boardVersion;
	return (
		<button
			type="button"
			data-testid="room-board-button"
			aria-label={
				n > 0 ? t("rooms.board.openVersion", { n }) : t("rooms.board.open")
			}
			className={
				compact
					? GLASS_PILL_BTN
					: "flex h-8 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-muted text-xs hover:bg-hover hover:text-fg"
			}
			onClick={onOpen}
		>
			<Icon name="fileText" size={compact ? 20 : 15} aria-hidden />
			{!compact && <span>{t("rooms.board.open")}</span>}
			{n > 0 && (
				<span
					aria-hidden
					className={`text-faint tabular-nums ${compact ? "absolute top-1 right-1.5 text-2xs leading-none" : ""}`}
				>
					{t("rooms.board.version", { n })}
				</span>
			)}
		</button>
	);
}

/** 白板对话框；随打开才挂载（每次打开都从查看开始，草稿不沿用）。 */
export function RoomBoardDialog({
	room,
	open,
	onClose,
	nameOf,
}: {
	room: Room;
	open: boolean;
	onClose: () => void;
	nameOf: (botId: string) => string;
}): ReactNode {
	if (!open) return null;
	return <BoardDialog room={room} onClose={onClose} nameOf={nameOf} />;
}

type Mode = "view" | "edit" | "history";

function BoardDialog({
	room,
	onClose,
	nameOf,
}: {
	room: Room;
	onClose: () => void;
	nameOf: (botId: string) => string;
}): ReactNode {
	const { t } = useTranslation();
	const archived = room.archivedAt !== undefined;
	const board = useRoomBoard(room.id);
	const [mode, setMode] = useState<Mode>("view");
	const versions = useRoomBoardVersions(room.id, mode === "history");
	const put = usePutRoomBoard(room.id);
	const restore = useRestoreRoomBoard(room.id);
	const [draft, setDraft] = useState("");
	const [base, setBase] = useState(0);
	/** 开始编辑（或上次保存、换到最新版）时的正文，据此判断改没改过 */
	const [baseText, setBaseText] = useState("");
	const latestDraft = useRef(draft);
	latestDraft.current = draft;
	const fieldId = useId();
	const latest = board.data;
	const { refetch } = board;

	// 房间说白板已有更新的版本（实时推送之外的兜底）：重拉白板
	const behindRoom = latest !== undefined && room.boardVersion > latest.version;
	useEffect(() => {
		if (behindRoom) void refetch();
	}, [behindRoom, refetch]);

	const editing = mode === "edit" && !archived;
	const { dirty, leave } = useDialogDraft(
		editing ? draft : null,
		editing ? baseText : null,
		onClose,
	);
	const authorOf = (b: RoomBoard) =>
		b.authorKind === "bot" ? nameOf(b.botId ?? "") : t("rooms.owner");

	const startEdit = () => {
		if (!latest) return;
		setDraft(latest.text);
		setBaseText(latest.text);
		setBase(latest.version);
		put.reset();
		setMode("edit");
	};
	const cancelEdit = async () => {
		if (dirty && !(await confirmDiscard(t))) return;
		put.reset();
		setMode("view");
	};
	const count = [...draft.trim()].length;
	const over = count - ROOM_BOARD_MAX;
	const save = () => {
		if (over > 0 || put.isPending) return;
		put.mutate(
			{ text: draft, baseVersion: base },
			{
				onSuccess: (saved) => {
					if (latestDraft.current === draft) {
						setMode("view");
						return;
					}
					// 保存途中又改过：留在编辑，从刚存下的这一版接着改
					setBase(saved.version);
					setBaseText(draft);
				},
			},
		);
	};
	// 编辑中白板已被别人更新（推送重拉，或保存撞了 409 之后重拉到的）
	const behind = latest !== undefined && latest.version !== base;
	const conflicted = editing && (behind || isBoardConflict(put.error));
	const takeLatest = (keepDraft: boolean) => {
		if (!latest) return;
		if (!keepDraft) setDraft(latest.text);
		setBaseText(latest.text);
		setBase(latest.version);
		put.reset();
	};

	const footer =
		mode === "history" ? (
			<Button icon="back" onClick={() => setMode("view")}>
				{t("rooms.board.back")}
			</Button>
		) : editing ? (
			<>
				<Button onClick={() => void cancelEdit()}>{t("common.cancel")}</Button>
				<Button
					variant="primary"
					busy={put.isPending}
					disabled={over > 0}
					onClick={save}
				>
					{t("rooms.save")}
				</Button>
			</>
		) : latest ? (
			<>
				{latest.version > 0 && (
					<Button icon="clock" onClick={() => setMode("history")}>
						{t("rooms.board.history")}
					</Button>
				)}
				{!archived && (
					<Button variant="primary" icon="edit" onClick={startEdit}>
						{t("rooms.board.edit")}
					</Button>
				)}
			</>
		) : undefined;

	let body: ReactNode;
	if (!latest) {
		body = board.isPending ? (
			<div className="flex justify-center py-8 text-muted">
				<Spinner size={18} />
			</div>
		) : (
			<p role="alert" className="py-4 text-err text-sm">
				{t("rooms.board.loadFailed")} · {describeError(board.error, t)}
			</p>
		);
	} else if (mode === "history") {
		body = (
			<BoardHistory
				items={versions.data?.items}
				pending={versions.isPending}
				error={versions.error}
				current={latest.version}
				archived={archived}
				authorOf={authorOf}
				restoring={restore.isPending ? restore.variables?.version : undefined}
				restoreError={restore.error}
				onRestore={(version) =>
					restore.mutate(
						{ version, baseVersion: latest.version },
						{ onSuccess: () => setMode("view") },
					)
				}
			/>
		);
	} else if (editing) {
		body = (
			<div className="flex flex-col gap-2">
				{conflicted && (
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
									<BoardText text={latest.text} />
								</details>
								<div className="flex flex-wrap gap-2">
									<Button size="sm" onClick={() => takeLatest(false)}>
										{t("rooms.board.loadLatest")}
									</Button>
									<Button size="sm" onClick={() => takeLatest(true)}>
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
					value={draft}
					placeholder={t("rooms.board.placeholder")}
					className="min-h-48 resize-y text-sm leading-relaxed"
					onChange={(e) => setDraft(e.target.value)}
					onKeyDown={(e) => {
						if (isImeKeyEvent(e.nativeEvent)) return;
						if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
							e.preventDefault();
							save();
						} else if (e.key === "Escape") {
							// 只退出编辑，不让对话框收到 Esc
							e.preventDefault();
							e.stopPropagation();
							void cancelEdit();
						}
					}}
				/>
				<div className="flex items-center gap-2 text-2xs text-faint">
					<span className="min-w-0 flex-1 truncate">
						{t("rooms.board.shortcut")}
					</span>
					<span
						data-testid="room-board-count"
						className={`shrink-0 tabular-nums ${over > 0 ? "text-err" : ""}`}
					>
						{over > 0
							? t("rooms.board.tooLong", { n: over })
							: t("rooms.board.count", { n: count, max: ROOM_BOARD_MAX })}
					</span>
				</div>
				{put.error && !isBoardConflict(put.error) && (
					<p role="alert" className="text-err text-xs">
						{t("rooms.saveFailed")} · {describeError(put.error, t)}
					</p>
				)}
			</div>
		);
	} else {
		body = (
			<div className="flex flex-col gap-3" data-testid="room-board-view">
				{latest.version > 0 && (
					<BoardMeta board={latest} author={authorOf(latest)} />
				)}
				{latest.text ? (
					<BoardText text={latest.text} />
				) : (
					<div className="flex flex-col items-center gap-1.5 py-8 text-center">
						<Icon name="fileText" size={22} className="text-faint" />
						<p className="font-medium text-fg text-sm">
							{t("rooms.board.empty")}
						</p>
						{!archived && (
							<p className="text-muted text-xs">{t("rooms.board.emptyHint")}</p>
						)}
					</div>
				)}
				{archived && (
					<p className="flex items-center gap-1.5 text-faint text-xs">
						<Icon name="lock" size={12} aria-hidden />
						{t("rooms.board.archived")}
					</p>
				)}
			</div>
		);
	}

	return (
		<Dialog
			open
			wide
			unsaved={dirty || put.isPending}
			onClose={leave}
			title={t("rooms.board.title")}
			footer={footer}
		>
			{body}
		</Dialog>
	);
}

function BoardText({ text }: { text: string }): ReactNode {
	return (
		<div className={`min-w-0 text-fg ${MD_SIZE}`}>
			<Markdown text={text} />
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
	items,
	pending,
	error,
	current,
	archived,
	authorOf,
	restoring,
	restoreError,
	onRestore,
}: {
	items: RoomBoard[] | undefined;
	pending: boolean;
	error: unknown;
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
	if (!items)
		return pending ? (
			<div className="flex justify-center py-8 text-muted">
				<Spinner size={18} />
			</div>
		) : (
			<p role="alert" className="py-4 text-err text-sm">
				{t("rooms.board.loadFailed")} · {describeError(error, t)}
			</p>
		);
	return (
		<div className="flex flex-col gap-2">
			{restoreError !== null && (
				<p role="alert" className="text-err text-xs">
					{isBoardConflict(restoreError)
						? t("rooms.board.restoreConflict")
						: `${t("rooms.board.restoreFailed")} · ${describeError(restoreError, t)}`}
				</p>
			)}
			{items.length === 0 ? (
				<p className="py-6 text-center text-muted text-sm">
					{t("rooms.board.versionsEmpty")}
				</p>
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
											<BoardText text={v.text} />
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
