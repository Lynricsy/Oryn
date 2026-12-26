/**
 * 「助手」分区侧栏：全局助手的会话列表。不设分区标题行（底栏选中态已表明分区）。
 * 多 Bot（M44）：最上面（滚动区之外）是一行 Bot 头像条（`BotStrip`：只放 28px 头像，名字在悬停卡片与读屏文字里，下面主线行
 * 也写着当前 Bot 的名字；当前 Bot 的头像是圆角方块、底下一道强调色短线，悬停的露出更短的线；主线有未读时头像角上带未读点；
 * 主 Bot 在前，末尾「管理 Bots」→ 设置；Bot 多了换到下一行（不横滚：每一项和齿轮都始终看得见、点得到）；只有主 Bot 时不显示），
 * 下面的一切都属于当前 Bot（`useCurrentBotId`：`/assistant/b/<id>` 或所看对话的 `botId`，缺省主 Bot）。
 * 先是它的主线（M19）置顶行：头像与名字（主 Bot 没设名字用「全局助手」）+ 未读点或相对时间，链到 `/assistant/b/<id>`；
 * 索引加载完、协调宿主可用而索引里还没有该 Bot 的主线时，确保一次（`ensureBotMain`）。主线行下面直接挂「它派出的」（M48）：
 * 当前 Bot 派出的未归档工作线程（`originBotId`，选择与排序见 `lib/bot-workers.ts`），像 Orca 的侧栏那样画成主线行的子树
 * （同线程分区子线程树的引导线，不设分组标题；没有主线行时平铺），行复用线程分区的 `ThreadRow`（不带子线程树）；
 * 活的全显示、其余最多 3 条，末尾分支「再显示 N 个」；没有 worker 时整组不渲染。这棵树是 `#bot-workers`
 * （带名字的 `<section>`、`data-testid="bot-workers"`），`revealBotWorkers(botId)` 让它滚进侧栏可视区（不在助手分区或当前 Bot 不是它时
 * 先导航到该 Bot 的主线页）。再下是「助手的电脑」（M19；M44 起按 Bot：主 Bot 是 `/assistant/computer`，专职 Bot 是
 * `/assistant/b/<id>/computer`），电脑绑定为 `none` 时不显示（绑定还没读到时只给主 Bot 显示）。
 * 再下是「新对话」（带当前 Bot 的 `botId`；协调宿主不可用时禁用，下面一条警告）；
 * 会话行 = 状态图标 + 标题卡图标（有则显示）+ 标题 + 未读点或相对时间，悬停 / 聚焦时行尾出现归档按钮；末尾折叠组「已归档」展开才拉取。
 * 链接的 textContent 只等于标题（时间走 `data-time` 伪元素）。主线不在对话列表里。
 * 主人与几个 Bot 的群聊房间（M46）跨 Bot，不跟随当前 Bot，放在列表末尾自成一组「房间」：行 = 成员头像叠（aria-hidden）+ 房间名
 * + 有成员在想时的中性忙碌标记 + 未读点或相对时间；标题行带「新建房间」（对话框：选 2–6 个 Bot）；末尾折叠组「已归档的房间」展开才拉取。
 * 至少有 2 个未归档的 Bot、或已经有房间时才出现。
 * 主线行与各对话行（含已归档）都有右键菜单（`assistantRowGroups`）；归档一律走侧栏宿主的 `archive`，行归档后即卸载，不能用行自己的。
 * 顶部（滚动区之外，同线程分区的收件箱入口）：所有 Bot 合计有等你的事（`useAttention()` 的 `waiting`，含派出的线程）时一行
 * 「N 件等你」→ `/inbox`；没有时不显示。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	memo,
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, NavLink, useLocation, useNavigate } from "react-router";
import { type Bot, ensureBotMain, useBots } from "../../api/bot-queries";
import type { Thread } from "../../api/client";
import { useCoordinatorStatus } from "../../api/coordinator-queries";
import { useBotIdentity } from "../../api/identity-queries";
import { type Room, useRooms } from "../../api/room-queries";
import { createAssistantConversation } from "../../api/space-queries";
import {
	archivedAssistantKey,
	selectAssistantConversations,
	useArchiveAssistantConversation,
	useArchivedConversations,
} from "../../lib/assistant-conversations";
import {
	selectBotWorkers,
	settleBotWorkersReveal,
	splitBotWorkers,
	useBotWorkersReveal,
} from "../../lib/bot-workers";
import {
	botComputerPath,
	botPath,
	PRIMARY_BOT_ID,
	roomPath,
	threadBotId,
	useCurrentBotId,
} from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import { formatRelative } from "../../lib/format";
import { intentGeneration } from "../../lib/intent";
import { motionAllowed } from "../../lib/motion";
import { sectionOf } from "../../lib/sections";
import { parseTitleCard } from "../../lib/title";
import { preloadRouteForPath } from "../../routes/preload";
import { openShellDialog } from "../../state/shell-dialog";
import { useIndex } from "../../state/stores";
import { AssistantMark } from "../assistant/AssistantMark";
import { useBotName } from "../assistant/bot-name";
import { MemberStack } from "../room/members";
import { assistantRowGroups } from "../thread/thread-row-menu";

import { AvatarTile } from "../ui/AvatarTile";
import { Callout, firstGrapheme } from "../ui/data";
import { Icon } from "../ui/icons";
import { describeError, IconButton, ThreadStateIcon } from "../ui/primitives";
import { EmptyLine } from "../ui/QueryState";
import { hoverCard } from "./hover-card/target";
import { useInboxCounts } from "./inbox-counts";
import {
	CardGlyph,
	closeOnCompact,
	Group,
	GroupIcon,
	LIST_ROW,
	NAV_ROW,
	PANE_SCROLL,
	PaneLinks,
	PaneLoadError,
	UnreadDot,
	useActiveThreads,
	useNow,
	usePaneLink,
} from "./pane-parts";
import { ThreadRow, TreeBranch } from "./ThreadsPane";

type Archive = (threadId: string) => Promise<void>;
/** 对话行（含主线）的右键菜单登记，挂在行链接上。 */
function useRowMenu(thread: Thread, archive: Archive, to: string) {
	const { t } = useTranslation();
	const link = usePaneLink(to);
	const qc = useQueryClient();
	const ctxRef = useContextTarget<HTMLAnchorElement>({
		items: () =>
			assistantRowGroups(thread, {
				navigate: link.links.navigate,
				t,
				archive,
				refreshArchived: () =>
					void qc.invalidateQueries({ queryKey: archivedAssistantKey }),
			}),
	});
	return { ctxRef, anchor: link.anchor, isActive: link.isActive, t };
}

/**
 * Bot 头像条里的一项：只有头像（名字在悬停卡片与读屏文字里）；当前 Bot 的头像是圆角方块、底下一道强调色短线（`aria-current`），
 * 其余是圆形，悬停时露出更短的线；主线有未读时头像右上角带未读点。
 * 头像可选：专职 Bot 没设头像时画名字首字（不是人人一样的 sparkle，触屏上没有悬停提示也认得出）；主 Bot 仍是 sparkle 标记。
 */
const BotStripItem = memo(function BotStripItem({
	bot,
	current,
	unread,
}: {
	bot: Bot;
	current: boolean;
	unread: boolean;
}): ReactNode {
	const name = useBotName(bot.id);
	const { avatar } = useBotIdentity(bot.id);
	const { t } = useTranslation();
	return (
		<Link
			to={botPath(bot.id)}
			onClick={closeOnCompact}
			aria-current={current ? "true" : undefined}
			{...hoverCard("bot", bot.id)}
			// 头像横排：卡片放在它下面，不隔着其它头像
			data-hc-side="bottom"
			data-bot={bot.id}
			className="group/bot relative grid h-10 w-9 shrink-0 place-items-center rounded-lg"
		>
			<span className="relative inline-flex">
				<AvatarTile
					of="assistant"
					identity={avatar}
					size={28}
					tone="accent"
					shape={current ? "tile" : "circle"}
					fallback={
						bot.id === PRIMARY_BOT_ID ? (
							<Icon name="sparkle" size={18} aria-hidden />
						) : (
							// 首字比字形头像小一号（约头像的 0.43），中文在圆里不显得挤
							<span className="font-medium text-[12px]">
								{firstGrapheme(name)}
							</span>
						)
					}
				/>
				{unread && (
					<span
						role="img"
						aria-label={t("sidebar.unread")}
						className="absolute -top-0.5 -right-0.5 h-2 w-2 rounded-full bg-accent ring-2 ring-[var(--panel)]"
					/>
				)}
			</span>
			<span
				aria-hidden
				className={`absolute bottom-0.5 left-1/2 h-[3px] w-4 -translate-x-1/2 rounded-full bg-accent transition-transform duration-150 ${current ? "scale-x-100" : "scale-x-0 group-hover/bot:scale-x-50"}`}
			/>
			<span className="sr-only">{name}</span>
		</Link>
	);
});

/**
 * Bot 头像条：未归档的 Bot，主 Bot 在前（服务端顺序），末尾「管理 Bots」。Bot 多了换行而不是横向滚动：
 * 侧栏只有约 288px，横滚会把末尾的 Bot 与齿轮藏到视口外，而纵向滚轮推不动它。只有主 Bot（或列表还没到）时不显示。
 */
function BotStrip({
	current,
	unread,
	enabled,
}: {
	current: string;
	unread: ReadonlySet<string>;
	enabled: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const bots = useBots(false, enabled).data?.bots;
	if (!bots || bots.length <= 1) return null;
	return (
		<nav
			aria-label={t("bots.switcher")}
			data-testid="bot-strip"
			className="mx-2 mb-1 flex shrink-0 flex-wrap items-center gap-0.5 border-border border-b"
		>
			{bots.map((b) => (
				<BotStripItem
					key={b.id}
					bot={b}
					current={b.id === current}
					unread={unread.has(b.id)}
				/>
			))}
			<Link
				to="/settings/bots"
				onClick={closeOnCompact}
				title={t("bots.manage")}
				aria-label={t("bots.manage")}
				data-testid="bot-strip-manage"
				className="grid h-10 w-9 shrink-0 place-items-center"
			>
				<span className="grid h-7 w-7 place-items-center rounded-full border border-border border-dashed text-muted transition-colors duration-150 hover:border-fg/40 hover:text-fg">
					<Icon name="settings" size={14} aria-hidden />
				</span>
			</Link>
		</nav>
	);
}

const ConversationRow = memo(function ConversationRow({
	thread,
	now,
	archive,
}: {
	thread: Thread;
	now: number;
	archive: Archive;
}): ReactNode {
	const to = `/assistant/${thread.id}`;
	const { ctxRef, anchor, isActive, t } = useRowMenu(thread, archive, to);
	// 已归档的行不出归档按钮（取消归档在右键菜单里）
	const archivable = !thread.archivedAt;
	const card = parseTitleCard(thread.title);
	const title = card.text || t("assistant.untitled");
	const stamp = formatRelative(thread.lastMessageAt ?? thread.updatedAt, now);
	return (
		<div className="sb-conversation group/row relative">
			<a
				href={anchor.href}
				aria-current={anchor["aria-current"]}
				onClick={anchor.onClick}
				ref={ctxRef}
				{...hoverCard("thread", thread.id)}
				data-ctx-touch=""
				onPointerEnter={() => preloadRouteForPath(to)}
				onFocus={() => preloadRouteForPath(to)}
				className={NAV_ROW({ isActive })}
			>
				<ThreadStateIcon state={thread.state} size={14} error={thread.error} />
				{card.icon && <CardGlyph icon={card.icon} />}
				<span
					className={`min-w-0 flex-1 truncate ${thread.unread ? "font-medium" : ""}`}
				>
					{title}
				</span>
				{thread.unread ? (
					<UnreadDot />
				) : (
					<span
						aria-hidden
						data-time={stamp}
						className={`shrink-0 font-normal text-2xs text-faint tabular-nums after:content-[attr(data-time)] ${archivable ? "group-focus-within/row:invisible group-hover/row:invisible" : ""}`}
					/>
				)}
			</a>
			{archivable && (
				<IconButton
					icon="archive"
					box="xs"
					label={t("assistantPane.archiveOne", { title })}
					className="pointer-events-none absolute top-1 right-1 bg-[var(--sb-hover)] opacity-0 focus-visible:pointer-events-auto focus-visible:opacity-100 group-hover/row:pointer-events-auto group-hover/row:opacity-100"
					onClick={() => void archive(thread.id).catch(() => undefined)}
				/>
			)}
		</div>
	);
});

const Conversations = memo(function Conversations({
	list,
	now,
	archive,
}: {
	list: Thread[];
	now: number;
	archive: Archive;
}) {
	const { t } = useTranslation();
	return (
		<div className="mt-1 mb-2 flex flex-col">
			{list.map((th) => (
				<ConversationRow key={th.id} thread={th} now={now} archive={archive} />
			))}
			{list.length === 0 && (
				<div className="px-3">
					<EmptyLine>{t("assistantPane.empty")}</EmptyLine>
				</div>
			)}
		</div>
	);
});

/**
 * 主线的置顶行：Bot 的头像与名字，未读时是未读点，否则是最近活动的相对时间。
 * 链到该 Bot 的落地页；停在主线的旧地址（`/assistant/<主线 id>`）时同样是选中态。
 */
function MainRow({
	botId,
	thread,
	now,
	archive,
}: {
	botId: string;
	thread: Thread;
	now: number;
	archive: Archive;
}): ReactNode {
	const name = useBotName(botId);
	const { pathname } = useLocation();
	const to = botPath(botId);
	const { ctxRef, anchor } = useRowMenu(thread, archive, to);
	const stamp = formatRelative(thread.lastMessageAt ?? thread.updatedAt, now);
	const active = pathname === to || pathname === `/assistant/${thread.id}`;
	return (
		<a
			href={anchor.href}
			onClick={anchor.onClick}
			ref={ctxRef}
			{...hoverCard("bot", botId)}
			data-ctx-touch=""
			aria-current={active ? "page" : undefined}
			data-testid="assistant-main-row"
			className={NAV_ROW({ isActive: active })}
		>
			<span className="grid h-[22px] w-[22px] shrink-0 place-items-center">
				<AssistantMark size={20} botId={botId} />
			</span>
			<span
				className={`min-w-0 flex-1 truncate ${thread.unread ? "font-medium" : ""}`}
			>
				{name}
			</span>
			{thread.unread ? (
				<UnreadDot />
			) : (
				<span
					aria-hidden
					data-time={stamp}
					className="shrink-0 font-normal text-2xs text-faint tabular-nums after:content-[attr(data-time)]"
				/>
			)}
		</a>
	);
}

/** 已归档的助手对话，按当前 Bot 过滤。 */
const ArchivedConversations = memo(function ArchivedConversations({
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
	const live = useIndex((s) => s.threads);
	const list = open
		? archived.data?.threads.filter(
				(th) =>
					th.kind === "assistant" &&
					threadBotId(th) === botId &&
					// 列表取回之后又移出归档的（撤销、接着聊）不再列在这里
					(live[th.id] ?? th).archivedAt,
			)
		: undefined;
	return (
		<Group
			fold
			title={t("sidebar.archived")}
			icon={<GroupIcon name="archive" />}
			open={open}
			onOpenChange={setOpen}
		>
			<PaneLoadError query={archived} />
			{list?.map((th) => (
				<ConversationRow key={th.id} thread={th} now={now} archive={archive} />
			))}
			{list?.length === 0 && (
				<div className="px-3">
					<EmptyLine>{t("sidebar.empty")}</EmptyLine>
				</div>
			)}
		</Group>
	);
});

/** 房间行：成员头像叠 + 房间名 + 中性忙碌标记（有成员在想）+ 未读点或相对时间。 */
const RoomRow = memo(function RoomRow({
	room,
	now,
}: {
	room: Room;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const busy = room.members.some((m) => m.active && m.working);
	const unread = room.unread > 0;
	const stamp = formatRelative(room.updatedAt, now);
	const { anchor, isActive } = usePaneLink(roomPath(room.id));
	return (
		<a
			href={anchor.href}
			aria-current={anchor["aria-current"]}
			onClick={anchor.onClick}
			onPointerEnter={() => preloadRouteForPath(roomPath(room.id))}
			onFocus={() => preloadRouteForPath(roomPath(room.id))}
			{...hoverCard("room", room.id)}
			data-room={room.id}
			className={NAV_ROW({ isActive })}
		>
			<MemberStack members={room.members} size={16} />
			<span
				className={`min-w-0 flex-1 truncate ${unread ? "font-medium" : ""}`}
			>
				{room.name}
			</span>
			{busy && (
				<span
					role="img"
					aria-label={t("rooms.busy")}
					data-testid="room-busy"
					className="h-1.5 w-1.5 shrink-0 animate-pulse rounded-full bg-faint"
				/>
			)}
			{unread ? (
				<UnreadDot />
			) : (
				<span
					aria-hidden
					data-time={stamp}
					className="shrink-0 font-normal text-2xs text-faint tabular-nums after:content-[attr(data-time)]"
				/>
			)}
		</a>
	);
});

/** 已归档的房间：展开才拉取。 */
function ArchivedRooms({ now }: { now: number }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const rooms = useRooms(true, open);
	const list = open ? rooms.data?.rooms : undefined;
	return (
		<Group
			fold
			title={t("rooms.archived")}
			icon={<GroupIcon name="archive" />}
			open={open}
			onOpenChange={setOpen}
		>
			<PaneLoadError query={rooms} />
			{list?.map((r) => (
				<RoomRow key={r.id} room={r} now={now} />
			))}
			{list?.length === 0 && (
				<div className="px-3">
					<EmptyLine>{t("sidebar.empty")}</EmptyLine>
				</div>
			)}
		</Group>
	);
}

/** 「房间」组（M46）：跨 Bot，不按当前 Bot 过滤。 */
const RoomsGroup = memo(function RoomsGroup({
	now,
	enabled,
}: {
	now: number;
	enabled: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const bots = useBots(false, enabled).data?.bots;
	const query = useRooms(false, enabled);
	const rooms = query.data?.rooms ?? [];
	const enough = (bots?.length ?? 0) >= 2;
	if (!enough && rooms.length === 0) return null;
	return (
		<div data-testid="assistant-rooms" className="mb-1.5">
			<Group
				title={t("rooms.title")}
				icon={<GroupIcon name="room" />}
				count={rooms.length > 0 ? rooms.length : undefined}
				action={
					<IconButton
						icon="plus"
						box="xs"
						label={t("rooms.new")}
						disabled={!enough}
						disabledReason={t("rooms.tooFewBots")}
						onClick={() => openShellDialog({ kind: "newRoom" })}
					/>
				}
			>
				{rooms.map((r) => (
					<RoomRow key={r.id} room={r} now={now} />
				))}
				<PaneLoadError query={query} />
				{query.data && rooms.length === 0 && (
					<div className="px-3">
						<EmptyLine>{t("rooms.listEmpty")}</EmptyLine>
					</div>
				)}
				<ArchivedRooms now={now} />
			</Group>
		</div>
	);
});

/** worker 行挂在主线行下面时的缩进（rem）：状态图标落在主线头像中线右侧，拐线与线程分区的子线程树同长。 */
const WORKER_DEPTH = 1.25;
/** 主线行头像的中线（`NAV_ROW` 的 pl-2 + 22px 头像框的一半，减去半根线宽）。 */
const MAIN_GUIDE_LEFT = "calc(0.5rem + 10px)";

/**
 * 「它派出的」（M48）：当前 Bot 派出的未归档工作线程，像 Orca 的侧栏那样直接挂在主线行下面成一棵树
 * （同线程分区子线程树的引导线，不另设分组标题；没有主线行时平铺）。只在本 Bot 的 worker 变更时更新列表。
 * 没有 worker 时不渲染。`revealBotWorkers` 的请求在这里落地（`revealable`：此刻在助手分区）：
 * 不在侧栏可视区时滚过去（只滚侧栏自己的滚动区，不用 scrollIntoView）。索引还没到时请求留着，到了再处理。
 */
const BotWorkers = memo(function BotWorkers({
	active,
	botId,
	now,
	attached,
	revealable,
	scroller,
}: {
	active: boolean;
	botId: string;
	now: number;
	/** 上面有主线行：画成它的子树 */
	attached: boolean;
	revealable: boolean;
	scroller: RefObject<HTMLDivElement | null>;
}): ReactNode {
	const { t } = useTranslation();
	const belongs = useCallback(
		(th: Thread) => th.originBotId === botId,
		[botId],
	);
	const threads = useActiveThreads(active, belongs);
	const workers = useMemo(
		() => selectBotWorkers(threads, botId),
		[threads, botId],
	);
	const loaded = useIndex((s) => s.loaded);
	const [expanded, setExpanded] = useState(false);
	// 待滚动的请求序号（0 = 没有）：渲染提交后再量位置
	const [scrollTo, setScrollTo] = useState(0);
	const box = useRef<HTMLDivElement>(null);
	const reveal = useBotWorkersReveal();
	const pending =
		revealable && loaded && reveal?.botId === botId ? reveal.seq : null;
	const has = workers.length > 0;
	useEffect(() => {
		if (pending === null) return;
		settleBotWorkersReveal(pending);
		if (has) setScrollTo(pending);
	}, [pending, has]);
	useLayoutEffect(() => {
		const el = box.current;
		const sc = scroller.current;
		if (!scrollTo || !el || !sc) return;
		const r = el.getBoundingClientRect();
		const view = sc.getBoundingClientRect();
		if (r.top >= view.top && r.bottom <= view.bottom) return;
		sc.scrollTo?.({
			top: Math.max(0, r.top - view.top + sc.scrollTop - 4),
			behavior: motionAllowed() ? "smooth" : "auto",
		});
	}, [scrollTo, scroller]);
	if (!has) return null;
	const { shown, hidden } = splitBotWorkers(workers, expanded);
	const depth = attached ? WORKER_DEPTH : 0;
	const items: { key: string; node: ReactNode }[] = shown.map((th) => ({
		key: th.id,
		node: <ThreadRow thread={th} depth={depth} now={now} />,
	}));
	if (hidden > 0)
		items.push({
			key: "more",
			node: (
				<button
					type="button"
					data-testid="bot-workers-more"
					// 文字与 worker 标题对齐：缩进 + 14px 状态图标 + 8px 间距
					style={{ paddingLeft: `calc(${0.5 + depth}rem + 22px)` }}
					className="flex h-8 w-full items-center rounded-lg pr-2 text-left text-faint text-xs transition-colors duration-150 hover:bg-[var(--sb-hover)] hover:text-fg"
					onClick={() => setExpanded(true)}
				>
					{t("assistantPane.workersMore", { count: hidden })}
				</button>
			),
		});
	return (
		// pt-0.5：第一根拐线从主线头像下沿起笔，不压在头像上
		<section
			ref={box}
			id="bot-workers"
			aria-label={t("assistantPane.workers")}
			data-testid="bot-workers"
			data-bot={botId}
			className={attached ? "pt-0.5" : "mt-1"}
		>
			{items.map(({ key, node }, i) =>
				attached ? (
					<TreeBranch
						key={key}
						left={MAIN_GUIDE_LEFT}
						width="calc(1rem - 9px)"
						last={i === items.length - 1}
					>
						{node}
					</TreeBranch>
				) : (
					<div key={key}>{node}</div>
				),
			)}
		</section>
	);
});

/** 「N 件等你」：与线程分区收件箱入口的「等你的」同一个数，链到收件箱；N 为 0 时不渲染。写法同线程分区的收件箱入口（数字已在文案里，不再加计数签）。 */
function AttentionEntry(): ReactNode {
	const { t } = useTranslation();
	const count = useInboxCounts().you;
	if (count === 0) return null;
	return (
		<div className="focus-inset shrink-0 px-2 pb-1">
			<NavLink
				to="/inbox"
				data-testid="attention-entry"
				aria-label={t("attention.entryLabel", { count })}
				onClick={closeOnCompact}
				className={NAV_ROW}
			>
				<Icon
					name="tray"
					size={14}
					aria-hidden
					className="shrink-0 text-muted"
				/>
				<span className="min-w-0 flex-1 truncate">
					{t("attention.entry", { count })}
				</span>
			</NavLink>
		</div>
	);
}

export const AssistantPane = memo(function AssistantPane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { pathname } = useLocation();
	const currentBot = useCurrentBotId();
	// 离开专职 Bot 时，非助手路由会回落到主 Bot；不要在滑出时换掉整列。
	const lastBot = useRef(currentBot);
	useLayoutEffect(() => {
		if (active) lastBot.current = currentBot;
	}, [active, currentBot]);
	const botId = active ? currentBot : lastBot.current;
	const scroller = useRef<HTMLDivElement>(null);
	const inAssistant = sectionOf(pathname) === "assistant";
	// 「展开并滚入视野」请求的不是此刻在看的 Bot（或不在助手分区）：先到该 Bot 的主线页，分组再接手
	const reveal = useBotWorkersReveal();
	useEffect(() => {
		if (!reveal || (inAssistant && reveal.botId === currentBot)) return;
		const to = botPath(reveal.botId);
		if (pathname !== to) navigate(to);
	}, [reveal, inAssistant, currentBot, pathname, navigate]);
	const belongs = useCallback(
		(th: Thread) =>
			Boolean(th.main) ||
			(th.kind === "assistant" && threadBotId(th) === botId),
		[botId],
	);
	const threads = useActiveThreads(active, belongs);
	const { main, conversations, unread } = useMemo(
		() => selectAssistantConversations(threads, botId),
		[threads, botId],
	);
	const loaded = useIndex((s) => s.loaded);
	// 宿主是常驻的侧栏 pane（行归档后即卸载）：完成时按最新路由判断是否回 landing
	const archive = useArchiveAssistantConversation();
	// 离屏隐藏的助手侧栏不预发 /bots /rooms /coordinator，首次激活后开启并沿用缓存
	const [visited, setVisited] = useState(active);
	useEffect(() => {
		if (active) setVisited(true);
	}, [active]);
	const status = useCoordinatorStatus(visited);
	const now = useNow(active);
	const [error, setError] = useState<unknown>(null);
	const [creating, setCreating] = useState(false);
	const unavailable = status.data?.available === false;
	const available = status.data?.available === true;
	// 电脑绑定（取自选择条同一份 Bot 列表，不另发请求）：`none` 不显示电脑入口；还没读到时只给主 Bot 显示（同 M44 之前）
	const binding = useBots(false, visited).data?.bots.find(
		(b) => b.id === botId,
	)?.computerBinding;
	const hasComputer = binding ? binding !== "none" : botId === PRIMARY_BOT_ID;
	// 还没有该 Bot 的主线时让服务端建一条（每个 Bot 只试一次；失败时侧栏照常，只是没有主线行）
	const ensured = useRef(new Set<string>());
	useEffect(() => {
		if (!active || !loaded || main || !available || ensured.current.has(botId))
			return;
		ensured.current.add(botId);
		ensureBotMain(botId).catch(() => undefined);
	}, [active, loaded, main, available, botId]);
	const create = () => {
		setCreating(true);
		setError(null);
		const generation = intentGeneration();
		createAssistantConversation({ botId }).then(
			(th) => {
				setCreating(false);
				if (generation !== intentGeneration()) return;
				navigate(`/assistant/${th.id}`);
				closeOnCompact();
			},
			(err: unknown) => {
				setCreating(false);
				setError(err);
			},
		);
	};
	return (
		<PaneLinks>
			<AttentionEntry />
			<BotStrip current={botId} unread={unread} enabled={visited} />
			<div
				ref={scroller}
				data-testid="sidebar-assistant"
				className={PANE_SCROLL}
			>
				{main && (
					<MainRow botId={botId} thread={main} now={now} archive={archive} />
				)}
				<BotWorkers
					key={botId}
					active={active}
					botId={botId}
					now={now}
					attached={Boolean(main)}
					revealable={active && inAssistant}
					scroller={scroller}
				/>
				{hasComputer && (
					<NavLink
						to={botComputerPath(botId)}
						onPointerEnter={() => preloadRouteForPath(botComputerPath(botId))}
						onFocus={() => preloadRouteForPath(botComputerPath(botId))}
						onClick={closeOnCompact}
						data-testid="assistant-computer-row"
						className={NAV_ROW}
					>
						<span className="grid h-[22px] w-[22px] shrink-0 place-items-center">
							<Icon
								name="laptop"
								size={16}
								aria-hidden
								className="text-muted"
							/>
						</span>
						<span className="min-w-0 flex-1 truncate">
							{t("assistantPane.computer")}
						</span>
					</NavLink>
				)}
				<button
					type="button"
					className={`${LIST_ROW} disabled:opacity-50 disabled:hover:bg-transparent`}
					disabled={unavailable || creating}
					onClick={create}
				>
					<span className="grid h-[22px] w-[22px] shrink-0 place-items-center">
						<Icon name="plus" size={16} aria-hidden className="text-muted" />
					</span>
					<span className="min-w-0 flex-1 truncate">{t("assistant.new")}</span>
				</button>
				{error !== null && (
					<p role="alert" className="px-2.5 pb-1 text-err text-xs">
						{t("assistant.createFailed")} · {describeError(error, t)}
					</p>
				)}
				{unavailable && (
					<div className="px-1 pt-1 pb-2">
						<Callout tone="warn" title={t("coordinator.unavailableTitle")}>
							{status.data?.reason}
						</Callout>
					</div>
				)}
				<Conversations list={conversations} now={now} archive={archive} />
				<ArchivedConversations botId={botId} now={now} archive={archive} />
				<RoomsGroup now={now} enabled={visited} />
			</div>
		</PaneLinks>
	);
});
