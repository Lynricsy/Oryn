import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import {
	type CSSProperties,
	type ReactNode,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useAttention } from "../api/attention-queries";
import type { Project, Thread, ThreadState } from "../api/client";
import { useOwnerQuestionsQuery } from "../api/owner-question-queries";
import { useProjects } from "../api/queries";
import {
	type ThreadResult,
	useRealtimeThreadResultsSync,
	useThreadResults,
} from "../api/thread-result-queries";
import { useBotName } from "../components/assistant/bot-name";
import { AskList, useAskItems } from "../components/attention/AskList";
import {
	DONE_PANEL,
	DoneGroups,
	type DoneItem,
	DoneRow,
	live as liveItem,
	type MarkSeen,
	useMarkSeen,
	useRowActs,
} from "../components/attention/DoneList";
import { HeldElsewhere } from "../components/attention/Held";
import { StaleNote, useStaleSince } from "../components/attention/StaleNote";
import { UpcomingList } from "../components/attention/UpcomingList";
import { useBlocks } from "../components/attention/use-blocks";
import { useWaitingQueue } from "../components/attention/waiting-queue";
import { PageHeader, PageTop } from "../components/layout/PageHeader";
import { PAGE_LIST, PAGE_PAD } from "../components/layout/page-width";
import { CountPill, useNow } from "../components/layout/pane-parts";
import { useArchiveThread } from "../components/thread/ArchiveDialog";
import { threadPanel } from "../components/thread/thread-panel";
import { threadRowGroups } from "../components/thread/thread-row-menu";
import { ProjectBadge, Sheet, TitleGlyph } from "../components/ui/data";
import { AssistantAvatar } from "../components/ui/IdentityAvatar";
import { Icon } from "../components/ui/icons";
import {
	describeError,
	EmptyState,
	IconButton,
	ThreadStateIcon,
} from "../components/ui/primitives";
import { LoadError, Skeleton } from "../components/ui/QueryState";
import { segmentClass } from "../components/ui/Segmented";
import { diskLowTitle } from "../lib/attention";
import { workThreadPath } from "../lib/bots";
import { useContextTarget } from "../lib/context-menu/registry";
import { heldWhy, keepOrder, needsLook, sameRound } from "../lib/done-work";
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
	loadInboxGroupBy,
	saveInboxGroupBy,
} from "../lib/inbox";
import { useListPresence } from "../lib/list-presence";
import { plainError } from "../lib/model-error";
import { nowText, shownState } from "../lib/review";
import { revealChip } from "../lib/tab-strip";
import { isCoordinatorThread } from "../lib/thread-kind";
import { parseTitleCard } from "../lib/title";
import { useBreakpoint } from "../lib/viewport";
import { patchThread } from "../state/actions";
import { type AppNotification, useNotifications } from "../state/notifications";
import { indexStore, useIndex } from "../state/stores";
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
/** 进来时最多等通知清单这么久。 */
const NOTES_MS = 1500;

/** 正点开看着的一条；`letGo` = 主人自己让它走的，不再留住。 */
interface Opened {
	/** 点开那一刻的线程 */
	at: Thread;
	letGo?: boolean;
}

/**
 * 点开着的那条留在原处：期间又开始跑、在别处看过了、出错或归档，都等主人收起再走，正读的和写了一半的话不会不见。
 * 排在点开时的位置；同一条线程别的分节里先不再列一次。
 */
function keepOpened(
	items: readonly InboxItem[],
	opened: Opened | null,
	threads: Readonly<Record<string, Thread>>,
): DoneItem[] {
	if (!opened) return [...items];
	const { at } = opened;
	const lastMessageAt = activityOf(at);
	const mine = items.find((i) => i.thread.id === at.id);
	const now = threads[at.id];
	const kept: DoneItem | undefined =
		mine?.state === "ready"
			? { ...mine, thread: { ...mine.thread, lastMessageAt } }
			: now && !opened.letGo
				? { thread: at, state: "ready", held: heldWhy(now) }
				: undefined;
	if (!kept) return [...items];
	return [...items.filter((i) => i !== mine), kept].sort(byActivity);
}

/** 项目块：状态先后不变；做完的里面要留意的在前，和按状态分的块一个规矩。 */
function projectBlock<T extends InboxItem>(g: {
	projectId: string | null;
	items: T[];
}): { key: string; projectId: string | null; items: T[] } {
	const rank = (i: T) =>
		INBOX_ORDER.indexOf(i.state) * 2 +
		(i.state === "ready" && !needsLook(i.thread) ? 1 : 0);
	return {
		key: g.projectId ?? "_none",
		projectId: g.projectId,
		items: [...g.items].sort((a, b) => rank(a) - rank(b)),
	};
}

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

/** 每个线程最近的 done / error 通知正文，作行内预览；`doneAt` 是那条完成通知的时间。 */
type Previews = Map<string, { done?: string; doneAt?: number; error?: string }>;

function previewsOf(items: readonly AppNotification[]): Previews {
	const out: Previews = new Map();
	// 通知按时间新的在前：同一线程同一类只取第一条
	for (const n of items) {
		if (!n.threadId || (n.kind !== "done" && n.kind !== "error")) continue;
		const slot = out.get(n.threadId) ?? {};
		if (n.body && slot[n.kind] === undefined) {
			slot[n.kind] = n.body;
			if (n.kind === "done") slot.doneAt = n.createdAt;
		}
		out.set(n.threadId, slot);
	}
	return out;
}

export function InboxPage(): ReactNode {
	const { t } = useTranslation();
	const bp = useBreakpoint();
	const threads = useIndex((s) => s.threads);
	const notifications = useNotifications((s) => s.items);
	const notesLoaded = useNotifications((s) => s.loaded);
	const projects = useProjects();
	const attention = useAttention();
	const queue = useWaitingQueue();
	const asks = useAskItems(queue);
	// 没送出去的，别的设备上答的、刷新前答的：不知道问的什么，单独列
	const unsent = asks.unsent.filter((h) => !h.mine);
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
	const staleSince = useStaleSince();
	// 断线时已经写了内容是几分钟前的，旧内容还在的就不再各报一遍「没能刷新」
	const failed = [
		{ id: "attention", query: attention },
		{ id: "questions", query: questionList },
	].filter(
		({ query }) =>
			query.error && (staleSince === undefined || query.data === undefined),
	);
	const [groupBy, setGroupBy] = useState<InboxGroupBy>(loadInboxGroupBy);
	const [filter, setFilter] = useState<InboxState | null>(null);
	// 归档走与线程页同一个入口：带 worktree 的线程先问是否一并移除工作树
	const { archive, dialog: archiveDialog } = useArchiveThread();
	const onArchive = (thread: Thread) => {
		letGo(thread.id, true);
		void archive(thread).catch((e: unknown) => {
			letGo(thread.id, false);
			showToast({ text: describeError(e, t), tone: "err" });
		});
	};
	const { results, supported, pending: resultsPending } = useThreadResults();
	// 显示过的结论：同一轮里暂时取不到时接着显示
	const seenResults = useRef(new Map<string, ThreadResult>());
	// 做完的一次只点开一条。点开时记下当时的样子：开着的不因为别处的变动换位置或被收走
	const [opened, setOpened] = useState<Opened | null>(null);
	const items = useMemo(
		// 在等主人的只看 `queue`：那边写成卡，这里是其余的线程
		() =>
			keepOpened(
				inboxItems(Object.values(threads), now).filter(
					(i) => i.state !== "you",
				),
				supported ? opened : null,
				threads,
			),
		[threads, now, opened, supported],
	);
	// 主人自己点了看完、归档或发了话，这条离开之后才算关上
	useEffect(() => {
		if (
			opened?.letGo &&
			!items.some((i) => i.thread.id === opened.at.id && i.state === "ready")
		)
			setOpened(null);
	}, [items, opened]);
	// 进出：离开的条目再留一会儿播收起动画，新到的条目淡入（见 lib/list-presence.ts）；计数与筛选仍按真实条目
	const { live, arrived } = useListPresence(items, itemKey, byActivity);
	// 首次进入：摘要、分节、行按阅读顺序依次出场，只播一次
	const [intro, setIntro] = useState(true);
	useEffect(() => {
		const t = setTimeout(() => setIntro(false), INTRO_MS);
		return () => clearTimeout(t);
	}, []);
	const previews = useMemo(() => previewsOf(notifications), [notifications]);
	useRealtimeThreadResultsSync();
	const letGo = (id: string, on: boolean) =>
		setOpened((o) => (o?.at.id === id ? { ...o, letGo: on } : o));
	const markSeen = useMarkSeen();
	const onSeen: MarkSeen = async (list) => {
		for (const x of list) letGo(x.id, true);
		await markSeen(list);
		// 没标上的还开着，照旧留住
		for (const x of list)
			if (indexStore.getState().threads[x.id]?.unread) letGo(x.id, false);
	};
	const acts = useRowActs({
		open: (thread, on) => setOpened(on ? { at: thread } : null),
		seen: onSeen,
		sending: (thread, on) => letGo(thread.id, on),
		archive: onArchive,
	});
	const counts = useMemo(() => {
		const c: Record<InboxState, number> = {
			you: queue.length,
			ready: 0,
			stopped: 0,
			running: 0,
		};
		for (const i of items) if (!i.held) c[i.state]++;
		return c;
	}, [items, queue.length]);
	// 筛选的那一类清空了（实时变化）就回到全部
	const only =
		filter &&
		(counts[filter] > 0 || items.some((i) => i.held && filter === "ready"))
			? filter
			: null;
	const shown = only ? live.filter((i) => i.state === only) : live;
	const { blocks, brief } = useBlocks(
		(seen) => keepOrder(groupByProject(shown).map(projectBlock), seen),
		(g) => g.items.filter((i) => i.state === "ready" && supported),
	);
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
	// 做完的都在同一个项目里时，行里不重复写它
	const manyProjects =
		new Set(
			items.flatMap((i) =>
				i.state === "ready" && i.thread.projectId ? [i.thread.projectId] : [],
			),
		).size > 1;
	// 结论比线程晚到：先画就会一条条长高、把下面顶走。等它到了一起出来，下面的分节也先不画
	// 没有结论的要拿通知的正文顶上，也等它一会儿；它读失败时不会有结果，所以不一直等
	const [patient, setPatient] = useState(true);
	useEffect(() => {
		const t = setTimeout(() => setPatient(false), NOTES_MS);
		return () => clearTimeout(t);
	}, []);
	const waiting =
		counts.ready > 0 &&
		(resultsPending ||
			(patient &&
				!notesLoaded &&
				supported &&
				items.some((i) => i.state === "ready" && !results.has(i.thread.id))));
	// 出场序号：摘要是 0，之后分节标题与行按渲染顺序递增
	let order = 1;
	const enter = (): { className: string; style?: CSSProperties } =>
		intro
			? {
					className: "inbox-intro",
					style: { "--i": order++ } as CSSProperties,
				}
			: { className: "" };
	const resultOf = (thread: Thread): ThreadResult | undefined => {
		const r = results.get(thread.id);
		if (r) {
			seenResults.current.set(thread.id, r);
			return r;
		}
		const last = seenResults.current.get(thread.id);
		return last && sameRound(last, thread) ? last : undefined;
	};
	const row = (item: LiveItem, brief = false, when?: string) => {
		const key = itemKey(item);
		const motion = item.leaving
			? { className: "inbox-leave" }
			: intro
				? enter()
				: { className: arrived.has(key) ? "inbox-arrive" : "" };
		if (item.state === "ready" && supported)
			return (
				<DoneRow
					key={key}
					item={item}
					brief={brief}
					when={when}
					motion={motion}
					result={resultOf(item.thread)}
					preview={previewOf(item, previews, t)}
					project={manyProjects ? projectOf(item.thread.projectId) : undefined}
					showFrom={groupBy === "project"}
					now={now}
					open={opened?.at.id === item.thread.id}
					acts={acts}
				/>
			);
		return (
			<InboxRow
				key={key}
				item={item}
				motion={motion}
				project={projectOf(item.thread.projectId)}
				parent={
					item.thread.parentThreadId
						? threads[item.thread.parentThreadId]
						: undefined
				}
				preview={previewOf(item, previews, t)}
				showState={groupBy === "project"}
				now={now}
				onArchive={onArchive}
			/>
		);
	};
	// 等主人的：工作线程、Bot、协调者和换配置的申请写成同一种卡，按等了多久排，两种分组下都在最前
	const askSection = () =>
		asks.items.length + unsent.length > 0 &&
		(only === null || only === "you") ? (
			<section data-inbox-section="you" aria-label={t("inbox.sections.you")}>
				{unsent.map((h) => (
					<div key={h.answer.id} className="pb-2.5">
						<HeldElsewhere held={h} />
					</div>
				))}
				<AskList
					list={asks}
					now={now}
					where="page"
					{...(intro ? { enter } : {})}
				/>
			</section>
		) : null;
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
	const stateGroups =
		groupBy === "state"
			? groupByState(shown).filter(
					(g) => !waiting || g.state === "you" || g.state === "stopped",
				)
			: [];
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
					className={segmentClass(groupBy === o)}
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
			<div
				data-inbox-scroll=""
				className={`min-h-0 flex-1 overflow-y-auto ${PAGE_PAD}`}
				// 就地写字时键盘盖住下半截：内容和停在底边的「撤回」都让出来
				style={{ paddingBottom: "max(var(--safe-bottom), var(--kb-inset))" }}
			>
				<PageTop>{groupControl}</PageTop>
				{failed.length > 0 && (
					<div className={`${PAGE_LIST} mb-6 flex flex-col gap-2`}>
						{failed.map(({ id, query }) => (
							<LoadError key={id} query={query} />
						))}
					</div>
				)}
				{diskNotice && <div className={`${PAGE_LIST} mb-6`}>{diskNotice}</div>}
				{live.length === 0 && asks.items.length + unsent.length === 0 ? (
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
									{staleSince === undefined ? (
										t("inbox.emptyHint")
									) : (
										<StaleNote since={staleSince} />
									)}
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
							stale={
								staleSince !== undefined && (
									<StaleNote
										since={staleSince}
										className="ml-auto self-center"
									/>
								)
							}
							complete={!!attention.data && !!questionList.data}
						/>
						{askSection()}
						{groupBy === "state"
							? stateGroups.map((g) => (
									<InboxSection
										key={g.state}
										id={g.state}
										motion={enter()}
										head={
											<>
												<ThreadStateIcon
													state={SECTION_GLYPH[g.state]}
													size={14}
												/>
												{t(`inbox.sections.${g.state}`)}
											</>
										}
										count={g.items.filter(liveItem).length}
										action={
											g.state === "ready" && g.items.length > 1 ? (
												<button
													type="button"
													data-inbox-read-all=""
													className="shrink-0 rounded-md px-2 py-1 font-medium text-2xs text-faint transition-colors duration-150 hover:bg-hover hover:text-fg"
													onClick={() =>
														void onSeen(
															g.items.filter(liveItem).map((i) => i.thread),
														)
													}
												>
													{t("inbox.markAllRead")}
												</button>
											) : undefined
										}
									>
										{g.state === "ready" && supported ? (
											<DoneGroups
												items={g.items}
												row={row}
												onSeen={onSeen}
												open={opened?.at.id ?? null}
												now={now}
											/>
										) : (
											<ul className={PANEL}>{g.items.map((i) => row(i))}</ul>
										)}
									</InboxSection>
								))
							: (waiting ? [] : blocks).map((g) => {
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
											count={g.items.filter(liveItem).length}
										>
											<ul className={DONE_PANEL}>
												{g.items.map((i) => row(i, brief.has(i.thread.id)))}
											</ul>
										</InboxSection>
									);
								})}
						{waiting ? (
							<Skeleton variant="rows" count={6} />
						) : (
							upcomingSections()
						)}
					</div>
				)}
			</div>
			{archiveDialog}
		</Sheet>
	);
}

/** 行内预览：做完的写最后一句，出错的写原因，在跑的写正在做什么。 */
function previewOf(
	item: InboxItem,
	previews: Previews,
	t: TFunction,
): string | undefined {
	const { thread } = item;
	const n = previews.get(thread.id);
	// 比最后一次交代还早的是上一轮的话：停下或没吭声就结束的不拿它顶上
	if (item.state === "ready")
		return (n?.doneAt ?? 0) >= (thread.lastPromptAt ?? 0) ? n?.done : undefined;
	if (item.state === "stopped") return thread.error?.reason || n?.error;
	if (thread.state === "idle" && thread.review)
		return thread.review.activity || nowText(t, thread.review);
	return thread.state === "working" ? thread.activity : undefined;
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
	stale,
	complete,
}: {
	counts: Record<InboxState, number>;
	only: InboxState | null;
	onFilter: (s: InboxState | null) => void;
	motion: Motion;
	/** 首次进入：数字不弹（之后换值时轻弹一下，交代「少了一项」） */
	intro: boolean;
	/** 断线时写内容停在几分钟前；和数字同一行，出现、消失都不挪下面的卡 */
	stale: ReactNode;
	/** 等你处理的几份清单都读到了；没有时不说「都处理完了」 */
	complete: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const pending = counts.you;
	const chip = (on: boolean) =>
		`inline-flex h-7 shrink-0 items-center gap-1 rounded-full border px-2 font-medium text-xs transition-colors duration-150 sm:gap-1.5 sm:px-2.5 ${on ? "border-transparent bg-ink text-ink-fg" : "border-border bg-panel text-muted hover:bg-hover hover:text-fg"}`;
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
					<span className="shrink-0 font-medium text-base text-muted">
						{t("inbox.pending", { count: pending })}
					</span>
					{stale}
				</p>
			) : (
				complete && (
					<p className="flex items-baseline gap-2.5 font-semibold text-2xl tracking-tight">
						{t("inbox.allClear")}
						{stale}
					</p>
				)
			)}
			{/* biome-ignore lint/a11y/useSemanticElements: 筛选胶囊（aria-pressed），不是表单字段集 */}
			<div
				role="group"
				data-inbox-filters=""
				aria-label={t("inbox.filter")}
				// 手机上一行横滑，两端渐隐盖在留白上；宽屏够放就不滑
				className="relative -mx-4 -my-1 flex scroll-smooth items-center gap-1 overflow-x-auto px-4 py-1 [mask-image:linear-gradient(to_right,transparent,black_1rem,black_calc(100%-1rem),transparent)] [scrollbar-width:none] sm:mx-0 sm:flex-wrap sm:gap-1.5 sm:px-0 sm:[mask-image:none]"
			>
				<button
					type="button"
					aria-pressed={only === null}
					onClick={(e) => {
						onFilter(null);
						const strip = e.currentTarget.parentElement;
						if (strip) revealChip(strip, e.currentTarget);
					}}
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
						onClick={(e) => {
							onFilter(only === s ? null : s);
							// 手机上把选中的整个露出来；只滚这一排，不带动页面
							const strip = e.currentTarget.parentElement;
							if (strip) revealChip(strip, e.currentTarget);
						}}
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
	project,
	parent,
	preview,
	showState,
	now,
	onArchive,
}: {
	item: LiveItem;
	/** 出场 / 离场动效：首次进入依次出场、新出现淡入、离开收起 */
	motion: Motion;
	project: Project | undefined;
	/** 父线程（fork / 协调者派生）；协调对话不显示来源 */
	parent: Thread | undefined;
	preview: string | undefined;
	/** 按项目分组时第二行写收件箱分节名（项目已是组标题） */
	showState: boolean;
	now: number;
	onArchive: (thread: Thread) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const queryClient = useQueryClient();
	const ctxRef = useContextTarget<HTMLAnchorElement>({
		items: () =>
			threadRowGroups(item.thread, {
				to: workThreadPath(item.thread),
				navigate,
				queryClient,
				t,
			}),
		panel: () => threadPanel(item.thread, t),
	});
	const { thread, state } = item;
	const tcard = parseTitleCard(thread.title);
	const title = tcard.text || t("thread.untitled");
	const from =
		parent && !isCoordinatorThread(parent)
			? parseTitleCard(parent.title).text || t("thread.untitled")
			: undefined;
	// 出错的行可以就地清掉（旧控制面上做完的也是这一行）；运行中不该打断
	const triage = state === "stopped" || state === "ready";
	return (
		// 动效类在外层 li（离开时它是单行 grid，0fr 收起高度）
		<li
			className={motion.className}
			style={motion.style}
			inert={item.leaving}
			aria-hidden={item.leaving}
		>
			<div className="group/row relative">
				<Link
					ref={ctxRef}
					data-ctx-touch=""
					to={`/t/${thread.id}`}
					data-inbox-row={thread.id}
					data-inbox-state={state}
					className="flex items-start gap-3 px-3.5 py-2.5 transition-colors duration-150 hover:bg-hover"
				>
					<span className="mt-[3px] inline-flex">
						<ThreadStateIcon
							state={shownState(thread.state, thread.review)}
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
						</span>
						{/* 回合被 agent 崩溃打断：stderr 尾可能为空，也要标出「上一轮异常结束」 */}
						{(preview ||
							(state === "stopped" &&
								thread.error?.kind === "agent_crashed")) && (
							<Preview
								state={state}
								text={preview ?? ""}
								failure={thread.error}
							/>
						)}
					</span>
				</Link>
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
