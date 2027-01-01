/**
 * 手机侧栏的另外三页：Bots（一个 Bot 一块，主线在头上，派出的线程和其它对话在下面）、项目、更多。
 * 数据、右键菜单、归档都和宽屏的三个分区同一份；每个 Bot 直接列出来，不用先切换。
 */
import type { ParseKeys } from "i18next";
import {
	type CSSProperties,
	memo,
	type ReactNode,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useNavigate } from "react-router";
import { type Bot, ensureBotMain, useBots } from "../../../api/bot-queries";
import type { Thread } from "../../../api/client";
import { useCoordinatorStatus } from "../../../api/coordinator-queries";
import { useBotIdentity } from "../../../api/identity-queries";
import { useProjects } from "../../../api/queries";
import { type Room, useRooms } from "../../../api/room-queries";
import { createAssistantConversation } from "../../../api/space-queries";
import {
	selectAssistantConversations,
	useArchiveAssistantConversation,
	useArchivedConversations,
} from "../../../lib/assistant-conversations";
import {
	isLiveWorker,
	selectBotWorkers,
	settleBotWorkersReveal,
	splitBotWorkers,
	useBotWorkersReveal,
} from "../../../lib/bot-workers";
import {
	botComputerPath,
	botPath,
	PRIMARY_BOT_ID,
	roomPath,
	threadBotId,
	useCurrentBotId,
} from "../../../lib/bots";
import { formatRelative } from "../../../lib/format";
import { intentGeneration } from "../../../lib/intent";
import { motionAllowed } from "../../../lib/motion";
import { plainSnippet } from "../../../lib/plain-snippet";
import { lastActive, projectActivity } from "../../../lib/project-activity";
import { parseTitleCard } from "../../../lib/title";
import { preloadRouteForPath } from "../../../routes/preload";
import { openShellDialog } from "../../../state/shell-dialog";
import { useConnection, useIndex } from "../../../state/stores";
import { themeStore, useTheme } from "../../../state/theme";
import { uiStore, useUi } from "../../../state/ui";
import { useBotName } from "../../assistant/bot-name";
import { MemberStack } from "../../room/members";
import { AvatarTile } from "../../ui/AvatarTile";
import { Callout, firstGrapheme, ProjectBadge, StatusDot } from "../../ui/data";
import { Icon, type IconName } from "../../ui/icons";
import { describeError } from "../../ui/primitives";
import { EmptyLine } from "../../ui/QueryState";
import { useRowMenu } from "../AssistantPane";
import { MorePane, useSettingsNavInSidebar } from "../MorePane";
import { MORE_ENTRIES, type MoreEntry } from "../more-entries";
import {
	closeOnCompact,
	PaneLinks,
	PaneLoadError,
	useActiveThreads,
	useNow,
	usePaneLink,
} from "../pane-parts";
import { ThreadRow } from "../ThreadsPane";
import {
	Corner,
	Fold,
	PhoneLook,
	Rest,
	simpleRow,
	ThreadPic,
} from "./PhoneLine";
import { PhoneInbox, PhoneMore } from "./PhoneThreads";

type Archive = (threadId: string) => Promise<void>;

/** 一行的文字：标题、右边的时间，第二行一句话和没看过的圆点。 */
function Words({
	title,
	time,
	say,
	unread = false,
	state,
}: {
	title: string;
	time?: string;
	say?: string;
	unread?: boolean;
	state?: Thread["state"];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="ps-mid" data-st={state} data-new={unread ? "" : undefined}>
			<span className="ps-l1">
				<span className="ps-ti">{title}</span>
				{time && <span aria-hidden className="ps-time" data-time={time} />}
			</span>
			{(say || unread) && (
				<span className="ps-l2">
					<span aria-hidden className="ps-tx" data-say={say ?? ""} />
					{unread && (
						<span
							role="img"
							aria-label={t("sidebar.unread")}
							className="ps-dot"
						/>
					)}
				</span>
			)}
		</span>
	);
}

/** Bot 的头像：自己设的优先；没设时主 Bot 是星星，别的是名字首字。 */
export function BotFace({
	botId,
	size,
}: {
	botId: string;
	size: number;
}): ReactNode {
	const name = useBotName(botId);
	const { avatar } = useBotIdentity(botId);
	return (
		<AvatarTile
			of="assistant"
			identity={avatar}
			size={size}
			tone="accent"
			shape="circle"
			fallback={
				botId === PRIMARY_BOT_ID ? (
					<Icon name="sparkle" size={Math.round(size * 0.5)} aria-hidden />
				) : (
					<span
						className="font-medium"
						style={{ fontSize: Math.round(size * 0.42) }}
					>
						{firstGrapheme(name)}
					</span>
				)
			}
		/>
	);
}

const ConversationLine = memo(function ConversationLine({
	thread,
	now,
	archive,
}: {
	thread: Thread;
	now: number;
	archive: Archive;
}): ReactNode {
	const to = `/assistant/${thread.id}`;
	const { ctxRef, anchor, t } = useRowMenu(thread, archive, to);
	const card = parseTitleCard(thread.title);
	return (
		<div className="ps-row" data-row={thread.id}>
			<a
				ref={ctxRef}
				href={anchor.href}
				aria-current={anchor["aria-current"]}
				onClick={anchor.onClick}
				data-ctx-touch=""
				className="ps-line"
			>
				<span className="ps-pic">
					{card.icon ? (
						<ThreadPic thread={thread} icon={card.icon} />
					) : (
						<span
							aria-hidden
							className="ps-tile"
							style={{ "--s": "40px" } as CSSProperties}
						>
							<Icon name="chats" size={18} />
						</span>
					)}
					<Corner state={thread.state} />
				</span>
				<Words
					title={card.text || t("assistant.untitled")}
					time={formatRelative(thread.lastMessageAt ?? thread.updatedAt, now)}
					unread={thread.unread}
					state={thread.state}
					{...(thread.state === "working" && thread.activity
						? { say: thread.activity }
						: {})}
				/>
			</a>
		</div>
	);
});

/** Bot 块头上那行：点开它的主线。 */
function MainLine({
	botId,
	thread,
	running,
	now,
	archive,
}: {
	botId: string;
	thread: Thread;
	running: number;
	now: number;
	archive: Archive;
}): ReactNode {
	const name = useBotName(botId);
	const { pathname } = useLocation();
	const { ctxRef, anchor, t } = useRowMenu(thread, archive, botPath(botId));
	const on =
		pathname === botPath(botId) || pathname === `/assistant/${thread.id}`;
	const say =
		thread.state === "working" && thread.activity
			? thread.activity
			: running > 0
				? t("sidebar.n.run", { count: running })
				: undefined;
	return (
		<a
			ref={ctxRef}
			href={anchor.href}
			onClick={anchor.onClick}
			aria-current={on ? "page" : undefined}
			data-ctx-touch=""
			data-testid="assistant-main-row"
			className="ps-line"
		>
			<span className="ps-pic">
				<BotFace botId={botId} size={44} />
				<Corner state={thread.state} />
			</span>
			<Words
				title={name}
				time={formatRelative(thread.lastMessageAt ?? thread.updatedAt, now)}
				unread={thread.unread}
				state={thread.state}
				{...(say ? { say } : {})}
			/>
		</a>
	);
}

/** 还没有主线的 Bot：点了由它的落地页建。 */
function NoMain({ botId }: { botId: string }): ReactNode {
	const link = usePaneLink(botPath(botId));
	return (
		<a
			href={link.anchor.href}
			onClick={link.anchor.onClick}
			className="ps-line"
		>
			<span className="ps-pic">
				<BotFace botId={botId} size={44} />
			</span>
			<Words title={useBotName(botId)} />
		</a>
	);
}

function ArchivedChats({
	botId,
	now,
	archive,
}: {
	botId: string;
	now: number;
	archive: Archive;
}): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const archived = useArchivedConversations(open);
	const threads = useIndex((s) => s.threads);
	// 列表取回之后又移出归档的（撤销、接着聊）不再列在这里
	const rows = archived.data?.threads.filter(
		(th) =>
			th.kind === "assistant" &&
			threadBotId(th) === botId &&
			(threads[th.id] ?? th).archivedAt,
	);
	return (
		<PhoneMore
			icon="archive"
			title={t("sidebar.archived")}
			onOpenChange={setOpen}
		>
			{() => (
				<>
					<PaneLoadError query={archived} />
					{rows?.map((th) => (
						<ConversationLine
							key={th.id}
							thread={th}
							now={now}
							archive={archive}
						/>
					))}
					{rows?.length === 0 && (
						<div className="ps-none-line">
							<EmptyLine>{t("sidebar.empty")}</EmptyLine>
						</div>
					)}
				</>
			)}
		</PhoneMore>
	);
}

/** 新对话：建好就打开；建不了时原因写在这一行下面。 */
function NewChat({
	botId,
	disabled,
}: {
	botId: string;
	disabled: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const [busy, setBusy] = useState(false);
	const [error, setError] = useState<unknown>(null);
	const create = () => {
		setBusy(true);
		setError(null);
		const generation = intentGeneration();
		createAssistantConversation({ botId }).then(
			(th) => {
				setBusy(false);
				if (generation !== intentGeneration()) return;
				navigate(`/assistant/${th.id}`);
				closeOnCompact();
			},
			(e: unknown) => {
				setBusy(false);
				setError(e);
			},
		);
	};
	return (
		<>
			<button
				type="button"
				className="ps-simple"
				disabled={disabled || busy}
				onClick={create}
			>
				{simpleRow("plus", t("assistant.new"))}
			</button>
			{error !== null && (
				<p role="alert" className="ps-fail">
					{t("assistant.createFailed")} · {describeError(error, t)}
				</p>
			)}
		</>
	);
}

function BotBlock({
	bot,
	current,
	threads,
	now,
	archive,
	unavailable,
}: {
	bot: Bot;
	current: boolean;
	threads: Readonly<Record<string, Thread>>;
	now: number;
	archive: Archive;
	unavailable: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const id = `bot:${bot.id}`;
	const name = useBotName(bot.id);
	const set = useUi((s) => s.openBlocks[id]);
	const all = useUi((s) => Boolean(s.expandedSections[id]));
	const { main, conversations } = useMemo(
		() => selectAssistantConversations(threads, bot.id),
		[threads, bot.id],
	);
	const workers = useMemo(
		() => selectBotWorkers(threads, bot.id),
		[threads, bot.id],
	);
	const alive = workers.filter(isLiveWorker).length;
	const open =
		set ?? (current || alive > 0 || conversations.some((c) => c.unread));
	const { shown, hidden } = splitBotWorkers(workers, all);
	const fold = splitBotWorkers(workers, false).hidden;
	const computer = botComputerPath(bot.id);
	return (
		<section className="ps-bl" data-block={id} data-bot={bot.id}>
			<div className="ps-two ps-bot">
				<div className="ps-row">
					{main ? (
						<MainLine
							botId={bot.id}
							thread={main}
							running={workers.filter((w) => w.state === "working").length}
							now={now}
							archive={archive}
						/>
					) : (
						<NoMain botId={bot.id} />
					)}
				</div>
				<button
					type="button"
					className="ps-ch"
					aria-expanded={open}
					aria-label={t("sidebar.spaceThreads", { name })}
					onClick={() => uiStore.getState().setBlock(id, !open)}
				>
					<i>
						<Icon name="chevronDown" size={16} aria-hidden />
					</i>
				</button>
			</div>
			<Fold open={open}>
				{() => (
					<div className="ps-in">
						{shown.length > 0 && (
							<section
								aria-label={t("assistantPane.workers")}
								data-testid="bot-workers"
								data-bot={bot.id}
							>
								{shown.map((th) => (
									<div key={th.id} className="ps-row" data-row={th.id}>
										<ThreadRow thread={th} now={now} />
									</div>
								))}
								{fold > 0 && (
									<Rest
										open={all}
										label={
											all
												? t("sidebar.showFewer")
												: t("sidebar.restCount", { count: hidden })
										}
										onToggle={() => uiStore.getState().toggleSectionRows(id)}
									/>
								)}
							</section>
						)}
						{conversations.map((th) => (
							<ConversationLine
								key={th.id}
								thread={th}
								now={now}
								archive={archive}
							/>
						))}
						<NewChat botId={bot.id} disabled={unavailable} />
						{bot.computerBinding !== "none" && (
							<Link
								to={computer}
								className="ps-simple"
								data-testid="assistant-computer-row"
								onPointerEnter={() => preloadRouteForPath(computer)}
								onFocus={() => preloadRouteForPath(computer)}
								onClick={closeOnCompact}
							>
								{simpleRow("laptop", t("assistantPane.computer"))}
								<Icon name="chevronRight" size={14} aria-hidden />
							</Link>
						)}
						<ArchivedChats botId={bot.id} now={now} archive={archive} />
					</div>
				)}
			</Fold>
		</section>
	);
}

const RoomLine = memo(function RoomLine({
	room,
	now,
}: {
	room: Room;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const path = roomPath(room.id);
	const { anchor } = usePaneLink(path);
	const busy = room.members.some((m) => m.active && m.working);
	const last = room.lastMessage;
	return (
		<div className="ps-row">
			<a
				href={anchor.href}
				aria-current={anchor["aria-current"]}
				onClick={anchor.onClick}
				onPointerEnter={() => preloadRouteForPath(path)}
				onFocus={() => preloadRouteForPath(path)}
				data-room={room.id}
				className="ps-line"
			>
				<span className="ps-pic">
					<MemberStack members={room.members} size={20} />
					{busy && (
						<span
							role="img"
							aria-label={t("rooms.busy")}
							data-testid="room-busy"
							className="ps-busy"
						/>
					)}
				</span>
				<Words
					title={room.name}
					time={formatRelative(room.updatedAt, now)}
					unread={room.unread > 0}
					{...(last?.text ? { say: plainSnippet(last.text).text } : {})}
				/>
			</a>
		</div>
	);
});

function ArchivedRooms({ now }: { now: number }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const rooms = useRooms(true, open);
	const list = rooms.data?.rooms;
	return (
		<PhoneMore
			icon="archive"
			title={t("rooms.archived")}
			onOpenChange={setOpen}
		>
			{() => (
				<>
					<PaneLoadError query={rooms} />
					{list?.map((r) => (
						<RoomLine key={r.id} room={r} now={now} />
					))}
					{list?.length === 0 && (
						<div className="ps-none-line">
							<EmptyLine>{t("sidebar.empty")}</EmptyLine>
						</div>
					)}
				</>
			)}
		</PhoneMore>
	);
}

function Rooms({ now, enabled }: { now: number; enabled: boolean }): ReactNode {
	const { t } = useTranslation();
	const bots = useBots(false, enabled).data?.bots;
	const query = useRooms(false, enabled);
	const rooms = query.data?.rooms ?? [];
	// 少于两个 Bot 建不了房间
	const enough = (bots?.length ?? 0) >= 2;
	if (!enough && rooms.length === 0) return null;
	return (
		<section className="ps-grp" data-testid="assistant-rooms">
			<h3>
				{t("rooms.title")}
				{enough && (
					<button
						type="button"
						aria-label={t("rooms.new")}
						onClick={() => openShellDialog({ kind: "newRoom" })}
					>
						<Icon name="plus" size={17} aria-hidden />
					</button>
				)}
			</h3>
			<div className="ps-bl">
				<PaneLoadError query={query} />
				{rooms.map((r) => (
					<RoomLine key={r.id} room={r} now={now} />
				))}
				{query.data && rooms.length === 0 && (
					<div className="ps-none-line">
						<EmptyLine>{t("rooms.listEmpty")}</EmptyLine>
					</div>
				)}
				<ArchivedRooms now={now} />
			</div>
		</section>
	);
}

export const PhoneBotsPane = memo(function PhoneBotsPane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLDivElement>(null);
	const current = useCurrentBotId();
	const belongs = useCallback(
		(th: Thread) =>
			Boolean(th.main) || th.kind === "assistant" || Boolean(th.originBotId),
		[],
	);
	const threads = useActiveThreads(active, belongs);
	const now = useNow(active);
	const archive = useArchiveAssistantConversation();
	// 第一次翻到这页才取，之后沿用缓存
	const [visited, setVisited] = useState(active);
	useEffect(() => {
		if (active) setVisited(true);
	}, [active]);
	const bots = useBots(false, visited);
	const status = useCoordinatorStatus(visited);
	const unavailable = status.data?.available === false;
	const loaded = useIndex((s) => s.loaded);

	// 正在看的 Bot 还没有主线时让服务端建一条，每个只试一次
	const main = selectAssistantConversations(threads, current).main;
	const ensured = useRef(new Set<string>());
	useEffect(() => {
		if (!active || !loaded || main || status.data?.available !== true) return;
		if (ensured.current.has(current)) return;
		ensured.current.add(current);
		ensureBotMain(current).catch(() => undefined);
	}, [active, loaded, main, status.data?.available, current]);

	// 右栏「N 个在跑」：展开那个 Bot，滚到它派出的线程
	const reveal = useBotWorkersReveal();
	const ready = Boolean(bots.data) && loaded;
	useEffect(() => {
		if (!reveal || !ready) return;
		settleBotWorkersReveal(reveal.seq);
		uiStore.getState().setBlock(`bot:${reveal.botId}`, true);
		const timer = setTimeout(
			() => {
				const el = box.current?.querySelector(
					`[data-testid="bot-workers"][data-bot="${CSS.escape(reveal.botId)}"]`,
				);
				const sc = box.current;
				if (!el || !sc) return;
				sc.scrollTo({
					top:
						sc.scrollTop +
						el.getBoundingClientRect().top -
						sc.getBoundingClientRect().top -
						72,
					behavior: motionAllowed() ? "smooth" : "instant",
				});
			},
			motionAllowed() ? 300 : 20,
		);
		return () => clearTimeout(timer);
	}, [reveal, ready]);
	return (
		<PaneLinks>
			<PhoneLook.Provider value={true}>
				<div
					ref={box}
					className="ps-scroll"
					data-ps-scroll=""
					data-testid="sidebar-assistant"
				>
					<div className="ps-pane">
						<PhoneInbox now={now} bare />
						<section className="ps-grp">
							<h3>
								{t("tabBar.bots")}
								<Link
									to="/settings/bots"
									aria-label={t("bots.manage")}
									data-testid="bot-strip-manage"
									onClick={closeOnCompact}
								>
									<Icon name="settings" size={17} aria-hidden />
								</Link>
							</h3>
							{unavailable && (
								<Callout tone="warn" title={t("coordinator.unavailableTitle")}>
									{status.data?.reason}
								</Callout>
							)}
							<PaneLoadError query={bots} />
							{bots.data?.bots.map((b) => (
								<BotBlock
									key={b.id}
									bot={b}
									current={b.id === current}
									threads={threads}
									now={now}
									archive={archive}
									unavailable={unavailable}
								/>
							))}
						</section>
						<Rooms now={now} enabled={visited} />
					</div>
				</div>
			</PhoneLook.Provider>
		</PaneLinks>
	);
});

export const PhoneProjectsPane = memo(function PhoneProjectsPane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { pathname } = useLocation();
	const now = useNow(active);
	const threads = useActiveThreads(active);
	const projects = useProjects();
	const list = useMemo(
		() => (projects.data?.projects ?? []).filter((p) => !p.archivedAt),
		[projects.data],
	);
	const activity = useMemo(
		() => projectActivity(Object.values(threads)),
		[threads],
	);
	const here = (to: string) =>
		pathname === to || pathname.startsWith(`${to}/`) ? "page" : undefined;
	return (
		<div className="ps-scroll" data-ps-scroll="">
			<div className="ps-pane" data-testid="sidebar-projects">
				<section className="ps-bl">
					<div className="ps-two">
						<Link
							to="/projects"
							className="ps-simple"
							aria-current={pathname === "/projects" ? "page" : undefined}
							onPointerEnter={() => preloadRouteForPath("/projects")}
							onFocus={() => preloadRouteForPath("/projects")}
							onClick={closeOnCompact}
						>
							{simpleRow("folder", t("projectsPane.overview"))}
						</Link>
						<Link
							to="/projects/new"
							className="ps-txt"
							aria-label={t("projects.new")}
							onClick={closeOnCompact}
						>
							<Icon name="plus" size={18} aria-hidden />
						</Link>
					</div>
				</section>
				<PaneLoadError query={projects} />
				{list.length > 0 && (
					<section className="ps-bl">
						{list.map((p) => {
							const a = activity.get(p.id);
							const to = `/projects/${p.id}`;
							return (
								<div key={p.id} className="ps-row">
									<Link
										to={to}
										aria-current={here(to)}
										onPointerEnter={() => preloadRouteForPath(to)}
										onFocus={() => preloadRouteForPath(to)}
										onClick={closeOnCompact}
										className="ps-line"
									>
										<span className="ps-pic">
											<ProjectBadge name={p.name} icon={p.icon} size={40} />
										</span>
										<Words
											title={p.name}
											say={t("projectsPane.meta", {
												count: a?.threads ?? 0,
												ago: formatRelative(lastActive(p, a), now),
											})}
										/>
									</Link>
								</div>
							);
						})}
					</section>
				)}
			</div>
		</div>
	);
});

const MODE_ICON = { light: "sun", dark: "moon", system: "monitor" } as const;
const GROUPS: readonly MoreEntry["group"][] = ["settings", "overview"];

export const PhoneMorePane = memo(function PhoneMorePane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const conn = useConnection((s) => s.status);
	const mode = useTheme((s) => s.mode);
	const { pathname } = useLocation();
	// 横屏停在设置页时，设置的目录在侧栏里
	if (useSettingsNavInSidebar()) return <MorePane active={active} />;
	const entry = (e: MoreEntry) => (
		<Link
			key={e.key}
			to={e.to}
			data-more-entry={e.key}
			className="ps-simple"
			aria-current={
				pathname === e.to || pathname.startsWith(`${e.to}/`)
					? "page"
					: undefined
			}
			onPointerEnter={() => preloadRouteForPath(e.to)}
			onFocus={() => preloadRouteForPath(e.to)}
			onClick={closeOnCompact}
		>
			{simpleRow(e.icon, t(e.labelKey as ParseKeys))}
			<Icon name="chevronRight" size={14} aria-hidden />
		</Link>
	);
	return (
		<div className="ps-scroll" data-ps-scroll="">
			<div className="ps-pane" data-testid="sidebar-more">
				{conn !== "open" && (
					<section className="ps-bl">
						<div data-testid="sidebar-connection" className="ps-simple">
							<span className="ps-sic">
								<StatusDot
									tone={conn === "unauthorized" ? "err" : "warn"}
									pulse={conn !== "unauthorized"}
								/>
							</span>
							<span className="ps-name">{t(`connection.${conn}`)}</span>
						</div>
					</section>
				)}
				{GROUPS.map((g) => (
					<section key={g} className="ps-bl" data-more-group={g}>
						{g === "settings" && (
							<button
								type="button"
								className="ps-simple"
								onClick={() => themeStore.getState().cycleMode()}
							>
								{simpleRow(
									MODE_ICON[mode] satisfies IconName,
									t("sidebar.theme"),
								)}
								<em>{t(`appearance.modes.${mode}`)}</em>
							</button>
						)}
						{MORE_ENTRIES.filter((e) => e.group === g).map(entry)}
					</section>
				))}
			</div>
		</div>
	);
});
