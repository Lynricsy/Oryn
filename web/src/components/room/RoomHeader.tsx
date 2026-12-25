/**
 * 房间页的页头（M46）：房间名（与话题）、白板入口、成员条、设置菜单。
 * - 白板入口：写过白板时带 `v{n}` 小标记，点开白板对话框（查看 / 编辑 / 历史，见 `RoomBoard`）。
 * - 成员条：圆形小头像，在忙的成员带中性的「思考中」点，停用（移出 / Bot 已归档）的灰显；点它打开「成员与设置」。
 * - 设置菜单：改名与话题、调整成员（归档的房间不能改成员）、归档 / 取消归档（直接做，归档后可撤销）。
 * - 手机（compact）：同线程页的三件玻璃（`CompactHeader`），成员与话题在标题胶囊第二行，设置在标题菜单里；右边胶囊两枚钮是
 *   白板与「成员与设置」底部抽屉（`Dialog` 在窄屏即底部抽屉）。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useLayoutEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	type Room,
	type RoomMember,
	useSetRoomArchived,
} from "../../api/room-queries";
import type { ScreenHeaderLayout } from "../../pages/ThreadPage";
import { showToast } from "../../state/toasts";
import { CompactHeader } from "../thread/CompactHeader";
import { CoordinatorHeader } from "../thread/CoordinatorHeader";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	describeError,
	IconButton,
	Menu,
	type MenuItem,
} from "../ui/primitives";
import { MemberAvatar, MemberStack } from "./members";
import { RoomBoardButton, RoomBoardDialog } from "./RoomBoard";
import { RoomMembersDialog, RoomRenameDialog } from "./RoomDialogs";

type Open = "rename" | "members" | "sheet" | "board" | null;

/** 成员状态的一句话：思考中 / 已移出 / Bot 已归档；空闲的活跃成员没有。 */
function memberStatus(m: RoomMember, t: TFunction): string | undefined {
	if (!m.active)
		return m.inactiveReason
			? t(`rooms.inactive.${m.inactiveReason}`)
			: undefined;
	return m.working ? t("rooms.thinkingShort") : undefined;
}

export function RoomHeader({
	intentKey,
	room,
	layout,
	compact,
	nameOf,
}: {
	intentKey?: string;
	room: Room;
	layout: ScreenHeaderLayout;
	compact: boolean;
	nameOf: (botId: string) => string;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState<Open>(null);
	// 只收起浏览用的成员抽屉，不丢白板、名称或成员编辑中的改动。
	useLayoutEffect(() => {
		if (intentKey) setOpen((prev) => (prev === "sheet" ? null : prev));
	}, [intentKey]);
	const archive = useSetRoomArchived(room.id);
	const archived = room.archivedAt !== undefined;
	// 归档随时能恢复：直接做，给一个撤销；取消归档就是恢复本身
	const toggleArchive = async () => {
		try {
			await archive.mutateAsync(!archived);
		} catch {
			return; // 失败显示在页头下方
		}
		if (archived) return;
		showToast({
			text: t("rooms.archivedToast", { name: room.name }),
			action: {
				label: t("rooms.undo"),
				// 点撤销时可能已经离开这个房间，失败要自己说
				run: () =>
					void archive
						.mutateAsync(false)
						.catch((e: unknown) =>
							showToast({ tone: "err", text: describeError(e, t) }),
						),
			},
		});
	};
	const editItems: MenuItem[] = [
		{
			key: "rename",
			icon: "edit",
			label: t("rooms.rename"),
			onSelect: () => setOpen("rename"),
		},
		{
			key: "members",
			icon: "room",
			label: t("rooms.editMembers"),
			disabled: archived,
			onSelect: () => setOpen("members"),
		},
	];
	const archiveItem: MenuItem = {
		key: "archive",
		icon: "archive",
		label: archived ? t("rooms.unarchive") : t("rooms.archive"),
		onSelect: () => void toggleArchive(),
	};
	const memberLabel = room.members
		.map((m) => {
			const status = memberStatus(m, t);
			return status ? `${nameOf(m.botId)}（${status}）` : nameOf(m.botId);
		})
		.join(t("rooms.nameSep"));
	const active = room.members.filter((m) => m.active).length;
	const actions = (
		<div className="flex shrink-0 items-center gap-1">
			<RoomBoardButton room={room} onOpen={() => setOpen("board")} />
			<button
				type="button"
				data-testid="room-member-strip"
				aria-label={`${t("rooms.members")}：${memberLabel}`}
				title={memberLabel}
				className="flex h-8 items-center gap-1 rounded-full px-1.5 hover:bg-hover"
				onClick={() => setOpen("sheet")}
			>
				{room.members.map((m) => (
					<MemberAvatar key={m.botId} member={m} size={22} />
				))}
			</button>
			<Menu
				trigger={(p) => (
					<IconButton {...p} icon="more" label={t("rooms.settings")} />
				)}
				items={[...editItems, archiveItem]}
			/>
		</div>
	);
	const boardLabel = t("rooms.board.open");
	return (
		<>
			{compact ? (
				<CompactHeader
					id={room.id}
					testId="room-header"
					titleTestId="room-title"
					veil={layout.veil}
					safeTop={layout.safeTop}
					chromeLeft={layout.chromeLeft}
					chromeRight={layout.chromeRight}
					title={room.name}
					meta={[
						...(archived
							? [
									<span key="archived" className="shrink-0">
										{t("rooms.archivedBadge")}
									</span>,
								]
							: []),
						<span
							key="members"
							className="inline-flex shrink-0 items-center gap-1 tabular-nums"
						>
							<MemberStack members={room.members} size={14} />
							{active}
						</span>,
						...(room.topic
							? [
									<span
										key="topic"
										className="inline-flex min-w-0 items-center gap-1"
									>
										<span className="truncate">{room.topic}</span>
									</span>,
								]
							: []),
					]}
					error={archive.error ? describeError(archive.error, t) : undefined}
					// 右边两枚钮占了宽度，胶囊与菜单较窄：不用宫格，免得文字被截断
					groups={[
						[
							{
								key: "board",
								icon: "fileText",
								label:
									room.boardVersion > 0
										? `${boardLabel} ${t("rooms.board.version", { n: room.boardVersion })}`
										: boardLabel,
								onSelect: () => setOpen("board"),
							},
							...editItems,
						],
						[archiveItem],
					]}
					native={() => ({
						meta: [
							...(archived ? [{ text: t("rooms.archivedBadge") }] : []),
							{ text: String(active), icon: { symbol: "person.2" } },
							...(room.topic ? [{ text: room.topic }] : []),
						],
					})}
					tools={[
						{
							id: "board",
							icon: "fileText",
							label:
								room.boardVersion > 0
									? t("rooms.board.openVersion", { n: room.boardVersion })
									: boardLabel,
							note:
								room.boardVersion > 0
									? t("rooms.board.version", { n: room.boardVersion })
									: undefined,
							onSelect: () => setOpen("board"),
							attrs: { "data-testid": "room-board-button" },
						},
						{
							id: "members",
							icon: "room",
							label: t("rooms.membersAndSettings"),
							title: memberLabel,
							onSelect: () => setOpen("sheet"),
							attrs: { "data-testid": "room-members-button" },
						},
					]}
				/>
			) : (
				<CoordinatorHeader
					layout={layout}
					title={
						<>
							<h1
								data-testid="room-title"
								className="min-w-0 shrink truncate font-semibold text-sm tracking-tight"
							>
								{room.name}
							</h1>
							{archived && <Badge>{t("rooms.archivedBadge")}</Badge>}
							{room.topic && (
								<span
									className="min-w-0 shrink truncate px-1.5 text-muted text-xs"
									title={room.topic}
								>
									{room.topic}
								</span>
							)}
						</>
					}
					actions={actions}
				/>
			)}
			{!compact && archive.error && (
				<p
					role="alert"
					className="absolute top-full right-3 mt-1 text-err text-xs"
				>
					{describeError(archive.error, t)}
				</p>
			)}
			<Dialog
				open={open === "sheet"}
				onClose={() => setOpen(null)}
				title={t("rooms.membersAndSettings")}
			>
				<div className="flex flex-col gap-4" data-testid="room-sheet">
					{room.topic && <p className="text-muted text-sm">{room.topic}</p>}
					<ul className="flex flex-col gap-1">
						{room.members.map((m) => {
							const status = memberStatus(m, t);
							return (
								<li
									key={m.botId}
									className="flex min-h-10 items-center gap-2.5"
									data-member-row={m.botId}
								>
									<MemberAvatar member={m} size={28} />
									<span
										className={`min-w-0 flex-1 truncate text-sm ${m.active ? "text-fg" : "text-faint"}`}
									>
										{nameOf(m.botId)}
									</span>
									{status && (
										<span className="shrink-0 text-faint text-xs">
											{status}
										</span>
									)}
								</li>
							);
						})}
					</ul>
					<div className="flex flex-wrap gap-2">
						<Button icon="edit" onClick={() => setOpen("rename")}>
							{t("rooms.rename")}
						</Button>
						<Button
							icon="room"
							disabled={archived}
							onClick={() => setOpen("members")}
						>
							{t("rooms.editMembers")}
						</Button>
						<Button
							icon="archive"
							onClick={() => {
								setOpen(null);
								void toggleArchive();
							}}
						>
							{archived ? t("rooms.unarchive") : t("rooms.archive")}
						</Button>
					</div>
				</div>
			</Dialog>
			<RoomRenameDialog
				room={room}
				open={open === "rename"}
				onClose={() => setOpen(null)}
			/>
			<RoomMembersDialog
				room={room}
				open={open === "members"}
				onClose={() => setOpen(null)}
			/>
			<RoomBoardDialog
				room={room}
				open={open === "board"}
				onClose={() => setOpen(null)}
				nameOf={nameOf}
			/>
		</>
	);
}

/** 输入坞托盘里、输入框之上的一节提示（归档、成员不足）。 */
export function RoomDockNotice({
	children,
}: {
	children: ReactNode;
}): ReactNode {
	return (
		<p
			role="status"
			data-testid="room-dock-notice"
			className="flex items-center gap-2 px-5 pt-3 pb-1 text-muted text-xs"
		>
			<Icon name="info" size={13} aria-hidden className="shrink-0" />
			{children}
		</p>
	);
}
