/**
 * 房间页的页头（M46）：房间名（与话题）、白板入口、成员条、设置菜单。
 * - 白板入口：写过白板时带 `v{n}` 小标记，点开白板对话框（查看 / 编辑 / 历史，见 `RoomBoard`）。
 * - 成员条：圆形小头像，在忙的成员带中性的「思考中」点，停用（移出 / Bot 已归档）的灰显；点它打开「成员与设置」。
 * - 设置菜单：改名与话题、调整成员（归档的房间不能改成员）、归档 / 取消归档（直接做，归档后可撤销）。
 * - 手机（compact）：成员条与菜单收进一枚按钮，点开是「成员与设置」底部抽屉（`Dialog` 在窄屏即底部抽屉）。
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
import { CoordinatorHeader } from "../thread/CoordinatorHeader";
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
	const items: MenuItem[] = [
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
		{
			key: "archive",
			icon: "archive",
			label: archived ? t("rooms.unarchive") : t("rooms.archive"),
			onSelect: () => void toggleArchive(),
		},
	];
	const memberLabel = room.members
		.map((m) => {
			const status = memberStatus(m, t);
			return status ? `${nameOf(m.botId)}（${status}）` : nameOf(m.botId);
		})
		.join(t("rooms.nameSep"));
	const title = (
		<div className="flex min-w-0 flex-1 items-baseline gap-2">
			<h1
				data-testid="room-title"
				className="min-w-0 shrink truncate font-semibold text-fg text-sm"
			>
				{room.name}
			</h1>
			{archived && (
				<span className="shrink-0 rounded-sm border border-border px-1.5 text-2xs text-muted leading-4">
					{t("rooms.archivedBadge")}
				</span>
			)}
			{room.topic && !compact && (
				<span className="min-w-0 flex-1 truncate text-faint text-xs">
					{room.topic}
				</span>
			)}
		</div>
	);
	const board = (
		<RoomBoardButton
			room={room}
			compact={compact}
			onOpen={() => setOpen("board")}
		/>
	);
	const actions = compact ? (
		<div className="flex shrink-0 items-center gap-2">
			{board}
			<button
				type="button"
				data-testid="room-members-button"
				aria-label={t("rooms.membersAndSettings")}
				title={memberLabel}
				className="glass inline-flex h-9 shrink-0 items-center gap-1.5 rounded-full pr-2.5 pl-1.5 text-muted text-xs"
				onClick={() => setOpen("sheet")}
			>
				<MemberStack members={room.members} size={22} />
				<span className="tabular-nums">
					{room.members.filter((m) => m.active).length}
				</span>
			</button>
		</div>
	) : (
		<div className="flex shrink-0 items-center gap-1">
			{board}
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
				items={items}
			/>
		</div>
	);
	return (
		<>
			<CoordinatorHeader layout={layout} title={title} actions={actions} />
			{archive.error && (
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
