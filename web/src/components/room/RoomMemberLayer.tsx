/**
 * 侧栏里点开的一个成员：形象、头衔与状态，点名、私聊，最近一次发言（点了左边滚到那里），移出房间。
 * 移出就地确认。服务端要求房间至少留 2 个成员，只剩 2 个时改给「调整成员」，可以换人。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { useBots } from "../../api/bot-queries";
import {
	ROOM_MIN_MEMBERS,
	type Room,
	type RoomMember,
	type RoomMessage,
} from "../../api/room-queries";
import { botPath } from "../../lib/bots";
import { useMounted } from "../../lib/dialog-draft";
import { formatRelative } from "../../lib/format";
import { plainSnippet } from "../../lib/plain-snippet";
import { RAIL_BTN } from "../rail/parts";
import { RailLayer } from "../rail/RailLayer";
import { RailStage } from "../rail/RailStage";
import { Icon } from "../ui/icons";
import { Button, describeError } from "../ui/primitives";
import { AutoReplySwitch } from "./AutoReplySwitch";
import type { MemberState } from "./members";
import { useRoomMembersWrite } from "./room-writes";

export function RoomMemberLayer({
	room,
	member,
	name,
	state,
	messages,
	onBack,
	onMention,
	onAdjust,
	onJump,
}: {
	room: Room;
	member: RoomMember;
	name: string;
	state: MemberState;
	/** 已加载的消息，从旧到新 */
	messages: readonly RoomMessage[];
	onBack: () => void;
	/** 归档的房间不给 */
	onMention: (() => void) | undefined;
	/** 打开「调整成员」 */
	onAdjust: () => void;
	onJump: (seq: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { botId } = member;
	const title = useBots(true).data?.bots.find((b) => b.id === botId)?.title;
	const said = messages.findLast(
		(m) => m.authorKind === "bot" && m.botId === botId,
	);
	const status =
		member.active || !member.inactiveReason
			? t(`rail.room.state.${state}`)
			: t(`rooms.inactive.${member.inactiveReason}`);
	return (
		<RailLayer back={t("rail.room.back")} onBack={onBack} testId="room-member">
			<div className="relative h-[188px] shrink-0 overflow-hidden [&>.rail-stage]:h-full">
				<RailStage
					still={false}
					cast={[
						{
							botId,
							mood:
								state === "waiting"
									? "wait"
									: state === "thinking"
										? "run"
										: "idle",
						},
					]}
				/>
			</div>
			<div className="flex flex-col px-4 pt-3 pb-6">
				<h2 className="m-0 text-center font-bold text-fg text-xl leading-7 [overflow-wrap:anywhere]">
					{name}
				</h2>
				<p
					data-testid="room-member-status"
					className={`m-0 mt-0.5 text-center text-sm ${state === "waiting" ? "text-accent-ink" : "text-muted"}`}
				>
					{[title, status].filter(Boolean).join(" · ")}
				</p>
				<div className="mt-4 flex flex-wrap justify-center gap-2">
					{onMention && member.active && (
						<button type="button" className={RAIL_BTN} onClick={onMention}>
							<Icon name="at" size={14} aria-hidden />
							{t("rail.room.mention")}
						</button>
					)}
					{member.inactiveReason !== "bot_archived" && (
						<button
							type="button"
							className={RAIL_BTN}
							onClick={() => navigate(botPath(botId))}
						>
							<Icon name="message" size={14} aria-hidden />
							{t("rail.room.chat")}
						</button>
					)}
				</div>
				{member.active && room.archivedAt === undefined && (
					<div className="mt-6 flex items-center gap-3">
						<span className="min-w-0 flex-1 text-fg text-sm">
							{t("rail.room.autoReply")}
						</span>
						<AutoReplySwitch
							roomId={room.id}
							member={member}
							label={t("rail.room.autoReply")}
						/>
					</div>
				)}
				{said && (
					<section className="mt-6">
						<h3 className="m-0 font-semibold text-muted text-xs">
							{t("rail.room.lastSaid")}
						</h3>
						<button
							type="button"
							data-testid="room-member-said"
							className="-mx-2 mt-1 flex w-[calc(100%+1rem)] flex-col gap-1 rounded-md px-2 py-1.5 text-left hover:bg-hover"
							onClick={() => onJump(said.seq)}
						>
							<span className="line-clamp-6 whitespace-pre-line text-[13.5px] text-fg leading-[21px] [overflow-wrap:anywhere]">
								{plainSnippet(said.text).text}
							</span>
							<span className="text-faint text-xs">
								{formatRelative(said.createdAt)}
							</span>
						</button>
					</section>
				)}
				{member.active && room.archivedAt === undefined && (
					<Remove
						room={room}
						botId={botId}
						onDone={onBack}
						onAdjust={onAdjust}
					/>
				)}
			</div>
		</RailLayer>
	);
}

function Remove({
	room,
	botId,
	onDone,
	onAdjust,
}: {
	room: Room;
	botId: string;
	onDone: () => void;
	onAdjust: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [asking, setAsking] = useState(false);
	const write = useRoomMembersWrite(room.id);
	const mine = write.sent?.removing === botId;
	const mounted = useMounted();
	const rest = room.members
		.filter((m) => m.active && m.botId !== botId)
		.map((m) => m.botId);
	const enough = rest.length >= ROOM_MIN_MEMBERS;
	const failed = mine && write.error && (
		<p role="alert" className="m-0 text-err text-xs">
			{t("rail.room.removeFailed")} · {describeError(write.error, t)}
		</p>
	);
	if (!asking)
		return (
			<div className="mt-6 flex flex-col items-start gap-1">
				<button
					type="button"
					className="tap -ml-2 h-8 rounded-md px-2 font-medium text-err text-sm transition-colors duration-150 hover:bg-hover"
					onClick={() => setAsking(true)}
				>
					{t("rail.room.remove")}
				</button>
				{failed}
			</div>
		);
	return (
		<div className="mt-6 flex flex-col gap-2" data-testid="room-member-remove">
			<p className="m-0 text-fg text-sm">
				{enough
					? t("rail.room.removeEffect")
					: t("rail.room.removeMin", { count: ROOM_MIN_MEMBERS })}
			</p>
			<div className="flex flex-wrap gap-2">
				{enough ? (
					<Button
						variant="danger"
						autoFocus
						busy={write.pending && mine}
						disabled={write.pending}
						onClick={() =>
							void write.run({ botIds: rest, removing: botId })?.then(
								// 等结果时可能已经去看别的成员
								() => mounted.current && onDone(),
								// 原因由 `write.error` 显示
								() => undefined,
							)
						}
					>
						{t("rail.room.removeConfirm")}
					</Button>
				) : (
					<Button autoFocus disabled={write.pending} onClick={onAdjust}>
						{t("rooms.editMembers")}
					</Button>
				)}
				<Button
					variant="ghost"
					disabled={write.pending && mine}
					onClick={() => {
						if (mine) write.reset();
						setAsking(false);
					}}
				>
					{t("common.cancel")}
				</Button>
			</div>
			{failed}
		</div>
	);
}
