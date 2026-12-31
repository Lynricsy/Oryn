/**
 * 收件箱 `/inbox`：跨线程的「需要你」分诊台，数据取实时线程索引与通知 store（随 index.patch / WS 通知变化，不另拉接口）。
 * 分类规则见 `lib/inbox.ts`：等你处理 → 出错 → 已完成未读 → 运行中（按紧急程度），节内按最后活动新的在前；空闲且已读的不列。
 * 页面自上而下：服务器磁盘快满的提醒（没有谁在等，不算数）→ 摘要（几件在等你 + 状态筛选胶囊，筛选只在本页生效）→ 分节。
 * 大数字与侧栏、首页、标签页标题是同一份清单的件数（`useWaitingQueue`）；出错、做完没看的只在胶囊和分节上各写各的。页头的分段按钮切换「按状态 / 按项目」分组，选择存 localStorage。
 * 每行写明它在等你什么：等你处理 = 最近一条未作答的 `input` 通知正文（问题原文）；已完成未读 = 最近的 `done` 通知正文；
 * 出错 = `thread.error.reason`，没有时取最近的 `error` 通知；运行中 = 当前意图（`activity`）。通知 store 只有最近 50 条，取不到就不显示预览。
 * 按状态分组时「等你处理」是独立卡片（主角），其余各节是一块面板列表；按项目分组时每个项目一块面板。
 * 已完成未读与出错的行悬停时可标为已读 / 归档；无悬停的设备不显示（线程页照样能做）。
 * M48：「等你处理」之后是「Bot 等你的」（跨 Bot 的确认卡 / 守门人卡 / 待答请求，`useAttention()` 的 `waiting` 去掉 worker——
 * Bot 派出的工作线程本来就在「等你处理」节里，行上带派出它的 Bot 小头像）；页面末尾是「接下来」（定时、研究话题）与
 * 「在等的事件」（GitHub 触发），不进 `INBOX_ORDER`、不受筛选影响。
 * agent 申请换 orb 配置也算等你，单独一节，点行进线程批准。
 * 页头与项目页、设置页同形：可拖动、按需放 ChromeLead / 侧栏开关 / 窗口控件。
 */

import type { TFunction } from "i18next";
import {
	type CSSProperties,
	Fragment,
	type ReactNode,
	useEffect,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useAttention } from "../api/attention-queries";
import type { Project, Thread, ThreadState } from "../api/client";
import { useOwnerQuestionsQuery } from "../api/owner-question-queries";
import { useProjects } from "../api/queries";
import { type Space, useSpaces } from "../api/space-queries";
import { useBotName } from "../components/assistant/bot-name";
import { QuickAnswer } from "../components/attention/QuickAnswer";
import { UpcomingList } from "../components/attention/UpcomingList";
import { WaitingList } from "../components/attention/WaitingCard";
import { useWaitingQueue } from "../components/attention/waiting-queue";
import { PageHeader, PageTop } from "../components/layout/PageHeader";
import { PAGE_LIST, PAGE_PAD } from "../components/layout/page-width";
import { CountPill, useNow } from "../components/layout/pane-parts";
import { Markdown } from "../components/markdown/Markdown";
import { useArchiveThread } from "../components/thread/ArchiveDialog";
import { approvalLine } from "../components/thread/approval-title";
import { threadRowGroups } from "../components/thread/thread-row-menu";
import { ProjectBadge, Sheet, TitleGlyph } from "../components/ui/data";
import { AssistantAvatar } from "../components/ui/IdentityAvatar";
import { Icon } from "../components/ui/icons";
import {
	describeError,
	EmptyState,
	IconButton,
	ThreadStateIcon,
	tabClass,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { diskLowTitle } from "../lib/attention";
import { PRIMARY_BOT_ID, threadBotId, workThreadPath } from "../lib/bots";
import { useContextTarget } from "../lib/context-menu/registry";
import { isDesktopAsk } from "../lib/desktop-ask";
import { formatRelative } from "../lib/format";
import {
	activityOf,
	groupByProject,
	groupByState,
	INBOX_ORDER,
	type InboxGroupBy,
	type InboxItem,
	type InboxState,
	inboxItems,
	inputAnswered,
	loadInboxGroupBy,
	saveInboxGroupBy,
	unclear,
	type WaitingEntry,
	waitingEntryHref,
} from "../lib/inbox";
import { useListPresence } from "../lib/list-presence";
import { plainError } from "../lib/model-error";
import { isCoordinatorThread } from "../lib/thread-kind";
import { parseTitleCard } from "../lib/title";
import { useBreakpoint } from "../lib/viewport";
import { patchThread } from "../state/actions";
import { type AppNotification, useNotifications } from "../state/notifications";
import { useIndex } from "../state/stores";
import { showToast } from "../state/toasts";

const GROUP_OPTIONS: readonly InboxGroupBy[] = ["state", "project"];

/** 分节标题与筛选胶囊的状态图标：已完成未读用空闲的勾。 */
const SECTION_GLYPH: Record<InboxState, ThreadState> = {
	you: "awaiting_input",
	ready: "idle",
	stopped: "error",
	running: "working",
};

/** 面板列表：圆角描边、行间分隔线；行贴边，焦点环向内画。 */
const PANEL =
	"focus-inset flex flex-col divide-y divide-border overflow-hidden rounded-lg border border-border bg-panel";

/** 首次进入的依次出场在这之后不再播（最多 12 档 × 40ms + 260ms，见 index.css 的 `.inbox-intro`）。 */
const INTRO_MS = 800;

/** 行的键含状态：同一线程换了分节算旧的离开、新的加入，两处各播各的。 */
function itemKey(i: InboxItem): string {
	return `${i.thread.id}:${i.state}`;
}

/** 离开的行插回原位：与 `inboxItems` 同序（最后活动新的在前）。 */
function byActivity(a: InboxItem, b: InboxItem): number {
	return activityOf(b.thread) - activityOf(a.thread);
}

type LiveItem = InboxItem & { leaving?: boolean };

/** 一行的出场 / 离场：动效类名与出场序号（`--i`）。 */
type Motion = { className: string; style?: CSSProperties };

/** 每个线程最近的一条未作答 input 通知，以及最近的 done / error 通知正文，作行内预览。 */
type Previews = Map<
	string,
	{ input?: AppNotification; done?: string; error?: string }
>;

function previewsOf(items: readonly AppNotification[]): Previews {
	const out: Previews = new Map();
	// 通知按时间新的在前：同一线程同一类只取第一条
	for (const n of items) {
		if (!n.threadId) continue;
		const slot = out.get(n.threadId) ?? {};
		if (n.kind === "input" && !inputAnswered(n) && !slot.input)
			slot.input = unclear(items, n) ? { ...n, quickAnswer: undefined } : n;
		if (n.kind === "done" && n.body && slot.done === undefined)
			slot.done = n.body;
		if (n.kind === "error" && n.body && slot.error === undefined)
			slot.error = n.body;
		out.set(n.threadId, slot);
	}
	return out;
}

/** 一条待答的提问：整行打开提问的对话，问题按排版显示，其中的链接单独能点。 */
function QuestionRow({
	entry,
	q,
	space,
}: {
	entry: WaitingEntry;
	q: NonNullable<WaitingEntry["question"]>;
	space: Space | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const thread = threads[q.threadId];
	const botId = q.spaceId || !thread ? PRIMARY_BOT_ID : threadBotId(thread);
	const bot = useBotName(botId, !q.spaceId);
	const home = waitingEntryHref(entry, threads);
	return (
		<li>
			{/* 链接铺满整行，问题里的链接浮在它上面 */}
			<div className="relative flex min-w-0 gap-2.5 px-4 py-3 transition-colors duration-150 hover:bg-hover">
				<span aria-hidden="true" className="shrink-0">
					{q.spaceId ? (
						<ProjectBadge
							name={space?.name ?? ""}
							icon={space?.icon}
							size={20}
						/>
					) : (
						<AssistantAvatar botId={botId} size={20} shape="circle" />
					)}
				</span>
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					<div
						id={`question-${q.id}`}
						className="line-clamp-3 text-sm [&_a]:relative [&_a]:z-10"
					>
						{/* 问题可能转述外部内容：图片只留成链接，不自动去取 */}
						<Markdown text={q.question.replace(/!(\[[^\]\n]*\]\()/g, "$1")} />
					</div>
					<Link
						to={home}
						aria-labelledby={`question-${q.id} question-from-${q.id}`}
						id={`question-from-${q.id}`}
						className="truncate text-faint text-xs after:absolute after:inset-0"
					>
						{q.spaceId ? (space?.name ?? t("space.questions.section")) : bot}
					</Link>
				</div>
			</div>
		</li>
	);
}

export function InboxPage(): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const threads = useIndex((s) => s.threads);
	const notifications = useNotifications((s) => s.items);
	const projects = useProjects();
	const spaces = useSpaces();
	const attention = useAttention();
	const queue = useWaitingQueue();
	const { bots, questions, resizes, asking } = useMemo(
		() => ({
			bots: queue.flatMap((e) => e.card ?? []),
			questions: queue.filter((e) => e.question),
			resizes: queue.filter((e) => e.resize),
			asking: new Set(queue.flatMap((e) => e.thread?.id ?? [])),
		}),
		[queue],
	);
	const questionList = useOwnerQuestionsQuery();
	const upcoming = attention.data?.upcoming;
	const diskLow = attention.data?.diskLow;
	const { ahead, events } = useMemo(() => {
		const list = upcoming ?? [];
		return {
			ahead: list.filter((u) => u.kind !== "trigger"),
			events: list.filter((u) => u.kind === "trigger"),
		};
	}, [upcoming]);
	const now = useNow();
	const [groupBy, setGroupBy] = useState<InboxGroupBy>(loadInboxGroupBy);
	const [filter, setFilter] = useState<InboxState | null>(null);
	// 归档走与线程页同一个入口：带 worktree 的线程先问是否一并移除工作树
	const { archive, dialog: archiveDialog } = useArchiveThread();
	const onArchive = (thread: Thread) =>
		void archive(thread).catch((e: unknown) =>
			showToast({ text: describeError(e, t), tone: "err" }),
		);
	const items = useMemo(
		// 别处刚答掉的，线程状态还没跟上也不再列
		() =>
			inboxItems(Object.values(threads), now).filter(
				(i) => i.state !== "you" || asking.has(i.thread.id),
			),
		[threads, now, asking],
	);
	// 进出：离开的条目再留一会儿播收起动画，新到的条目淡入（见 lib/list-presence.ts）；计数与筛选仍按真实条目
	const { live, arrived } = useListPresence(items, itemKey, byActivity);
	// 首次进入：摘要、分节、行按阅读顺序依次出场，只播一次
	const [intro, setIntro] = useState(true);
	useEffect(() => {
		const t = setTimeout(() => setIntro(false), INTRO_MS);
		return () => clearTimeout(t);
	}, []);
	const previews = useMemo(() => previewsOf(notifications), [notifications]);
	const counts = useMemo(() => {
		const c: Record<InboxState, number> = {
			you: queue.length,
			ready: 0,
			stopped: 0,
			running: 0,
		};
		for (const i of items) if (i.state !== "you") c[i.state]++;
		return c;
	}, [items, queue.length]);
	// 筛选的那一类清空了（实时变化）就回到全部
	const only = filter && counts[filter] > 0 ? filter : null;
	const shown = only ? live.filter((i) => i.state === only) : live;
	const projectsById = useMemo(() => {
		const map = new Map<string, Project>();
		for (const p of projects.data?.projects ?? []) map.set(p.id, p);
		return map;
	}, [projects.data?.projects]);
	const projectOf = (id: string | null | undefined): Project | undefined =>
		id ? projectsById.get(id) : undefined;
	const pick = (v: InboxGroupBy) => {
		setGroupBy(v);
		saveInboxGroupBy(v);
	};
	// 出场序号：摘要是 0，之后分节标题与行按渲染顺序递增
	let order = 1;
	const enter = (): { className: string; style?: CSSProperties } =>
		intro
			? {
					className: "inbox-intro",
					style: { "--i": order++ } as CSSProperties,
				}
			: { className: "" };
	const row = (item: LiveItem, card = false) => {
		const p = previewOf(item, previews, t);
		const key = itemKey(item);
		const motion = item.leaving
			? { className: "inbox-leave" }
			: intro
				? enter()
				: { className: arrived.has(key) ? "inbox-arrive" : "" };
		return (
			<InboxRow
				key={key}
				item={item}
				motion={motion}
				card={card}
				project={projectOf(item.thread.projectId)}
				parent={
					item.thread.parentThreadId
						? threads[item.thread.parentThreadId]
						: undefined
				}
				preview={p.text}
				ask={p.ask}
				showState={groupBy === "project"}
				now={now}
				onArchive={onArchive}
			/>
		);
	};
	// 「Bot 等你的」：只在不筛选或筛「等你处理」时出现；按状态分组时紧跟「等你处理」，否则在最前
	const botSection = () => (
		<>
			{resizeSection()}
			{questionSection()}
			{botCardSection()}
		</>
	);
	// 服务器数据盘快满：空间恢复后自动消失
	const diskNotice = diskLow && (
		<Link
			to="/settings/server"
			data-inbox-disk=""
			className="flex min-w-0 items-start gap-2.5 rounded-lg bg-warn/10 px-3.5 py-3 text-warn-ink transition-colors duration-150 hover:bg-warn/15"
		>
			<Icon name="alert" size={15} aria-hidden className="mt-0.5 shrink-0" />
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="font-medium text-sm">{diskLowTitle(diskLow, t)}</span>
				<span className="text-xs">{t("attention.disk.body")}</span>
			</span>
			<Icon
				name="chevronRight"
				size={13}
				aria-hidden
				className="mt-1 shrink-0"
			/>
		</Link>
	);
	// agent 申请换 orb 配置：换前换后的规格与理由要看全再批，所以在线程的卡片里批准，这里列出并带过去
	const resizeSection = () =>
		resizes.length > 0 && (only === null || only === "you") ? (
			<InboxSection
				key="_resizes"
				id="resizes"
				motion={enter()}
				head={
					<>
						<Icon name="box" size={14} aria-hidden className="shrink-0" />
						{t("orbResize.inboxSection")}
					</>
				}
				count={resizes.length}
			>
				<ul className={PANEL}>
					{resizes.map(({ key, resize, threadId }) => (
						<li key={key}>
							<Link
								to={`/t/${threadId}`}
								className="flex min-w-0 flex-col gap-0.5 px-4 py-3 transition-colors duration-150 hover:bg-hover"
							>
								<span className="text-sm">
									{t("orbResize.inboxChange", {
										from: resize?.fromType,
										to: resize?.toType,
									})}
								</span>
								<span className="line-clamp-2 text-muted text-xs [overflow-wrap:anywhere]">
									{resize?.reason}
								</span>
								<span className="truncate text-faint text-xs">
									{parseTitleCard(threads[threadId]?.title ?? "").text ||
										t("thread.untitled")}
								</span>
							</Link>
						</li>
					))}
				</ul>
			</InboxSection>
		) : null;
	// 协调者与 Bot 挂出的提问：在它们的对话里作答，这里只列出并带过去
	const questionSection = () =>
		questions.length > 0 && (only === null || only === "you") ? (
			<InboxSection
				key="_questions"
				id="questions"
				motion={enter()}
				head={
					<>
						<Icon name="target" size={14} aria-hidden className="shrink-0" />
						{t("space.questions.section")}
					</>
				}
				count={questions.length}
			>
				<ul className={PANEL}>
					{questions.map(
						(e) =>
							e.question && (
								<QuestionRow
									key={e.key}
									entry={e}
									q={e.question}
									space={spaces.data?.spaces.find(
										(s) => s.id === e.question?.spaceId,
									)}
								/>
							),
					)}
				</ul>
			</InboxSection>
		) : null;
	const botCardSection = () =>
		bots.length > 0 && (only === null || only === "you") ? (
			<InboxSection
				key="_bots"
				id="bots"
				motion={enter()}
				head={
					<>
						<Icon name="robot" size={14} aria-hidden className="shrink-0" />
						{t("attention.botSection")}
					</>
				}
				count={bots.length}
			>
				<WaitingList items={bots} now={now} />
			</InboxSection>
		) : null;
	// 页面末尾：「接下来」（定时、研究话题，按时间）与「在等的事件」（GitHub 触发），两种时间语义分两节
	const upcomingSections = () => (
		<>
			{ahead.length > 0 && (
				<InboxSection
					id="upcoming"
					motion={enter()}
					head={
						<>
							<Icon name="clock" size={14} aria-hidden className="shrink-0" />
							{t("attention.upcoming")}
						</>
					}
					count={ahead.length}
				>
					<UpcomingList items={ahead} now={now} showBot className={PANEL} />
				</InboxSection>
			)}
			{events.length > 0 && (
				<InboxSection
					id="events"
					motion={enter()}
					head={
						<>
							<Icon name="github" size={14} aria-hidden className="shrink-0" />
							{t("attention.events")}
						</>
					}
					count={events.length}
				>
					<UpcomingList items={events} now={now} showBot className={PANEL} />
				</InboxSection>
			)}
		</>
	);
	const stateGroups = groupBy === "state" ? groupByState(shown) : [];
	const groupLabel = (o: InboxGroupBy) =>
		t(o === "state" ? "inbox.byState" : "inbox.byProject");
	const groupControl = (
		// biome-ignore lint/a11y/useSemanticElements: 分段按钮（aria-pressed），不是表单字段集
		<div
			role="group"
			aria-label={t("inbox.groupBy")}
			className="flex shrink-0 items-center gap-0.5 rounded-full bg-inset p-0.5"
		>
			{GROUP_OPTIONS.map((o) => (
				<button
					key={o}
					type="button"
					data-group-by={o}
					aria-pressed={groupBy === o}
					onClick={() => pick(o)}
					className={`${tabClass(groupBy === o)} h-6 ${groupBy === o ? "bg-panel shadow-xs" : ""}`}
				>
					{groupLabel(o)}
				</button>
			))}
		</div>
	);
	return (
		<Sheet
			inset={bp === "expanded"}
			className="relative flex h-full min-h-0 flex-col"
		>
			<PageHeader
				icon="tray"
				title={t("inbox.title")}
				actions={groupControl}
				nav={{
					id: "page:inbox",
					menu: [
						GROUP_OPTIONS.map((o) => ({
							key: o,
							label: groupLabel(o),
							checked: groupBy === o,
							onSelect: () => pick(o),
						})),
					],
				}}
			/>
			<div className={`min-h-0 flex-1 overflow-y-auto ${PAGE_PAD}`}>
				<PageTop>{groupControl}</PageTop>
				{(attention.error || questionList.error) && (
					<div className={`${PAGE_LIST} mb-6 flex flex-col gap-2`}>
						<LoadError query={attention} />
						<LoadError query={questionList} />
					</div>
				)}
				{diskNotice && <div className={`${PAGE_LIST} mb-6`}>{diskNotice}</div>}
				{live.length === 0 && queue.length === 0 ? (
					<>
						{/* 两份清单都读到了才能说「空」 */}
						{attention.data && questionList.data ? (
							<div
								data-testid="inbox-empty"
								className={
									(upcoming?.length ?? 0) > 0 ? "pt-[6vh]" : "pt-[12vh]"
								}
							>
								<EmptyState icon="tray" title={t("inbox.empty")}>
									{t("inbox.emptyHint")}
								</EmptyState>
							</div>
						) : (
							(attention.isPending || questionList.isPending) && (
								<div className={PAGE_LIST}>
									<Skeleton count={3} />
								</div>
							)
						)}
						{(upcoming?.length ?? 0) > 0 && (
							<div className={`${PAGE_LIST} mt-10 flex flex-col gap-6 pb-10`}>
								{upcomingSections()}
							</div>
						)}
					</>
				) : (
					<div className={`${PAGE_LIST} flex flex-col gap-6 pb-10`}>
						<InboxSummary
							counts={counts}
							only={only}
							onFilter={setFilter}
							motion={intro ? { className: "inbox-intro" } : { className: "" }}
							intro={intro}
							complete={!!attention.data && !!questionList.data}
						/>
						{groupBy === "state" ? (
							<>
								{!stateGroups.some((g) => g.state === "you") && botSection()}
								{stateGroups.map((g) => (
									<Fragment key={g.state}>
										<InboxSection
											id={g.state}
											motion={enter()}
											head={
												<>
													<ThreadStateIcon
														state={SECTION_GLYPH[g.state]}
														size={14}
													/>
													{/* 提问和 Bot 的卡另成几节，这一节只有线程 */}
													{t(
														g.state === "you"
															? "sidebar.waitingThreads"
															: `inbox.sections.${g.state}`,
													)}
												</>
											}
											count={g.items.length}
											action={
												g.state === "ready" && g.items.length > 1 ? (
													<button
														type="button"
														data-inbox-read-all=""
														className="shrink-0 rounded-md px-2 py-1 font-medium text-2xs text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
														onClick={() => {
															for (const i of g.items)
																if (!i.leaving)
																	void patchThread(i.thread.id, {
																		unread: false,
																	});
														}}
													>
														{t("inbox.markAllRead")}
													</button>
												) : undefined
											}
										>
											{g.state === "you" ? (
												<ul className="flex flex-col gap-2.5">
													{g.items.map((i) => row(i, true))}
												</ul>
											) : (
												<ul className={PANEL}>{g.items.map((i) => row(i))}</ul>
											)}
										</InboxSection>
										{g.state === "you" && botSection()}
									</Fragment>
								))}
							</>
						) : (
							<>
								{botSection()}
								{groupByProject(shown).map((g) => {
									const p = projectOf(g.projectId);
									const name = g.projectId
										? (p?.name ?? g.projectId)
										: t("sidebar.noProject");
									return (
										<InboxSection
											key={g.projectId ?? "_none"}
											id={g.projectId ?? "_none"}
											motion={enter()}
											head={
												<>
													{g.projectId ? (
														<ProjectBadge
															name={name}
															icon={p?.icon}
															size={16}
														/>
													) : (
														<Icon
															name="folder"
															size={14}
															aria-hidden
															className="shrink-0 text-faint"
														/>
													)}
													<span className="min-w-0 truncate">{name}</span>
												</>
											}
											count={g.items.length}
										>
											<ul className={PANEL}>{g.items.map((i) => row(i))}</ul>
										</InboxSection>
									);
								})}
							</>
						)}
						{upcomingSections()}
					</div>
				)}
			</div>
			{archiveDialog}
		</Sheet>
	);
}

/**
 * 行内预览：每种状态各取它最能说明「要你做什么」的一句。等你处理另给出可一触作答的 input 通知（`ask`）：
 * 取该线程最新一条未解决的 input 通知。解决状态靠 WS `notifications.resolved` 与本页作答结果维护（见 notificationsStore.onResolved），
 * 不拿线程的 stateChangedAt 比：agent 断线重放同一请求时状态时间会变，而通知按请求去重、发出时间不变。
 */
function previewOf(
	item: InboxItem,
	previews: Previews,
	t: TFunction,
): { text?: string; ask?: AppNotification } {
	const { thread } = item;
	const n = previews.get(thread.id);
	switch (item.state) {
		case "you":
			return {
				text:
					approvalLine(n?.input?.quickAnswer?.question, n?.input?.body, t) ??
					(n?.input?.body || undefined),
				ask:
					n?.input?.quickAnswer && !isDesktopAsk(n.input) ? n.input : undefined,
			};
		case "ready":
			return { text: n?.done };
		case "stopped":
			return { text: thread.error?.reason || n?.error };
		case "running":
			return {
				text: thread.state === "working" ? thread.activity : undefined,
			};
	}
}

/**
 * 摘要：几件在等你（与侧栏、首页同一个数）+ 状态筛选胶囊，出错与做完没看的各数各的，「全部」不写数。
 * 再点一次已选的胶囊或点「全部」取消筛选。
 */
function InboxSummary({
	counts,
	only,
	onFilter,
	motion,
	intro,
	complete,
}: {
	counts: Record<InboxState, number>;
	only: InboxState | null;
	onFilter: (s: InboxState | null) => void;
	motion: Motion;
	/** 首次进入：数字不弹（之后换值时轻弹一下，交代「少了一项」） */
	intro: boolean;
	/** 等你处理的几份清单都读到了；没有时不说「都处理完了」 */
	complete: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const pending = counts.you;
	const chip = (on: boolean) =>
		`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-full border px-2.5 font-medium text-xs transition-colors duration-150 ${on ? "border-transparent bg-ink text-ink-fg" : "border-border bg-panel text-muted hover:bg-hover hover:text-fg"}`;
	const chipCount = (on: boolean) =>
		`tabular-nums ${on ? "opacity-70" : "text-faint"}`;
	return (
		<div
			data-inbox-summary=""
			className={`flex flex-col gap-3 px-1 ${motion.className}`}
			style={motion.style}
		>
			{pending > 0 ? (
				<p className="flex items-baseline gap-2.5">
					<span
						key={pending}
						className={`font-semibold text-[2.5rem] text-accent-ink leading-none tracking-tight tabular-nums ${intro ? "" : "inbox-pop"}`}
					>
						{pending}
					</span>
					<span className="font-medium text-base text-muted">
						{t("inbox.pending", { count: pending })}
					</span>
				</p>
			) : (
				complete && (
					<p className="font-semibold text-2xl tracking-tight">
						{t("inbox.allClear")}
					</p>
				)
			)}
			{/* biome-ignore lint/a11y/useSemanticElements: 筛选胶囊（aria-pressed），不是表单字段集 */}
			<div
				role="group"
				aria-label={t("inbox.filter")}
				className="flex flex-wrap items-center gap-1.5"
			>
				<button
					type="button"
					aria-pressed={only === null}
					onClick={() => onFilter(null)}
					className={chip(only === null)}
				>
					{t("inbox.all")}
				</button>
				{INBOX_ORDER.filter((s) => counts[s] > 0).map((s) => (
					<button
						key={s}
						type="button"
						data-inbox-filter={s}
						aria-pressed={only === s}
						onClick={() => onFilter(only === s ? null : s)}
						className={chip(only === s)}
					>
						<ThreadStateIcon state={SECTION_GLYPH[s]} size={12} />
						{t(`inbox.sections.${s}`)}
						<span className={chipCount(only === s)}>{counts[s]}</span>
					</button>
				))}
			</div>
		</div>
	);
}

function InboxSection({
	id,
	head,
	count,
	action,
	motion,
	children,
}: {
	id: string;
	head: ReactNode;
	count: number;
	action?: ReactNode;
	motion: Motion;
	children: ReactNode;
}): ReactNode {
	return (
		<section data-inbox-section={id} className="flex flex-col gap-2.5">
			<div
				className={`flex h-7 items-center gap-2 px-1 ${motion.className}`}
				style={motion.style}
			>
				<h2 className="flex min-w-0 flex-1 items-center gap-2 font-semibold text-muted text-xs">
					{head}
					<CountPill n={count} />
				</h2>
				{action}
			</div>
			{children}
		</section>
	);
}

/** 预览文字里的 `行内代码` 渲染成等宽小块；其余原样。 */
function withCode(text: string): ReactNode {
	const parts = text.split(/(`[^`\n]+`)/);
	return parts.map((p, i) =>
		p.length > 2 && p.startsWith("`") && p.endsWith("`") ? (
			<code
				// biome-ignore lint/suspicious/noArrayIndexKey: 切分结果顺序固定
				key={i}
				className="rounded-xs bg-inset px-1 py-px font-mono text-[0.92em]"
			>
				{p.slice(1, -1)}
			</code>
		) : (
			p
		),
	);
}

function InboxRow({
	item,
	motion,
	card,
	project,
	parent,
	preview,
	ask,
	showState,
	now,
	onArchive,
}: {
	item: LiveItem;
	/** 出场 / 离场动效：首次进入依次出场、新出现淡入、离开收起 */
	motion: Motion;
	/** 「等你处理」的独立卡片（按状态分组时）；否则是面板列表里的一行 */
	card: boolean;
	project: Project | undefined;
	/** 父线程（fork / 协调者派生）；协调对话不显示来源 */
	parent: Thread | undefined;
	preview: string | undefined;
	/** 可一触作答的 input 通知：问题与选项在行内（链接外）作答 */
	ask: AppNotification | undefined;
	/** 按项目分组时第二行写收件箱分节名（项目已是组标题） */
	showState: boolean;
	now: number;
	onArchive: (thread: Thread) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const ctxRef = useContextTarget<HTMLAnchorElement>({
		items: () =>
			threadRowGroups(item.thread, {
				to: workThreadPath(item.thread),
				navigate,
				t,
			}),
	});
	const { thread, state } = item;
	const tcard = parseTitleCard(thread.title);
	const title = tcard.text || t("thread.untitled");
	const from =
		parent && !isCoordinatorThread(parent)
			? parseTitleCard(parent.title).text || t("thread.untitled")
			: undefined;
	// 已完成未读与出错的行可以就地清掉；等你处理要进线程作答，运行中不该打断
	const triage = state === "ready" || state === "stopped";
	// 等你处理在两种分组下都带强调底色与「去回复」：它是这页的主动作
	const reply = state === "you";
	return (
		// 动效类在外层 li（离开时它是单行 grid，0fr 收起高度）；卡片外观在里层
		<li
			className={motion.className}
			style={motion.style}
			inert={item.leaving}
			aria-hidden={item.leaving}
		>
			<div
				className={`group/row relative ${card ? "rounded-lg border border-accent/35 bg-accent-soft/55 shadow-xs transition-[border-color,box-shadow] duration-150 hover:border-accent/60 hover:shadow-sm" : ""}`}
			>
				<Link
					ref={ctxRef}
					data-ctx-touch=""
					to={`/t/${thread.id}`}
					data-inbox-row={thread.id}
					data-inbox-state={state}
					className={`flex items-start gap-3 transition-colors duration-150 ${card ? "rounded-lg px-3.5 py-3" : reply ? "bg-accent-soft/45 px-3.5 py-2.5 hover:bg-accent-soft/75" : "px-3.5 py-2.5 hover:bg-hover"}`}
				>
					<span className="mt-[3px] inline-flex">
						<ThreadStateIcon
							state={thread.state}
							size={14}
							error={thread.error}
						/>
					</span>
					<span className="flex min-w-0 flex-1 flex-col gap-1">
						<span className="flex min-w-0 items-center gap-2">
							{tcard.icon && <TitleGlyph icon={tcard.icon} />}
							<span
								className={`min-w-0 flex-1 truncate text-sm ${thread.unread ? "font-semibold text-fg" : "font-medium text-fg"}`}
							>
								{title}
							</span>
							<span
								className={`shrink-0 text-2xs text-faint tabular-nums ${triage ? "[@media(hover:hover)]:group-focus-within/row:invisible [@media(hover:hover)]:group-hover/row:invisible" : ""}`}
							>
								{formatRelative(activityOf(thread), now)}
							</span>
							{thread.unread && (
								<span
									role="img"
									className="h-[7px] w-[7px] shrink-0 rounded-full bg-accent ring-[3px] ring-accent/20"
									aria-label={t("sidebar.unread")}
								/>
							)}
						</span>
						<span className="flex min-w-0 items-center gap-1.5 text-faint text-xs">
							{showState ? (
								<span className="shrink-0">{t(`inbox.sections.${state}`)}</span>
							) : project ? (
								<>
									<ProjectBadge
										name={project.name}
										icon={project.icon}
										size={14}
									/>
									<span className="min-w-0 max-w-[50%] shrink-0 truncate">
										{project.name}
									</span>
								</>
							) : (
								<span className="shrink-0">{t("sidebar.noProject")}</span>
							)}
							{from && (
								<>
									<span aria-hidden>·</span>
									<Icon
										name="fork"
										size={11}
										aria-hidden
										className="shrink-0"
									/>
									<span className="min-w-0 truncate">
										{t("inbox.forkOf", { title: from })}
									</span>
								</>
							)}
							{thread.originBotId && <OriginBot botId={thread.originBotId} />}
							{reply && (
								<span className="ml-auto flex shrink-0 items-center gap-0.5 pl-2 font-medium text-accent-ink">
									{t("inbox.reply")}
									<Icon
										name="chevronRight"
										size={12}
										aria-hidden
										className="transition-transform duration-150 group-hover/row:translate-x-0.5"
									/>
								</span>
							)}
						</span>
						{/* 回合被 agent 崩溃打断：stderr 尾可能为空，也要标出「上一轮异常结束」 */}
						{(preview ||
							(state === "stopped" &&
								thread.error?.kind === "agent_crashed")) &&
							!ask && (
								<Preview
									state={state}
									text={preview ?? ""}
									failure={thread.error}
								/>
							)}
					</span>
				</Link>
				{ask?.quickAnswer && (
					// 换成同一线程的另一条提问时重新挂载：按钮的忙碌 / 错误状态属于那一条；同一线程若还有更早的未决提问，行内换成它
					<QuickAnswer
						key={ask.id}
						id={ask.id}
						threadId={thread.id}
						quick={ask.quickAnswer}
						href={`/t/${thread.id}`}
						className={`pr-3.5 pb-3 pl-10 ${card ? "" : "bg-accent-soft/45"}`}
					/>
				)}
				{triage && (
					<span className="absolute top-2 right-2.5 hidden items-center gap-0.5 rounded-md border border-border bg-panel p-0.5 opacity-0 shadow-xs transition-opacity duration-150 group-focus-within/row:opacity-100 group-hover/row:opacity-100 [@media(hover:hover)]:flex">
						{thread.unread && (
							<IconButton
								icon="check"
								box="xs"
								label={t("inbox.markRead")}
								onClick={() => void patchThread(thread.id, { unread: false })}
							/>
						)}
						<IconButton
							icon="archive"
							box="xs"
							label={t("thread.archive")}
							onClick={() => onArchive(thread)}
						/>
					</span>
				)}
			</div>
		</li>
	);
}

/** 行说明里派出这个线程的 Bot（M48）：小头像 + 名字。 */
function OriginBot({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const name = useBotName(botId);
	return (
		<span
			data-inbox-bot={botId}
			title={t("attention.botBadge", { name })}
			className="flex min-w-0 shrink items-center gap-1"
		>
			<span aria-hidden>·</span>
			<AssistantAvatar botId={botId} size={14} shape="circle" />
			<span className="min-w-0 truncate">{name}</span>
		</span>
	);
}

/**
 * 行内预览块：等你处理是问题原文（引用块），其余是一两行说明。出错时后端认得出原因（`error.cause`）就先写一句人话
 * （带抽出的镜像名 / 退出码 / 目录），原文降为一行等宽小字（悬停看全文）；认不出时原文照旧放在错误色块里。
 */
function Preview({
	state,
	text,
	failure,
}: {
	state: InboxState;
	text: string;
	failure?: Thread["error"];
}): ReactNode {
	const { t } = useTranslation();
	if (state === "you")
		return (
			<span
				data-inbox-preview=""
				className="mt-1 flex items-start gap-2 rounded-md bg-panel px-3 py-2 text-fg text-sm"
			>
				<Icon
					name="question"
					size={13}
					aria-hidden
					className="mt-[3px] shrink-0 text-accent-ink"
				/>
				{/* 提问原文（审批可能含命令）：纯文本，不解析反引号 */}
				<span className="line-clamp-3 min-w-0 whitespace-pre-wrap break-words">
					{text}
				</span>
			</span>
		);
	if (state === "stopped" && failure?.kind === "agent_crashed") {
		// detail 是退出码字符串（-1 = 未知）；text 是 stderr 尾或最近的出错通知
		const code =
			failure.detail && failure.detail !== "-1" ? failure.detail : "";
		return (
			<span
				data-inbox-preview=""
				data-inbox-crash=""
				className="mt-1 flex min-w-0 flex-col gap-1 rounded-md bg-err/8 px-2.5 py-1.5"
			>
				<span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-err text-sm">
					<Icon name="alert" size={13} aria-hidden className="shrink-0" />
					<span className="font-medium">{t("threadState.agentCrashed")}</span>
					{code && (
						<code className="min-w-0 truncate rounded-xs bg-err/10 px-1.5 font-mono text-xs">
							{t("inbox.exitCode", { code })}
						</code>
					)}
				</span>
				{text && (
					<span
						title={text}
						className="min-w-0 truncate font-mono text-[11px] text-err/70 leading-4"
					>
						{text}
					</span>
				)}
			</span>
		);
	}
	if (state === "stopped" && failure?.cause && failure.cause !== "unknown")
		return (
			<span
				data-inbox-preview=""
				data-inbox-cause={failure.cause}
				className="mt-1 flex min-w-0 flex-col gap-1 rounded-md bg-err/8 px-2.5 py-1.5"
			>
				<span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-err text-sm">
					<Icon name="alert" size={13} aria-hidden className="shrink-0" />
					<span className="font-medium">
						{t(`inbox.cause.${failure.cause}`)}
					</span>
					{failure.detail && (
						<code className="min-w-0 truncate rounded-xs bg-err/10 px-1.5 font-mono text-xs">
							{failure.cause === "provider_command"
								? t("inbox.exitCode", { code: failure.detail })
								: failure.detail}
						</code>
					)}
				</span>
				<span
					title={text}
					className="min-w-0 truncate font-mono text-[11px] text-err/70 leading-4"
				>
					{text}
				</span>
			</span>
		);
	if (state === "stopped") {
		// 没有环境故障时是回合自己出错（多半是模型请求失败），同对话里的报错一个说法
		const plain = failure ? undefined : plainError(t, text);
		return (
			<span
				data-inbox-preview=""
				title={plain?.detail}
				className={`mt-1 line-clamp-2 break-words rounded-md bg-err/8 px-2 py-1 text-err text-xs leading-5 ${plain?.detail ? "" : "font-mono"}`}
			>
				{plain?.text ?? text}
			</span>
		);
	}
	return (
		<span
			data-inbox-preview=""
			{...(state === "running" ? { "data-inbox-activity": "" } : {})}
			className={`min-w-0 break-words text-xs leading-5 ${state === "running" ? "truncate text-faint" : "line-clamp-2 text-muted"}`}
		>
			{withCode(text)}
		</span>
	);
}
