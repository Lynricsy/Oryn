/**
 * 房间的右侧栏：台面上站着在场的成员，点一个看成员（`RoomMemberLayer`）；下面三页。
 * - 现在：等主人批准的卡（只放入口，作答在成员的私聊里）、成员（状态与点名；输入框里点到谁，谁那行写「会回复这条」）、
 *   白板没做完的待办、消息里最近提到的线程 / PR / 文件。
 * - 白板：`RoomBoardPane`。
 * - 动态：已加载的发言与系统行，点一条左边滚到那里。
 * 归档的房间只读：没有点名、移出与编辑。这里不放主人的记忆和成员私聊里的内容。
 */
import { type CSSProperties, type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useBots } from "../../api/bot-queries";
import {
	ROOM_MIN_MEMBERS,
	type Room,
	type RoomMember,
	type RoomMessage,
	useRoomBoard,
	type useRoomMessages,
} from "../../api/room-queries";
import { dayStart } from "../../lib/attention";
import { botPath, useWorkThreadPath } from "../../lib/bots";
import { formatClock, formatRelative } from "../../lib/format";
import { plainSnippet } from "../../lib/plain-snippet";
import { parseTitleCard } from "../../lib/title";
import { useKeptDraft } from "../../state/kept-drafts";
import { useIndex } from "../../state/stores";
import { dayLabel } from "../assistant/timeline";
import { ChromeLead, ChromeTail } from "../layout/WindowControls";
import {
	RAIL_LINK,
	RAIL_ROW,
	RailChevron,
	RailEmpty,
	RailRow,
	RailRowText,
	RailSection,
	RailTile,
	railStateOf,
	StateBadge,
} from "../rail/parts";
import { Rail, type RailTab } from "../rail/Rail";
import { type Mood, RailStage } from "../rail/RailStage";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { describeError, IconButton, Menu } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { UserAvatar } from "../ui/UserAvatar";
import { AutoReplySwitch } from "./AutoReplySwitch";
import { type MemberState, memberState } from "./members";
import { RoomBoardPane } from "./RoomBoard";
import { roomDraftKey } from "./RoomComposer";
import type { RoomActions } from "./RoomDialogs";
import { RoomMemberLayer } from "./RoomMemberLayer";
import { libraryUrl } from "./room-embeds";
import {
	mentionedBots,
	openTodos,
	pendingCards,
	type RoomLink,
	roomLinks,
	snippet,
} from "./room-model";
import { useRoomMembersWrite } from "./room-writes";

export type RoomTab = "now" | "board" | "activity";

/** 白板摘要最多几条、链接最多几条。 */
const TODO_MAX = 3;
const LINK_MAX = 5;

const MOOD: Record<MemberState, Mood> = {
	waiting: "wait",
	thinking: "run",
	idle: "idle",
	mention: "idle",
	left: "idle",
};

export interface RoomRailProps {
	room: Room;
	msgs: ReturnType<typeof useRoomMessages>;
	nameOf: (botId: string) => string;
	actions: RoomActions;
	tab: RoomTab;
	onTab: (tab: RoomTab) => void;
	/** 正在看的成员；`null` 时是分页 */
	member: string | null;
	onMember: (botId: string | null) => void;
	/** 整屏的一页：左上角返回对话 */
	compact: boolean;
	/** 回到对话；并排时什么也不用做 */
	onChat: () => void;
	/** 收起侧栏；不能收时不给 */
	onClose?: () => void;
	/** 输入框正在回复哪个成员的帖 */
	replyTo: string | undefined;
	onMention: (botId: string) => void;
	onCompose: () => void;
	onJump: (seq: number) => void;
}

export function RoomRail(props: RoomRailProps): ReactNode {
	const { room, msgs, nameOf, actions, tab, onTab, member, onMember } = props;
	const { compact, onChat, onClose } = props;
	const { t } = useTranslation();
	const archived = room.archivedAt !== undefined;
	const cards = useMemo(() => pendingCards(msgs.messages), [msgs.messages]);
	const waiting = useMemo(
		() => new Set(cards.map((c) => c.botId ?? "")),
		[cards],
	);
	const present = room.members.filter((m) => m.active);
	const cast = present.length > 0 ? present : room.members;
	const thinking = present.filter((m) => m.working);
	const status: { mood: Mood; text: string } = archived
		? { mood: "idle", text: t("rooms.archivedBadge") }
		: thinking.length > 0
			? {
					mood: "run",
					text: t("rail.room.thinking", {
						count: thinking.length,
						names: thinking
							.map((m) => nameOf(m.botId))
							.join(t("rooms.nameSep")),
					}),
				}
			: cards.length > 0
				? {
						mood: "wait",
						text: t("rail.room.waiting", { count: cards.length }),
					}
				: {
						mood: "idle",
						text: t("rail.room.members", { count: present.length }),
					};
	const tabs: RailTab<RoomTab>[] = [
		{ id: "now", label: t("rail.tab.now"), icon: "room" },
		{ id: "board", label: t("rooms.board.title"), icon: "presentation" },
		{ id: "activity", label: t("rail.tab.activity"), icon: "history" },
	];
	const shown = room.members.find((m) => m.botId === member);
	return (
		<Rail<RoomTab>
			label={t("rail.room.label")}
			testId="room-rail"
			count={cast.length}
			compact={compact}
			stage={(still) => (
				// 形象每个占 97px，栏里站不下时叠起来，两头都不出栏
				<div
					className="[&_.rail-one+.rail-one]:ml-[min(0px,calc((100%-var(--cast)*97px)/(var(--cast)-1)))]"
					style={{ "--cast": cast.length } as CSSProperties}
				>
					<RailStage
						still={still}
						cast={cast.map((m) => ({
							botId: m.botId,
							mood: MOOD[memberState(m, waiting)],
							label: t("rail.room.see", { name: nameOf(m.botId) }),
							onClick: () => onMember(m.botId),
						}))}
					/>
				</div>
			)}
			face={
				<span className="flex">
					{cast.map((m, i) => (
						<span
							key={m.botId}
							className="inline-flex rounded-full ring-2 ring-panel"
							style={{ marginLeft: i === 0 ? 0 : -10 }}
						>
							<AssistantAvatar botId={m.botId} size={24} shape="circle" />
						</span>
					))}
				</span>
			}
			title={
				<span className="flex max-w-full items-center gap-2">
					<h2 className="m-0 min-w-0 truncate font-[inherit] text-[length:inherit] text-fg">
						{room.name}
					</h2>
					<button
						type="button"
						aria-label={t("rooms.rename")}
						title={t("rooms.rename")}
						className="rail-edit"
						onClick={() => actions.open("rename")}
					>
						<Icon name="edit" size={14} aria-hidden />
					</button>
				</span>
			}
			line={
				<span
					data-testid="room-rail-status"
					data-mood={status.mood}
					className="rail-line"
				>
					{status.mood === "run" ? (
						<span
							aria-hidden
							className="inline-block h-3.5 w-3.5 shrink-0 animate-spin rounded-full border-2 border-control border-t-accent motion-reduce:animate-none"
						/>
					) : status.mood === "wait" ? (
						<Icon name="message" weight="fill" size={16} aria-hidden />
					) : null}
					<span className="truncate">{status.text}</span>
				</span>
			}
			tabs={tabs}
			tab={tab}
			onTab={onTab}
			tabsLabel={t("rail.tabs")}
			expandLabel={t("rail.expand")}
			lead={
				compact ? (
					<>
						<ChromeLead />
						<button
							type="button"
							data-testid="rail-to-chat"
							aria-label={t("rail.toChat")}
							className="tap inline-flex h-8 items-center gap-1 rounded-sm px-1.5 text-fg text-sm hover:bg-hover"
							onClick={onChat}
						>
							<Icon name="chevronLeft" size={18} aria-hidden />
							<span className="rail-lead-text">{t("rail.back")}</span>
						</button>
					</>
				) : undefined
			}
			actions={
				<>
					<Menu
						trigger={(p) => (
							<IconButton {...p} icon="more" label={t("rooms.settings")} />
						)}
						items={[...actions.edit, actions.archive]}
					/>
					{onClose && (
						<IconButton
							icon="panel"
							label={t("rail.collapse")}
							data-testid="rail-collapse"
							onClick={onClose}
						/>
					)}
					<ChromeTail />
				</>
			}
			layer={
				shown && (
					<RoomMemberLayer
						key={shown.botId}
						room={room}
						member={shown}
						name={nameOf(shown.botId)}
						state={memberState(shown, waiting)}
						messages={msgs.messages}
						onBack={() => onMember(null)}
						onAdjust={() => actions.open("members")}
						onJump={props.onJump}
						onMention={
							archived
								? undefined
								: () => {
										onMember(null);
										props.onMention(shown.botId);
									}
						}
					/>
				)
			}
			onLayerClose={() => onMember(null)}
		>
			<MembersFailed roomId={room.id} nameOf={nameOf} />
			{tab === "board" ? (
				<RoomBoardPane room={room} nameOf={nameOf} />
			) : tab === "activity" ? (
				<ActivityPane {...props} />
			) : (
				<NowPane {...props} cards={cards} waiting={waiting} />
			)}
		</Rail>
	);
}

/** 换成员没成：三页都看得到，直到重试或收起。 */
function MembersFailed({
	roomId,
	nameOf,
}: {
	roomId: string;
	nameOf: (botId: string) => string;
}): ReactNode {
	const { t } = useTranslation();
	const { error, sent, reset } = useRoomMembersWrite(roomId);
	if (!error) return null;
	const what = sent?.removing
		? [nameOf(sent.removing), t("rail.room.removeFailed")]
		: [t("rooms.editMembers"), t("rooms.saveFailed")];
	return (
		<div
			role="alert"
			data-testid="room-members-failed"
			className="flex items-start gap-2 px-4 pb-3 text-err text-xs"
		>
			<p className="m-0 min-w-0 flex-1 pt-1 [overflow-wrap:anywhere]">
				{[...what, describeError(error, t)].join(" · ")}
			</p>
			<IconButton
				icon="close"
				box="xs"
				label={t("common.close")}
				onClick={reset}
			/>
		</div>
	);
}

function NowPane({
	room,
	compact,
	msgs,
	nameOf,
	onTab,
	onMember,
	onMention,
	replyTo,
	cards,
	waiting,
}: RoomRailProps & {
	cards: readonly RoomMessage[];
	waiting: ReadonlySet<string>;
}): ReactNode {
	const { t } = useTranslation();
	const archived = room.archivedAt !== undefined;
	const present = room.members.filter((m) => m.active);
	const left = room.members.filter((m) => !m.active);
	const titles = useBots(true).data?.bots;
	const [draft] = useKeptDraft(roomDraftKey(room.id), "");
	// 点到的才会回复；成员不足 2 个时谁都不会被叫醒
	const reached =
		archived || present.length < ROOM_MIN_MEMBERS
			? new Set<string>()
			: mentionedBots(
					draft,
					present.map((m) => ({ botId: m.botId, name: nameOf(m.botId) })),
				);
	if (
		replyTo &&
		present.some((m) => m.botId === replyTo) &&
		draft.trim() &&
		!archived &&
		present.length >= ROOM_MIN_MEMBERS
	)
		reached.add(replyTo);
	return (
		<div>
			{cards.length > 0 && (
				<RailSection label={t("rail.room.needs")} testId="room-rail-needs">
					<ul className="m-0 list-none p-0">
						{cards.map((c) => (
							<li key={c.seq}>
								<RailRow
									to={botPath(c.botId ?? "")}
									pic={<RailTile icon="gatekeeper" tone="accent" />}
									title={c.card?.action}
									sub={t("rail.room.approve", { name: nameOf(c.botId ?? "") })}
									when={formatRelative(c.createdAt)}
									more
								/>
							</li>
						))}
					</ul>
				</RailSection>
			)}
			{/* 电脑上页头已经写着话题；手机的侧栏盖住了页头 */}
			{compact && room.topic && (
				<RailSection label={t("rooms.topicLabel")} testId="room-rail-topic">
					<p className="m-0 px-2 text-muted text-sm leading-relaxed [overflow-wrap:anywhere]">
						{room.topic}
					</p>
				</RailSection>
			)}
			<RailSection
				title={t("rooms.members")}
				count={present.length}
				right={
					!archived && (
						<span aria-hidden className="pr-1 font-normal text-faint text-xs">
							{t("rail.room.autoReply")}
						</span>
					)
				}
				testId="room-rail-members"
			>
				<ul className="m-0 list-none p-0">
					{[...present, ...left].map((m) => (
						<MemberRow
							key={m.botId}
							member={m}
							name={nameOf(m.botId)}
							title={titles?.find((b) => b.id === m.botId)?.title}
							state={memberState(m, waiting)}
							reached={reached.has(m.botId)}
							onOpen={() => onMember(m.botId)}
							{...(archived || !m.active ? {} : { roomId: room.id })}
						/>
					))}
				</ul>
			</RailSection>
			{room.boardVersion > 0 && (
				<BoardSummary room={room} onOpen={() => onTab("board")} />
			)}
			<Links messages={msgs.messages} />
		</div>
	);
}

function MemberRow({
	member,
	name,
	title,
	state,
	reached,
	onOpen,
	roomId,
}: {
	member: RoomMember;
	name: string;
	title: string | undefined;
	state: MemberState;
	/** 输入框里点到了它 */
	reached: boolean;
	onOpen: () => void;
	/** 能改「自动回复」时给；归档的房间、离开的成员不给 */
	roomId?: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<li
			data-member-row={member.botId}
			data-reached={reached ? "" : undefined}
			className="flex items-center gap-1 rounded-md pr-1 transition-colors duration-150 hover:bg-hover"
		>
			<button
				type="button"
				className={`${RAIL_ROW} flex-1 gap-3`}
				onClick={onOpen}
			>
				<span
					className={`rail-pic ${state === "left" ? "opacity-45 grayscale" : ""}`}
				>
					<AssistantAvatar botId={member.botId} size={40} shape="circle" />
					{state === "waiting" && <StateBadge state="wait" />}
					{state === "thinking" && <StateBadge state="run" />}
				</span>
				<RailRowText
					title={
						<>
							{name}
							{title && (
								<span className="ml-1.5 font-normal text-faint text-xs">
									{title}
								</span>
							)}
						</>
					}
					sub={
						reached ? t("rail.room.willReply") : t(`rail.room.state.${state}`)
					}
					tone={
						reached || state === "waiting"
							? "accent"
							: state === "left"
								? "faint"
								: "neutral"
					}
				/>
				<RailChevron open={false} />
			</button>
			{roomId !== undefined && (
				<AutoReplySwitch
					roomId={roomId}
					member={member}
					label={t("rail.room.autoReplyName", { name })}
				/>
			)}
		</li>
	);
}

/** 白板里没做完的待办；一条都没有时不显示。 */
function BoardSummary({
	room,
	onOpen,
}: {
	room: Room;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const text = useRoomBoard(room.id).data?.text;
	const todos = useMemo(() => openTodos(text ?? ""), [text]);
	if (todos.length === 0) return null;
	return (
		<RailSection
			title={t("rooms.board.title")}
			count={t("rooms.board.version", { n: room.boardVersion })}
			testId="room-rail-board"
			right={
				<button type="button" className={RAIL_LINK} onClick={onOpen}>
					{t("rail.room.open")}
				</button>
			}
		>
			<button
				type="button"
				className="flex w-full flex-col gap-1 rounded-md px-2 py-1.5 text-left text-fg text-sm hover:bg-hover"
				onClick={onOpen}
			>
				{todos.slice(0, TODO_MAX).map((x, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 待办可能重复，且只显示不改
					<span key={i} className="flex min-w-0 gap-2 leading-5">
						<span
							aria-hidden
							className="mt-1 h-3 w-3 shrink-0 rounded-[3px] border border-control"
						/>
						<span className="line-clamp-2 min-w-0 [overflow-wrap:anywhere]">
							{plainSnippet(x).text}
						</span>
					</span>
				))}
			</button>
		</RailSection>
	);
}

function Links({ messages }: { messages: readonly RoomMessage[] }): ReactNode {
	const { t } = useTranslation();
	const found = useMemo(() => roomLinks(messages), [messages]);
	// 只列工作线程：成员私聊、Space 协调对话不属于这里；索引里没有的（删了，或名字写错）打不开，也不列
	const known = useIndex((s) =>
		found
			.flatMap((l) => {
				const th = l.kind === "thread" ? s.threads[l.id] : undefined;
				return th && (th.kind ?? "work") === "work" ? [th.id] : [];
			})
			.join(" "),
	);
	const links = found
		.filter((l) => l.kind !== "thread" || known.split(" ").includes(l.id))
		.slice(0, LINK_MAX);
	if (links.length === 0) return null;
	return (
		<RailSection
			title={t("rail.room.links")}
			count={links.length}
			testId="room-rail-links"
		>
			<ul className="m-0 list-none p-0">
				{links.map((l) => (
					<li key={l.key}>
						{l.kind === "thread" ? (
							<ThreadLink id={l.id} />
						) : (
							<OutLink link={l} />
						)}
					</li>
				))}
			</ul>
		</RailSection>
	);
}

function ThreadLink({ id }: { id: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	const to = useWorkThreadPath(id);
	const face = useThreadFace(thread);
	return (
		<RailRow
			to={to}
			pic={
				<ThreadFace
					thread={thread}
					size={32}
					{...(thread ? { state: railStateOf(thread.state) } : {})}
				/>
			}
			title={parseTitleCard(thread?.title ?? "").text || t("thread.untitled")}
			sub={face.name}
		/>
	);
}

function OutLink({
	link,
}: {
	link: Exclude<RoomLink, { kind: "thread" }>;
}): ReactNode {
	const { t } = useTranslation();
	const pr = link.kind === "pr";
	return (
		<a
			href={pr ? link.url : libraryUrl(link.target)}
			target="_blank"
			rel="noopener noreferrer"
			className={`${RAIL_ROW} hover:bg-hover`}
		>
			<RailTile icon={pr ? "pullRequest" : "file"} />
			<RailRowText
				title={pr ? link.label || `PR #${link.n}` : link.name}
				sub={
					pr
						? link.label
							? `PR #${link.n} · ${link.repo}`
							: link.repo
						: t("library.title")
				}
			/>
		</a>
	);
}

function ActivityPane({
	msgs,
	nameOf,
	onJump,
	onCompose,
	room,
}: RoomRailProps): ReactNode {
	const { t, i18n } = useTranslation();
	const { messages } = msgs;
	const days = useMemo(() => {
		const today = dayStart(Date.now());
		const out: { day: number; label: string; items: RoomMessage[] }[] = [];
		for (const m of messages.toReversed()) {
			const day = dayStart(m.createdAt);
			let at = out.at(-1);
			if (at?.day !== day) {
				at = { day, label: dayLabel(day, today, i18n.language), items: [] };
				out.push(at);
			}
			at.items.push(m);
		}
		return out;
	}, [messages, i18n.language]);
	if (msgs.isPending)
		return (
			<div className="px-4 pt-2">
				<Skeleton variant="rows" count={5} />
			</div>
		);
	if (messages.length === 0)
		return msgs.error ? (
			<div className="px-4 pt-2">
				<LoadError
					query={{
						error: msgs.error,
						isFetching: msgs.isFetching,
						refetch: msgs.refetch,
					}}
				/>
			</div>
		) : (
			<RailEmpty
				{...(room.archivedAt === undefined
					? { action: t("rail.message"), onAction: onCompose }
					: {})}
			>
				{t("rail.room.noActivity")}
			</RailEmpty>
		);
	return (
		<div data-testid="room-rail-activity">
			{days.map((d) => (
				<RailSection key={d.day} title={d.label}>
					<ul className="m-0 list-none p-0">
						{d.items.map((m) => (
							<li key={m.seq}>
								<ActivityRow
									msg={m}
									name={
										m.authorKind === "bot"
											? nameOf(m.botId ?? "")
											: t("rooms.owner")
									}
									when={formatClock(m.createdAt, i18n.language)}
									onJump={onJump}
								/>
							</li>
						))}
					</ul>
				</RailSection>
			))}
		</div>
	);
}

function ActivityRow({
	msg,
	name,
	when,
	onJump,
}: {
	msg: RoomMessage;
	name: string;
	when: string;
	onJump: (seq: number) => void;
}): ReactNode {
	const text = useMemo(
		() => snippet(plainSnippet(msg.text).text, 160),
		[msg.text],
	);
	const system = msg.authorKind === "system";
	const pic =
		msg.authorKind === "owner" ? (
			<UserAvatar size={32} />
		) : msg.botId ? (
			<AssistantAvatar botId={msg.botId} size={32} shape="circle" />
		) : (
			<RailTile icon="room" tone="faint" />
		);
	return (
		<RailRow
			data-activity-seq={String(msg.seq)}
			pic={pic}
			title={system ? text : name}
			when={when}
			tone={system ? "faint" : "neutral"}
			clamp={system}
			sub={
				system ? undefined : (
					<span className="line-clamp-2 [overflow-wrap:anywhere]">{text}</span>
				)
			}
			onClick={() => onJump(msg.seq)}
		/>
	);
}
