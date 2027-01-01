/**
 * 房间页的页头（M46）：房间名（与话题）与侧栏开关。
 * - 侧栏收着时右边有：白板入口（写过时带 `v{n}`，点开侧栏的「白板」页）、成员条（圆形小头像，在忙的带中性的「思考中」点，
 *   停用的灰显；点开侧栏的「现在」页）、设置菜单与侧栏钮（角上写有几张卡等主人批准）。侧栏开着时这些都在侧栏里。
 * - 手机（compact）：同线程页的三件玻璃（`CompactHeader`），成员数与话题在标题胶囊第二行，右边一枚钮进侧栏；
 *   白板、改名、调整成员与归档在标题菜单里。
 * - `side` 为 null：侧栏一直在旁边（双段视口），不给开关。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useContext, useRef } from "react";
import { useTranslation } from "react-i18next";
import type { Room, RoomMember } from "../../api/room-queries";
import {
	NativeHeaderContext,
	useNativeHeaderActive,
	useNativeHeaderPart,
	useNativeHeroAvailable,
	useSlotFrame,
} from "../../lib/native-header";
import type { ScreenHeaderLayout } from "../../pages/ThreadPage";
import { RailToggle, TOGGLE_FLAT } from "../rail/RailToggle";
import { CompactHeader } from "../thread/CompactHeader";
import { CoordinatorHeader } from "../thread/CoordinatorHeader";
import { Badge } from "../ui/data";
import { ROUND_GLASS, ROUND_GLASS_HIDDEN } from "../ui/glass";
import { Icon } from "../ui/icons";
import type { PanelSpec } from "../ui/menu-panel";
import { IconButton, Menu } from "../ui/primitives";
import { MemberAvatar, MemberStack } from "./members";
import type { RoomActions } from "./RoomDialogs";
import type { RoomTab } from "./RoomRail";

/** 成员状态的一句话：思考中 / 已移出 / Bot 已归档；空闲的活跃成员没有。 */
function memberStatus(m: RoomMember, t: TFunction): string | undefined {
	if (!m.active)
		return m.inactiveReason
			? t(`rooms.inactive.${m.inactiveReason}`)
			: undefined;
	return m.working ? t("rooms.thinkingShort") : undefined;
}

/** 页头控制侧栏的部分。 */
export interface RoomSide {
	open: boolean;
	toggle: () => void;
	/** 打开侧栏的某一页 */
	show: (tab: RoomTab) => void;
	/** 等主人处理的确认卡数 */
	waiting: number;
}

/** 手机页头右边进侧栏的圆钮；iOS 上交给原生的工具胶囊画。 */
function SideTool({ side }: { side: RoomSide }): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	const registers = useContext(NativeHeaderContext);
	const active = useNativeHeaderActive();
	const on = useNativeHeroAvailable() && registers;
	const frame = useSlotFrame(ref, on);
	useNativeHeaderPart(
		"tools",
		frame && {
			frame,
			items: [
				{
					id: "side",
					symbol: "sidebar.right",
					label: t("rail.open"),
					...(side.waiting > 0 && { dot: "accent" as const }),
				},
			],
			onTap: side.toggle,
		},
		on,
	);
	const native = active && on;
	return (
		<div
			ref={ref}
			data-native-slot={on ? "tools" : undefined}
			aria-hidden={native || undefined}
			className="flex shrink-0"
		>
			<RailToggle
				open={side.open}
				waiting={side.waiting}
				onToggle={side.toggle}
				tabIndex={native ? -1 : undefined}
				className={native ? ROUND_GLASS_HIDDEN : ROUND_GLASS}
			/>
		</div>
	);
}

export function RoomHeader({
	room,
	layout,
	compact,
	nameOf,
	actions,
	side,
}: {
	room: Room;
	layout: ScreenHeaderLayout;
	compact: boolean;
	nameOf: (botId: string) => string;
	actions: RoomActions;
	side: RoomSide | null;
}): ReactNode {
	const { t } = useTranslation();
	const archived = room.archivedAt !== undefined;
	const board = room.boardVersion;
	const active = room.members.filter((m) => m.active).length;
	const panel = (): PanelSpec => ({
		title: room.name,
		sub: (
			<>
				<span className="shrink-0">
					{t(archived ? "rooms.archivedBadge" : "actionPanel.members", {
						count: active,
					})}
				</span>
				{room.topic && <span className="truncate">· {room.topic}</span>}
			</>
		),
		picture: <MemberStack members={room.members.slice(0, 2)} size={26} />,
		tiles: ["board", "rename", "members"],
	});
	if (compact)
		return (
			<CompactHeader
				id={room.id}
				testId="room-header"
				titleTestId="room-title"
				veil={layout.veil}
				safeTop={layout.safeTop}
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
				groups={[
					[
						...(side
							? [
									{
										key: "board",
										icon: "fileText" as const,
										label:
											board > 0
												? `${t("rooms.board.open")} ${t("rooms.board.version", { n: board })}`
												: t("rooms.board.open"),
										onSelect: () => side.show("board"),
									},
								]
							: []),
						...actions.edit,
					],
					[actions.archive],
				]}
				panel={panel}
				native={() => ({
					meta: [
						...(archived ? [{ text: t("rooms.archivedBadge") }] : []),
						{ text: String(active), icon: { symbol: "person.2" } },
						...(room.topic ? [{ text: room.topic }] : []),
					],
				})}
				trailing={side && <SideTool side={side} />}
			/>
		);
	const memberLabel = room.members
		.map((m) => {
			const status = memberStatus(m, t);
			return status ? `${nameOf(m.botId)}（${status}）` : nameOf(m.botId);
		})
		.join(t("rooms.nameSep"));
	return (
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
			actions={
				side &&
				!side.open && (
					<div className="flex shrink-0 items-center gap-1">
						<button
							type="button"
							data-testid="room-board-button"
							aria-label={
								board > 0
									? t("rooms.board.openVersion", { n: board })
									: t("rooms.board.open")
							}
							className="flex h-8 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-muted text-xs hover:bg-hover hover:text-fg"
							onClick={() => side.show("board")}
						>
							<Icon name="fileText" size={15} aria-hidden />
							<span>{t("rooms.board.open")}</span>
							{board > 0 && (
								<span aria-hidden className="text-faint tabular-nums">
									{t("rooms.board.version", { n: board })}
								</span>
							)}
						</button>
						<button
							type="button"
							data-testid="room-member-strip"
							aria-label={`${t("rooms.members")}：${memberLabel}`}
							title={memberLabel}
							className="flex h-8 items-center gap-1 rounded-full px-1.5 hover:bg-hover"
							onClick={() => side.show("now")}
						>
							{room.members.map((m) => (
								<MemberAvatar key={m.botId} member={m} size={22} />
							))}
						</button>
						<Menu
							trigger={(p) => (
								<IconButton {...p} icon="more" label={t("rooms.settings")} />
							)}
							items={[...actions.edit, actions.archive]}
							sheet={panel}
						/>
						<RailToggle
							open={false}
							waiting={side.waiting}
							onToggle={side.toggle}
							className={TOGGLE_FLAT}
							size={16}
						/>
					</div>
				)
			}
		/>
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
