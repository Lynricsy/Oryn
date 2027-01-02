/**
 * 「线程」分区侧栏（按最新 Amp 布局）：收件箱入口（搜索入口在侧栏外壳里，即命令面板）；分组 需要你 → 空间 → 已置顶 → 按项目分组的活跃线程 →
 * 72 小时未活动（一键归档）→ 稍后提醒 → 已归档。协调对话（Space 聊天、助手对话）不进任何线程分组（助手对话在「助手」分区）。
 * 属于某个空间的活跃线程列在该空间行下，不再进项目分组；空间不在列表里（已归档、还没加载到）时回到项目分组，不会从侧栏消失。
 * 「需要你」是置顶的跨项目分组：等待输入或出错的线程（含子线程，平铺）另在这里列一份，原分组里照常保留；空时不显示。
 * 线程行 = 状态图标 + 标题卡图标 + 标题 + 相对时间 / 子线程计数 / 未读点（标题前最多两个标记）；线程色是行左缘的一根细竖条，
 * 有标题卡图标时图标底色也取线程色。线程下面先挂它尚未结束的子代理（头像带状态，下一行是最新一步的意图），再挂它派出的子线程
 * （`oryn thread new` / 助手派出），都带 L 形引导线；子孙在等待输入或出错时，父线程的状态图标随之上卷。fork 出的线程与源线程
 * 关联不强，按独立线程显示。
 * 带线程内定时的行标一个时钟。「每次新建线程」定时建出的线程在项目分组里按定时折叠成一行（防刷屏），点开才是各次运行。
 * 项目分组（含无项目）与空间下的线程超过 `PROJECT_VISIBLE_ROWS` 行时自动折叠，只留最近的几行，末尾一行展开其余。
 * 线程与项目分组按最后一次收到提示的先后排（`promptedAt`），不按最后活动：agent 每次工具调用都会推进最后活动，按它排会让行不停换位、点不中。
 * 链接的 textContent 必须只等于标题文字：图标字形、时间、计数、活动行一律走 data 属性 + 伪元素（或无文字的图标）。
 */

import { useQueryClient } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import {
	memo,
	type ReactNode,
	useContext,
	useEffect,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { NavLink, useMatch } from "react-router";
import type { Schemas, Thread, ThreadState } from "../../api/client";
import { qk, useArchivedThreads, useProjects } from "../../api/queries";
import { useSchedules } from "../../api/schedule-queries";
import { type Space, useSpaces } from "../../api/space-queries";
import { askedLine } from "../../lib/ask-view";
import { workThreadPath } from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import { formatRelative } from "../../lib/format";
import {
	activityOf,
	INACTIVE_MS,
	promptedAt,
	waitingInputOf,
} from "../../lib/inbox";
import { plainSnippet } from "../../lib/plain-snippet";
import { subagentPath } from "../../lib/subagent-path";
import { hueVar, threadHue } from "../../lib/thread-color";
import { threadFailure } from "../../lib/thread-failure";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { parseTitleCard } from "../../lib/title";
import { realtime } from "../../realtime/socket";
import {
	preloadRouteForPath,
	preloadSubagentPage,
	preloadThreadPage,
} from "../../routes/preload";
import { archiveThreads } from "../../state/archive";
import { useNotifications } from "../../state/notifications";
import { openShellDialog } from "../../state/shell-dialog";
import { TAIL_ENTRIES, useIndex } from "../../state/stores";
import { uiStore, useUi } from "../../state/ui";
import { InboxEntry } from "../attention/InboxEntry";
import { Waited } from "../attention/Waited";
import { useThreadFace } from "../rail/thread-face";
import { useSpaceWaiting } from "../space/space-waiting";
import { approvalLine } from "../thread/approval-title";
import { threadPanel } from "../thread/thread-panel";
import { threadRowGroups } from "../thread/thread-row-menu";
import { AgentAvatar, agentStateLabel } from "../transcript/AgentAvatar";
import type { AgentVisualState } from "../ui/AgentStatusAvatar";
import { Badge, ProjectBadge, ProjectMark } from "../ui/data";
import { IdentityAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { IconButton, ThreadStateIcon } from "../ui/primitives";
import { EmptyLine } from "../ui/QueryState";
import { hoverCard } from "./hover-card/target";
import {
	CardGlyph,
	CountPill,
	closeOnCompact,
	Group,
	GroupIcon,
	PANE_SCROLL,
	PaneLinks,
	PaneLinksContext,
	PaneLoadError,
	UnreadDot,
	useActiveThreads,
	useNow,
	usePaneLink,
} from "./pane-parts";
import { PHONE_DEPTH, PhoneLine, PhoneLook } from "./phone/PhoneLine";
import { ReviewBranch, ReviewMark } from "./ReviewBranch";

type Project = Schemas["Project"];
type ThreadSubagent = Schemas["ThreadSubagent"];

/** 项目分组（含无项目）与空间下的线程行超过这个数就自动折叠，只留最近的几行；只多出 1 行时直接全部显示。 */
export const PROJECT_VISIBLE_ROWS = 8;

/**
 * 项目分组与空间下默认显示的行：超出 `PROJECT_VISIBLE_ROWS` + 1 才截断，保留最前（最近收到提示）的几行；
 * `keep` 是当前打开的线程所在的根行，被截掉时仍按原位置留在列表里，选中行不会藏进折叠（纯函数，便于测试）。
 */
export function foldProjectRows<T extends { id: string }>(
	list: readonly T[],
	expanded: boolean,
	keep?: string,
): { shown: readonly T[]; hidden: number } {
	if (expanded || list.length <= PROJECT_VISIBLE_ROWS + 1)
		return { shown: list, hidden: 0 };
	const shown = list.filter(
		(th, i) => i < PROJECT_VISIBLE_ROWS || th.id === keep,
	);
	return { shown, hidden: list.length - shown.length };
}

/** 挂在父线程下显示的上级：派出它的线程；fork 出的线程是独立的，没有。 */
function treeParentOf(th: Thread | undefined): string | undefined {
	return th?.forkedFromEntryId === undefined ? th?.parentThreadId : undefined;
}

/** 当前打开的线程 `openId` 沿父链向上，落在 `roots` 里的那个根行 id。`seen` 防数据成环。 */
function activeRoot(
	openId: string,
	byId: Readonly<Record<string, Thread>>,
	roots: readonly Thread[],
): string | undefined {
	const rootIds = new Set(roots.map((th) => th.id));
	const seen = new Set<string>();
	let id: string | undefined = openId;
	while (id && !seen.has(id)) {
		if (rootIds.has(id)) return id;
		seen.add(id);
		id = treeParentOf(byId[id]);
	}
	return undefined;
}

/** 一个「每次新建线程」定时在某项目或空间下的折叠：运行线程新的在前。 */
export interface ScheduleStackGroup {
	scheduleId: string;
	threads: Thread[];
}

/** 一个项目分组或空间下的内容：普通线程行与定时折叠。 */
export interface ThreadSection {
	threads: Thread[];
	stacks: ScheduleStackGroup[];
}

export interface SidebarGroups {
	/** 需要你：等待输入在前、出错在后，各按最后活动新的在前；含子线程（平铺） */
	needsYou: Thread[];
	pinned: Thread[];
	/** 空间 id → 该空间下的线程；没有线程的空间不在里面 */
	bySpace: Map<string, ThreadSection>;
	byProject: (ThreadSection & { projectId: string | null })[];
	inactive: Thread[];
	snoozed: Thread[];
	children: Map<string, Thread[]>;
}

/** 折叠行的汇总状态：最需要你的那个（等待输入 > 出错 > 工作中 > 准备中 > 空闲）。 */
const STATE_RANK: Record<ThreadState, number> = {
	awaiting_input: 4,
	error: 3,
	working: 2,
	provisioning: 1,
	idle: 0,
};

export function needsYou(state: ThreadState): boolean {
	return state === "awaiting_input" || state === "error";
}

export function stackState(
	threads: readonly Pick<Thread, "state">[],
): ThreadState {
	let best: ThreadState = "idle";
	for (const t of threads)
		if (STATE_RANK[t.state] > STATE_RANK[best]) best = t.state;
	return best;
}

/**
 * 线程行的状态图标：自身状态；子孙（`childMap`）里有需要你的（等待输入 / 出错）且比自身更紧要时取子孙的。
 * 子孙只上卷「需要你」的状态：父线程空闲、子线程在工作时，父线程仍显示空闲。`seen` 防数据成环。
 */
export function rollupState(
	thread: Thread,
	childMap: ReadonlyMap<string, Thread[]> | undefined,
	seen?: Set<string>,
): ThreadState {
	const kids = childMap?.get(thread.id);
	if (!kids || kids.length === 0) return thread.state;
	const visited = seen ?? new Set<string>();
	visited.add(thread.id);
	let best = thread.state;
	for (const c of kids) {
		if (visited.has(c.id)) continue;
		const s = rollupState(c, childMap, visited);
		if (needsYou(s) && STATE_RANK[s] > STATE_RANK[best]) best = s;
	}
	return best;
}

// 同一线程的流式回复只推进活动时刻；排序只依赖输入顺序及 promptedAt。
// 复用上一轮排序下标（含并列项的稳定顺序），分组和行始终取新摘要。
function createPromptOrder() {
	let previous: readonly Thread[] = [];
	let order: number[] = [];
	return (threads: readonly Thread[]) => {
		if (
			threads !== previous &&
			(threads.length !== previous.length ||
				threads.some((th, i) => {
					const before = previous[i];
					return (
						!before || (th !== before && promptedAt(th) !== promptedAt(before))
					);
				}))
		) {
			// 下标来自同一份输入，排序前只计算一次各行的键。
			const keys = threads.map(promptedAt);
			order = Array.from(keys.keys());
			order.sort((a, b) => (keys[b] as number) - (keys[a] as number));
		}
		previous = threads;
		return order;
	};
}

const NO_SPACES: ReadonlySet<string> = new Set();

function sectionIn<K>(sections: Map<K, ThreadSection>, key: K): ThreadSection {
	let section = sections.get(key);
	if (!section) {
		section = { threads: [], stacks: [] };
		sections.set(key, section);
	}
	return section;
}

/** 把线程索引分到侧边栏各分区（纯函数，便于测试）。`spaceIds` 是侧栏列出的空间：线程的空间不在其中时按项目分组。 */
export function groupThreads(
	threads: readonly Thread[],
	now: number,
	spaceIds = NO_SPACES,
	promptOrder = createPromptOrder(),
): SidebarGroups {
	const visible: Thread[] = [];
	const ids = new Set<string>();
	for (const t of threads) {
		// Bot 线程只在派出它的 Bot 的界面（助手分区的「它派出的」）出现
		if (t.archivedAt || isCoordinatorThread(t) || t.botOnly) continue;
		visible.push(t);
		ids.add(t.id);
	}
	const children = new Map<string, Thread[]>();
	const roots: Thread[] = [];
	for (const index of promptOrder(visible)) {
		const t = visible[index] as Thread;
		const parent = treeParentOf(t);
		if (parent && ids.has(parent)) {
			const list = children.get(parent) ?? [];
			list.push(t);
			children.set(parent, list);
		} else roots.push(t);
	}
	const g: SidebarGroups = {
		needsYou: visible
			.filter(
				(t) => needsYou(t.state) && !(t.snoozedUntil && t.snoozedUntil > now),
			)
			.sort(
				(a, b) =>
					STATE_RANK[b.state] - STATE_RANK[a.state] ||
					activityOf(b) - activityOf(a),
			),
		pinned: [],
		bySpace: new Map(),
		byProject: [],
		inactive: [],
		snoozed: [],
		children,
	};
	const projects = new Map<string | null, ThreadSection>();
	const sectionOf = (t: Thread) =>
		t.spaceId && spaceIds.has(t.spaceId)
			? sectionIn(g.bySpace, t.spaceId)
			: sectionIn(projects, t.projectId ?? null);
	for (const t of roots) {
		if (t.pinned) g.pinned.push(t);
		else if (t.snoozedUntil && t.snoozedUntil > now) g.snoozed.push(t);
		else if (t.scheduleRun) {
			// 定时建出的线程：按定时折叠，不进「72 小时未活动」（数量由服务端的 keepLast 限制）
			const { scheduleId } = t.scheduleRun;
			const { stacks } = sectionOf(t);
			const stack = stacks.find((s) => s.scheduleId === scheduleId);
			if (stack) stack.threads.push(t);
			else stacks.push({ scheduleId, threads: [t] });
		} else if (
			now - activityOf(t) > INACTIVE_MS &&
			t.state !== "working" &&
			t.state !== "awaiting_input"
		)
			g.inactive.push(t);
		else sectionOf(t).threads.push(t);
	}
	for (const sections of [g.bySpace, projects])
		for (const { stacks } of sections.values())
			for (const { threads: runs } of stacks)
				runs.sort(
					(a, b) => (b.scheduleRun?.run ?? 0) - (a.scheduleRun?.run ?? 0),
				);
	// 「无项目」排在各项目之前；项目之间按各自最近一次提示的先后（roots 已按 promptedAt 排好，Map 保留插入序）
	g.byProject = [...projects.entries()]
		.sort(([a], [b]) => Number(a !== null) - Number(b !== null))
		.map(([projectId, section]) => ({ projectId, ...section }));
	return g;
}

// 选中态只更新链接，不穿透到行内容和子线程树。
function ThreadLink({
	thread,
	depth,
	phone,
	t,
	children,
}: {
	thread: Thread;
	depth: number;
	/** 手机侧栏的大行 */
	phone: boolean;
	t: TFunction;
	children: ReactNode;
}) {
	// Bot 线程在派出它的 Bot 下打开（助手分区），其余是 `/t/<id>`
	const to = workThreadPath(thread);
	// 只认线程页本身：打开它的子 agent 整页（`/t/<id>/agent/…`）时选中的是那一行子 agent
	const { anchor, links, isActive } = usePaneLink(to, true);
	const queryClient = useQueryClient();
	const ctxRef = useContextTarget<HTMLAnchorElement>({
		items: () =>
			threadRowGroups(thread, { to, navigate: links.navigate, queryClient, t }),
		panel: () => threadPanel(thread, t),
	});
	return (
		<a
			href={anchor.href}
			aria-current={anchor["aria-current"]}
			onClick={anchor.onClick}
			ref={ctxRef}
			{...hoverCard("thread", thread.id)}
			data-ctx-touch=""
			data-busy={thread.state === "working" && thread.activity ? "" : undefined}
			onPointerEnter={preloadThreadPage}
			onPointerDown={(e) => {
				if (e.button !== 0) return;
				preloadThreadPage();
				realtime.prefetchThread(thread.id, { tail: TAIL_ENTRIES });
			}}
			onFocus={preloadThreadPage}
			{...(phone
				? { className: "ps-line" }
				: {
						className: `sb-row relative flex flex-col rounded-lg pr-2 text-sm transition-colors duration-150 ${isActive ? "bg-[var(--sb-sel)] font-medium text-fg" : `${depth ? "text-muted" : "text-fg"} hover:bg-[var(--sb-hover)] hover:text-fg`}`,
						style: { paddingLeft: `${0.5 + depth}rem` },
					})}
		>
			{children}
		</a>
	);
}

/** 标题没带图标时，图标的位置放在做这件事的 role 的头像；没有记录就是默认 Agent 的。和图标同样大。 */
function RowFace({ thread }: { thread: Thread }): ReactNode {
	const face = useThreadFace(thread);
	return (
		<span
			aria-hidden
			data-row-face={face.of}
			title={face.name}
			className="inline-flex h-4 w-4 shrink-0 overflow-hidden rounded-xs"
		>
			<IdentityAvatar
				identity={face.identity}
				of={face.of}
				size={16}
				{...(face.glyph ? { glyph: face.glyph } : {})}
			/>
		</span>
	);
}

export const ThreadRow = memo(function ThreadRow({
	thread,
	childMap,
	depth = 0,
	ancestors,
	now,
	time,
	project,
	inbox,
	ask,
}: {
	/** 在「需要你」里：只写问题，不挂审查行 */
	inbox?: boolean;
	/** 已经知道它在问什么；缺省从通知里找 */
	ask?: string;
	thread: Thread;
	/** 父线程 id → 子线程；每一层都从这里取，fork 再 fork 的后代逐级缩进 */
	childMap?: ReadonlyMap<string, Thread[]>;
	/** 缩进层级：每级 1rem（可取小数，挂在别的行下面时按父行图标对齐） */
	depth?: number;
	/** 已渲染的祖先（防止数据里出现环时无限递归） */
	ancestors?: ReadonlySet<string>;
	/** 相对时间的基准时刻（侧栏每分钟刷新一次）；缺省取当前时间 */
	now?: number;
	/** 行尾时间文字；缺省为最后活动的相对时间 */
	time?: string;
	/** 标在行尾的所属项目：空间下的线程不属于该空间的项目时给出 */
	project?: Project;
}) {
	const { t } = useTranslation();
	const links = useContext(PaneLinksContext);
	const card = parseTitleCard(thread.title);
	const title = card.text || t("thread.untitled");
	const hue = threadHue(thread.color);
	const activity = thread.state === "working" ? thread.activity : undefined;
	const failure = thread.state === "error" ? threadFailure(t, thread) : "";
	const waiting = thread.state === "awaiting_input";
	// 在等你回答什么：这次等待的未解决 input 通知（与收件箱行同源；通知 store 只有最近 50 条，取不到只显示已等多久）
	const input = useNotifications((s) =>
		waiting ? waitingInputOf(s.items, thread) : undefined,
	);
	const asked = input ? askedLine(input) : null;
	const question =
		input &&
		!asked &&
		(approvalLine(input.quickAnswer?.question, input.body, t) ??
			(input.body || input.quickAnswer?.question));
	const rawKids = childMap?.get(thread.id);
	let seen: Set<string> | undefined;
	let kids: Thread[] | undefined;
	if (rawKids && rawKids.length > 0) {
		seen = new Set(ancestors);
		seen.add(thread.id);
		kids = rawKids.filter((c) => !seen?.has(c.id));
	}
	const displayState =
		rawKids && rawKids.length > 0
			? rollupState(thread, childMap, new Set(ancestors))
			: thread.state;
	const phone = useContext(PhoneLook) && depth === 0;
	/** 挂在下面的子 agent、子线程从哪里缩进：手机的大行按它的图标对齐 */
	const under = phone ? PHONE_DEPTH : depth;
	const asking = !waiting
		? undefined
		: asked
			? plainSnippet(asked.text).text
			: question || (ask && plainSnippet(ask).text);
	const row = phone ? (
		<ThreadLink thread={thread} depth={depth} phone t={t}>
			<PhoneLine
				thread={thread}
				title={title}
				icon={card.icon}
				state={displayState}
				say={asking || failure || undefined}
				more={asked && asked.count > 1 ? asked.count : undefined}
				activity={activity}
				now={now ?? Date.now()}
				time={time}
				project={project}
			/>
		</ThreadLink>
	) : null;
	const branch = (
		<>
			{row ?? (
				<ThreadLink thread={thread} depth={depth} phone={false} t={t}>
					{hue !== undefined && (
						<span
							aria-hidden
							className="thread-mark absolute top-2 left-0.5 h-4 w-[3px] rounded-full"
							style={hueVar(hue)}
						/>
					)}
					<span className="flex h-8 items-center gap-2">
						<ThreadStateIcon
							state={displayState}
							size={14}
							work={thread}
							// 上卷到子孙的出错时不是自身的原因；只有自身出错才看自身的 error（崩溃 → 「上一轮异常结束」）
							error={thread.state === "error" ? thread.error : undefined}
						/>
						{card.icon ? (
							<CardGlyph icon={card.icon} />
						) : (
							<RowFace thread={thread} />
						)}
						<span
							className={`min-w-0 flex-1 truncate ${thread.unread ? "font-medium text-fg" : ""}`}
						>
							{title}
						</span>
						{project && <ProjectMark name={project.name} icon={project.icon} />}
						{thread.review?.state === "passed" && (
							<ReviewMark review={thread.review} />
						)}
						{thread.schedule?.enabled && (
							// 线程内定时：只是一个无文字的时钟图标（不进链接的 textContent）
							<span
								role="img"
								data-schedule=""
								aria-label={t("sidebar.scheduled")}
								title={t("sidebar.scheduled")}
								className="inline-flex shrink-0 text-faint"
							>
								<Icon name="clock" size={12} aria-hidden />
							</span>
						)}
						{thread.pulls?.length ? (
							// 关联的 GitHub PR（M14）：打开的 PR 有 CI 失败时错误色；全部已合并时用合并图标
							<span
								role="img"
								data-pr=""
								aria-label={t("sidebar.pullRequest")}
								title={t("sidebar.pullRequest")}
								className={`inline-flex shrink-0 ${thread.pulls.some((p) => p.checks === "failure" && p.state === "open") ? "text-err" : "text-faint"}`}
							>
								<Icon
									name={
										thread.pulls.every((p) => p.state === "merged")
											? "merge"
											: "pullRequest"
									}
									size={12}
									aria-hidden
								/>
							</span>
						) : null}
						{thread.childCount ? (
							<span
								data-count={`${thread.childDoneCount ?? 0}/${thread.childCount}`}
								className="inline-flex h-[18px] shrink-0 items-center gap-0.5 rounded-sm border border-fg/12 pr-1.5 pl-1 font-semibold text-2xs text-muted tabular-nums leading-none after:content-[attr(data-count)]"
							>
								<Icon name="fork" size={11} aria-hidden />
							</span>
						) : thread.unread ? null : (
							<span
								aria-hidden
								data-time={time ?? formatRelative(activityOf(thread), now)}
								className="shrink-0 font-normal text-2xs text-faint tabular-nums after:content-[attr(data-time)]"
							/>
						)}
						{thread.unread && (
							<span
								role="img"
								className="mr-0.5 h-[7px] w-[7px] shrink-0 rounded-full bg-accent ring-[3px] ring-accent/20"
								aria-label={t("sidebar.unread")}
							/>
						)}
					</span>
					{activity && (
						<span
							aria-hidden
							data-activity={activity}
							className="-mt-1.5 truncate pb-1.5 pl-[22px] font-normal text-2xs text-faint after:content-[attr(data-activity)]"
						/>
					)}
					{failure && (
						<span
							data-failure=""
							title={thread.error?.reason || failure}
							className="-mt-1.5 truncate pb-1.5 pl-[22px] font-normal text-2xs text-err"
						>
							{failure}
						</span>
					)}
					{waiting && (
						<span
							data-waiting-for=""
							className="-mt-1.5 flex min-w-0 items-center gap-2 pb-1.5 pl-[22px] font-normal text-2xs"
						>
							<span className="min-w-0 flex-1 truncate text-muted">
								{asking}
							</span>
							{asked && asked.count > 1 && (
								<span className="shrink-0 text-faint tabular-nums">
									{t("attention.ask.count", { count: asked.count })}
								</span>
							)}
							<Waited
								since={thread.stateChangedAt}
								now={now ?? Date.now()}
								className="shrink-0"
							/>
						</span>
					)}
				</ThreadLink>
			)}
			{!inbox && (
				<ReviewBranch
					thread={thread}
					depth={under}
					more={Boolean(thread.subagents?.length || kids?.length)}
				/>
			)}
			{thread.subagents?.map((sub, i, subs) => (
				<TreeBranch
					key={`sa:${sub.id}`}
					left={`calc(${0.5 + under}rem + 6px)`}
					width="calc(1rem - 9px)"
					last={i === subs.length - 1 && !kids?.length}
					center
				>
					<SubagentRow
						threadId={thread.id}
						threadPath={workThreadPath(thread)}
						sub={sub}
						depth={under + 1}
					/>
				</TreeBranch>
			))}
			{kids?.map((c, i, siblings) => (
				<TreeBranch
					key={c.id}
					// 竖线落在父行状态图标的中线上
					left={`calc(${0.5 + under}rem + 6px)`}
					width="calc(1rem - 9px)"
					last={i === siblings.length - 1}
				>
					<ThreadRow
						thread={c}
						childMap={childMap?.has(c.id) ? childMap : undefined}
						depth={under + 1}
						ancestors={childMap?.has(c.id) ? seen : undefined}
						now={now}
					/>
				</TreeBranch>
			))}
		</>
	);
	// 独立使用 ThreadRow 时，一棵树共用一个导航宿主。
	return links ? branch : <PaneLinks>{branch}</PaneLinks>;
});

/** 子代理头像的尺寸；外圈状态环另占左右各 3px（`AgentStatusAvatar` 的 RING_PAD）。 */
const SUBAGENT_AVATAR = 16;
/** 名称与意图离头像外框的间距。 */
const SUBAGENT_GAP = 10;

/**
 * 线程下的一个子代理：状态在头像上（同右栏），名称取派发时的描述（没有时取 id），下一行是最新一步的意图。名称与意图
 * 作为一个整体和头像按同一条横向中轴对齐，引导线的拐角也落在这条中轴上（`TreeBranch` 的 `center`）。
 * 点开是该子代理的整页（线程页地址 + `/agent/<id>`，与线程页同一种版式）；组合键与中键交给浏览器原生行为（新标签等）。
 * 链接的 textContent 只有名称：头像（含默认字形）叠在链接左侧、不在链接里且不接指针（点它即点链接），意图走 data 属性 + 伪元素。
 */
function SubagentRow({
	threadId,
	threadPath,
	sub,
	depth,
}: {
	threadId: string;
	/** 所属线程页的地址（`workThreadPath`） */
	threadPath: string;
	sub: ThreadSubagent;
	depth: number;
}): ReactNode {
	const { t } = useTranslation();
	const { anchor, isActive } = usePaneLink(subagentPath(threadPath, sub.id));
	const state: AgentVisualState = sub.status;
	const label = sub.description || sub.id;
	const stateLabel = agentStateLabel(t, state) ?? sub.agent;
	return (
		<div className="relative" data-subagent={sub.id}>
			<a
				href={anchor.href}
				aria-current={anchor["aria-current"]}
				onClick={anchor.onClick}
				{...hoverCard("subagent", `${threadId}/${sub.id}`)}
				onPointerEnter={preloadSubagentPage}
				onFocus={preloadSubagentPage}
				className={`sb-row relative flex min-h-8 flex-col justify-center rounded-lg py-1 pr-2 text-sm transition-colors duration-150 ${isActive ? "bg-[var(--sb-sel)] font-medium text-fg" : "text-muted hover:bg-[var(--sb-hover)] hover:text-fg"}`}
				// 左侧留给叠在上面的头像外框与间距
				style={{
					paddingLeft: `calc(${0.5 + depth}rem + ${SUBAGENT_AVATAR + 6 + SUBAGENT_GAP}px)`,
				}}
			>
				<span className="block truncate leading-5">{label}</span>
				{sub.intent && (
					<span
						aria-hidden
						data-activity={sub.intent}
						className="block truncate font-normal text-2xs text-faint leading-4 after:content-[attr(data-activity)]"
					/>
				)}
			</a>
			<span
				className="-translate-y-1/2 pointer-events-none absolute top-1/2 z-[1] flex"
				style={{ left: `${0.5 + depth}rem` }}
			>
				<AgentAvatar
					agent={sub.agent}
					state={state}
					size={SUBAGENT_AVATAR}
					title={stateLabel}
				/>
			</span>
		</div>
	);
}

/**
 * 树的一个分支：子行前的圆角拐线（从上一行图标下沿接到本行中线），不是最后一个时竖线继续往下接下一个分支。
 * `left` 是竖线的位置（父行图标的中线），`width` 是拐线横向伸到子行图标前的长度。拐角缺省落在首行（32px）中线上；
 * `center` 时落在整行的垂直中线上（子代理行带意图时更高，头像与文字块按整行居中）。
 */
export function TreeBranch({
	left,
	width,
	last,
	center = false,
	children,
}: {
	left: string;
	width: string;
	last: boolean;
	center?: boolean;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="relative">
			<span
				aria-hidden
				className={`pointer-events-none absolute -top-2 z-[1] rounded-bl-[6px] border-border-strong border-b-[1.5px] border-l-[1.5px] ${center ? "bottom-1/2" : "h-6"}`}
				style={{ left, width }}
			/>
			{!last && (
				<span
					aria-hidden
					className="pointer-events-none absolute top-4 bottom-0 z-[1] border-border-strong border-l-[1.5px]"
					style={{ left }}
				/>
			)}
			{children}
		</div>
	);
}

const ArchivedGroup = memo(function ArchivedGroup({ now }: { now: number }) {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const archived = useArchivedThreads(open);
	const live = useIndex((s) => s.threads);
	// 列表取回之后又移出归档的（撤销、接着聊）不再列在这里
	const rows = archived.data?.threads.filter(
		(th) => (live[th.id] ?? th).archivedAt,
	);
	return (
		<Group
			fold
			title={t("sidebar.archived")}
			icon={<GroupIcon name="archive" />}
			open={open}
			onOpenChange={setOpen}
		>
			<PaneLoadError query={archived} />
			{open &&
				rows?.map((th) => <ThreadRow key={th.id} thread={th} now={now} />)}
			{rows?.length === 0 && (
				<div className="px-3">
					<EmptyLine>{t("sidebar.empty")}</EmptyLine>
				</div>
			)}
		</Group>
	);
});

export interface RowsProps {
	childMap: ReadonlyMap<string, Thread[]>;
	now: number;
	/** 缩进层级（同 `ThreadRow`） */
	depth?: number;
	/** 行尾要标出的项目；缺省都不标 */
	projectOf?: (thread: Thread) => Project | undefined;
}

export function ThreadRows({
	threads,
	childMap,
	now,
	depth,
	projectOf,
}: RowsProps & { threads: readonly Thread[] }): ReactNode {
	// 索引任一行变化都会重建 childMap；叶节点不依赖整张映射，保留 memo 命中。
	return threads.map((th) => (
		<ThreadRow
			key={th.id}
			thread={th}
			childMap={childMap.has(th.id) ? childMap : undefined}
			depth={depth}
			now={now}
			project={projectOf?.(th)}
		/>
	));
}

/**
 * 「每次新建线程」定时的折叠行：循环时钟 + 定时名 + 汇总状态 + 未读点 + 运行数；点开是缩进一级的运行线程，
 * 末尾「全部运行」跳到设置 → 自动化里该定时的对话框。
 */
function ScheduleStack({
	stack,
	name,
	childMap,
	now,
	depth = 0,
	projectOf,
}: RowsProps & {
	stack: ScheduleStackGroup;
	name: string | undefined;
}) {
	const { t } = useTranslation();
	const open = useUi((s) => Boolean(s.expandedStacks[stack.scheduleId]));
	const unread = stack.threads.some((th) => th.unread);
	const label = name || t("sidebar.scheduledRuns");
	return (
		<div data-schedule-stack={stack.scheduleId}>
			<button
				type="button"
				aria-expanded={open}
				{...hoverCard("schedule", stack.scheduleId)}
				onClick={() => uiStore.getState().toggleStack(stack.scheduleId)}
				className="flex h-8 w-full items-center gap-2 rounded-lg pr-2 text-left text-fg text-sm transition-colors duration-150 hover:bg-[var(--sb-hover)]"
				style={{ paddingLeft: `${0.5 + depth}rem` }}
			>
				<Icon
					name="repeat"
					size={14}
					aria-hidden
					className="shrink-0 text-muted"
				/>
				<span
					className={`min-w-0 flex-1 truncate ${unread ? "font-medium" : ""}`}
				>
					{label}
				</span>
				<ThreadStateIcon
					state={stackState(
						stack.threads.map((th) => ({ state: rollupState(th, childMap) })),
					)}
					size={13}
				/>
				{unread && <UnreadDot />}
				<CountPill n={stack.threads.length} />
			</button>
			{open && (
				<div className="flex flex-col">
					<ThreadRows
						threads={stack.threads}
						childMap={childMap}
						depth={depth + 1}
						now={now}
						projectOf={projectOf}
					/>
					<NavLink
						to={`/automations?schedule=${stack.scheduleId}`}
						onClick={closeOnCompact}
						className="flex h-7 items-center gap-1.5 rounded-lg pr-2 text-muted text-xs transition-colors duration-150 hover:bg-[var(--sb-hover)] hover:text-fg"
						style={{ paddingLeft: `calc(${1.5 + depth}rem + 22px)` }}
					>
						{t("sidebar.allRuns")}
						<Icon name="chevronRight" size={11} aria-hidden />
					</NavLink>
				</div>
			)}
		</div>
	);
}

/**
 * 一个项目分组或空间的内容：定时折叠在前，线程行在后。线程过多时只显示最近的 `PROJECT_VISIBLE_ROWS` 行，
 * 末尾「还有 N 个线程」展开全部、展开后「收起」；展开与否按 `foldKey` 记在 ui store（切换分区、重新挂载保留，刷新后回到折叠）。
 */
function SectionRows({
	foldKey,
	section,
	byId,
	stackNames,
	depth = 0,
	...rows
}: RowsProps & {
	foldKey: string;
	section: ThreadSection;
	byId: Readonly<Record<string, Thread>>;
	stackNames: ReadonlyMap<string, string>;
}) {
	const { threads, stacks } = section;
	const { t } = useTranslation();
	// 路由参数由 React Router 解码（畸形转义不抛错），不自己解析 pathname
	const openId = useMatch({ path: "/t/:id", end: false })?.params.id;
	const expanded = useUi((s) => Boolean(s.expandedSections[foldKey]));
	const foldable = threads.length > PROJECT_VISIBLE_ROWS + 1;
	const keep =
		foldable && !expanded && openId
			? activeRoot(openId, byId, threads)
			: undefined;
	const { shown, hidden } = foldProjectRows(threads, expanded, keep);
	return (
		<>
			{stacks.map((s) => (
				<ScheduleStack
					key={s.scheduleId}
					stack={s}
					name={stackNames.get(s.scheduleId)}
					depth={depth}
					{...rows}
				/>
			))}
			<ThreadRows threads={shown} depth={depth} {...rows} />
			{foldable && (
				<button
					type="button"
					data-project-more=""
					aria-expanded={expanded}
					onClick={() => uiStore.getState().toggleSectionRows(foldKey)}
					className="flex h-7 w-full items-center gap-1.5 rounded-lg pr-2 text-left text-muted text-xs transition-colors duration-150 hover:bg-[var(--sb-hover)] hover:text-fg"
					style={{ paddingLeft: `calc(${0.5 + depth}rem + 22px)` }}
				>
					{expanded
						? t("sidebar.showFewer")
						: t("sidebar.moreThreads", { count: hidden })}
					<Icon
						name={expanded ? "chevronUp" : "chevronDown"}
						size={11}
						aria-hidden
					/>
				</button>
			)}
		</>
	);
}

/** 「空间」分组：每个空间一行，下面列它的线程；标题行带「新建」。 */
function SpacesGroup({
	spaces,
	threads,
	values,
	groups,
	projectsById,
	stackNames,
	now,
}: {
	spaces: readonly Space[];
	threads: Record<string, Thread>;
	values: Thread[];
	groups: SidebarGroups;
	projectsById: ReadonlyMap<string, Project>;
	stackNames: ReadonlyMap<string, string>;
	now: number;
}) {
	const { t } = useTranslation();
	const counts = useMemo(() => {
		const m = new Map<string, number>();
		for (const th of values)
			if (th.spaceId && !th.archivedAt && !isCoordinatorThread(th))
				m.set(th.spaceId, (m.get(th.spaceId) ?? 0) + 1);
		return m;
	}, [values]);
	return (
		<Group
			title={t("sidebar.spaces")}
			icon={<GroupIcon name="target" />}
			action={
				<IconButton
					icon="plus"
					box="xs"
					label={t("space.new")}
					onClick={() => openShellDialog({ kind: "newSpace" })}
				/>
			}
		>
			{spaces.map((s) => (
				<SpaceItem
					key={s.id}
					space={s}
					section={groups.bySpace.get(s.id)}
					childMap={groups.children}
					byId={threads}
					projectsById={projectsById}
					stackNames={stackNames}
					count={counts.get(s.id) ?? 0}
					now={now}
				/>
			))}
		</Group>
	);
}

/**
 * 一个空间：空间行加它的线程，版式同项目分组（线程行不缩进，展开时与下一个空间之间留间隔），默认展开。收起时，藏起来的线程（含子孙与定时运行）里需要你的状态上卷到空间行的图标。
 * 线程所属项目不是空间的项目（或空间没有项目）时在行尾标出项目。
 */
function SpaceItem({
	space,
	section,
	childMap,
	byId,
	projectsById,
	stackNames,
	count,
	now,
}: {
	space: Space;
	section: ThreadSection | undefined;
	childMap: ReadonlyMap<string, Thread[]>;
	byId: Readonly<Record<string, Thread>>;
	projectsById: ReadonlyMap<string, Project>;
	stackNames: ReadonlyMap<string, string>;
	count: number;
	now: number;
}) {
	const open = useUi((s) => !s.collapsedSpaces[space.id]);
	const waiting = useSpaceWaiting(space.id).count;
	const chat = byId[space.threadId];
	let state = chat?.state ?? "idle";
	if (section && !open) {
		const hidden = [
			...section.threads,
			...section.stacks.flatMap((s) => s.threads),
		];
		const rolled = stackState(
			hidden.map((th) => ({ state: rollupState(th, childMap) })),
		);
		if (needsYou(rolled) && STATE_RANK[rolled] > STATE_RANK[state])
			state = rolled;
	}
	return (
		<div
			data-space={space.id}
			className={section && open ? "pb-2 last:pb-0" : undefined}
		>
			<SpaceRow
				space={space}
				state={state}
				unread={Boolean(chat?.unread)}
				count={count}
				waiting={waiting}
				open={section && open}
			/>
			{section && open && (
				<SectionRows
					foldKey={`space:${space.id}`}
					section={section}
					byId={byId}
					stackNames={stackNames}
					childMap={childMap}
					now={now}
					projectOf={(th) =>
						th.projectId && th.projectId !== space.projectId
							? projectsById.get(th.projectId)
							: undefined
					}
				/>
			)}
		</div>
	);
}

/**
 * 空间行：图标 + Space 名 + 展开箭头 + 聊天未读点 + 提问数 + 状态 + 未归档线程数，与项目分组的标题行（`Group`）对齐。
 * 点行进 Space 页（链接的点击区铺满整行），只有箭头控制展开；展开时箭头悬停才显现，触屏没有悬停，一直显示。
 * 空闲是常态，不画状态图标。
 */
const SpaceRow = memo(function SpaceRow({
	space,
	state,
	unread,
	count,
	waiting,
	open,
}: {
	space: Space;
	state: ThreadState;
	/** 协调聊天有未读 */
	unread: boolean;
	count: number;
	/** 等你的事数，与 Space 侧栏「现在」上的同一个 */
	waiting: number;
	/** 线程是否展开；没有可列的线程时不给，不显示箭头 */
	open: boolean | undefined;
}) {
	const { t } = useTranslation();
	const { anchor, isActive } = usePaneLink(`/space/${space.id}`);
	return (
		<div
			{...hoverCard("space", space.id)}
			className={`group/space relative flex h-8 items-center gap-2 rounded-lg pr-2 pl-2.5 font-semibold text-xs transition-colors duration-150 ${isActive ? "bg-[var(--sb-sel)] text-fg" : `${unread ? "text-fg" : "text-muted"} hover:bg-[var(--sb-hover)] hover:text-fg`}`}
		>
			<a
				href={anchor.href}
				aria-current={anchor["aria-current"]}
				onClick={anchor.onClick}
				onPointerEnter={() => preloadRouteForPath(`/space/${space.id}`)}
				onFocus={() => preloadRouteForPath(`/space/${space.id}`)}
				className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-lg after:absolute after:inset-0"
			>
				<ProjectBadge name={space.name} icon={space.icon} />
				<span className="min-w-0 flex-1 truncate">{space.name}</span>
			</a>
			{open !== undefined && (
				<button
					type="button"
					aria-expanded={open}
					aria-label={t("sidebar.spaceThreads", { name: space.name })}
					onClick={() => uiStore.getState().toggleSpace(space.id)}
					className={`-mx-1.5 relative z-[1] grid h-8 w-6 shrink-0 place-items-center rounded-lg text-ghost transition-[color,opacity] duration-150 hover:text-fg ${open ? "pointer-fine:opacity-0 focus-visible:opacity-100 group-focus-within/space:opacity-100 group-hover/space:opacity-100" : ""}`}
				>
					<Icon
						name={open ? "chevronDown" : "chevronRight"}
						size={11}
						aria-hidden
					/>
				</button>
			)}
			{unread && <UnreadDot />}
			{waiting > 0 && (
				<Badge tone="accent">{t("inbox.waiting", { count: waiting })}</Badge>
			)}
			{state !== "idle" && <ThreadStateIcon state={state} size={14} />}
			<CountPill n={count} />
		</div>
	);
});

/** 置顶的两组：在等你回答的，和出错停下的。 */
const NEEDS_YOU = [
	{
		state: "awaiting_input",
		title: "sidebar.waitingThreads",
		icon: "handPalm",
	},
	{ state: "error", title: "inbox.sections.stopped", icon: "alert" },
] as const;

export function inThreadsPane(th: Thread) {
	return th.kind !== "assistant" || Boolean(th.projectId);
}

export const ThreadsPane = memo(function ThreadsPane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const threads = useActiveThreads(active, inThreadsPane);
	const now = useNow(active);
	return (
		<PaneLinks>
			<ThreadList threads={threads} now={now} />
		</PaneLinks>
	);
});

/** 线程列表的分组与要用到的名字；宽屏的列表和手机的块都由它画。 */
export function useThreadGroups(threads: Record<string, Thread>, now: number) {
	const projects = useProjects();
	const threadValues = useMemo(() => Object.values(threads), [threads]);
	// 项目变更没有实时推送：服务端会把带卡片的自动标题图标写进尚无图标的项目，
	// 侧栏发现这样的线程（签名变化）时让项目列表失效一次，拉回新图标
	const qc = useQueryClient();
	const iconlessSig = useMemo(() => {
		const iconless = new Set(
			projects.data?.projects.filter((p) => !p.icon).map((p) => p.id),
		);
		if (iconless.size === 0) return "";
		return threadValues
			.filter(
				(th) =>
					th.projectId &&
					iconless.has(th.projectId) &&
					parseTitleCard(th.title).icon,
			)
			.map((th) => `${th.id}\u0000${th.title}`)
			.sort()
			.join("\u0001");
	}, [threadValues, projects.data]);
	useEffect(() => {
		if (iconlessSig) void qc.invalidateQueries({ queryKey: qk.projects });
	}, [iconlessSig, qc]);
	const spacesQuery = useSpaces();
	const spaces = spacesQuery.data?.spaces;
	const spaceIds = useMemo(() => new Set(spaces?.map((s) => s.id)), [spaces]);
	const promptOrder = useMemo(createPromptOrder, []);
	const groups = useMemo(
		() => groupThreads(threadValues, now, spaceIds, promptOrder),
		[threadValues, now, spaceIds, promptOrder],
	);
	const hasStacks = [...groups.bySpace.values(), ...groups.byProject].some(
		(g) => g.stacks.length > 0,
	);
	const stackSchedules = useSchedules({ mode: "new_thread" }, hasStacks);
	const stackNames = useMemo(
		() =>
			new Map(
				(stackSchedules.data?.schedules ?? []).map((s) => [s.id, s.name]),
			),
		[stackSchedules.data],
	);
	const projectsById = useMemo(
		() => new Map((projects.data?.projects ?? []).map((p) => [p.id, p])),
		[projects.data],
	);
	const empty = useMemo(
		() =>
			!threadValues.some(
				(th) => !isCoordinatorThread(th) && !th.archivedAt && !th.botOnly,
			),
		[threadValues],
	);
	return {
		projects,
		spacesQuery,
		spaces,
		threadValues,
		groups,
		stackNames,
		projectsById,
		empty,
	};
}

const ThreadList = memo(function ThreadList({
	threads,
	now,
}: {
	threads: Record<string, Thread>;
	now: number;
}) {
	const { t } = useTranslation();
	const {
		projects,
		spacesQuery,
		spaces,
		threadValues,
		groups,
		stackNames,
		projectsById,
		empty,
	} = useThreadGroups(threads, now);
	const projectHead = (id: string | null) => {
		if (!id)
			return {
				name: t("sidebar.noProject"),
				icon: <GroupIcon name="folder" />,
			};
		const p = projectsById.get(id);
		const name = p?.name ?? id;
		return { name, icon: <ProjectBadge name={name} icon={p?.icon} /> };
	};
	return (
		<>
			<div className="focus-inset shrink-0 px-2 pb-1">
				<InboxEntry />
			</div>
			<div data-testid="threads-scroll" className={PANE_SCROLL}>
				{/* 只列线程，和收件箱的件数对不上，所以不写数 */}
				{NEEDS_YOU.map(({ state, title, icon }) => {
					const list = groups.needsYou.filter((th) => th.state === state);
					return (
						list.length > 0 && (
							<Group
								key={state}
								title={t(title)}
								icon={<GroupIcon name={icon} />}
							>
								{() =>
									list.map((th) => (
										<ThreadRow key={th.id} thread={th} now={now} inbox />
									))
								}
							</Group>
						)
					);
				})}
				<SpacesGroup
					spaces={spaces ?? []}
					threads={threads}
					values={threadValues}
					groups={groups}
					projectsById={projectsById}
					stackNames={stackNames}
					now={now}
				/>
				<PaneLoadError query={spacesQuery} />
				<PaneLoadError query={projects} />
				{empty && (
					<div className="px-3">
						<EmptyLine>{t("sidebar.noThreads")}</EmptyLine>
					</div>
				)}
				{groups.pinned.length > 0 && (
					<Group title={t("sidebar.pinned")} icon={<GroupIcon name="pin" />}>
						{() => (
							<ThreadRows
								threads={groups.pinned}
								childMap={groups.children}
								now={now}
							/>
						)}
					</Group>
				)}
				{groups.byProject.map((g) => {
					const head = projectHead(g.projectId);
					return (
						<Group
							key={g.projectId ?? "_none"}
							title={head.name}
							icon={head.icon}
							projectId={g.projectId ?? undefined}
							count={g.threads.length + g.stacks.length}
						>
							{() => (
								<SectionRows
									foldKey={g.projectId ?? ""}
									section={g}
									byId={threads}
									stackNames={stackNames}
									childMap={groups.children}
									now={now}
								/>
							)}
						</Group>
					);
				})}
				<div className="mt-3">
					{groups.inactive.length > 0 && (
						<Group
							fold
							title={t("sidebar.inactive")}
							icon={<GroupIcon name="hourglass" />}
							defaultOpen={false}
							count={groups.inactive.length}
							action={
								<button
									type="button"
									className="shrink-0 rounded-sm px-1.5 py-0.5 text-2xs text-faint hover:bg-[var(--sb-hover)] hover:text-fg"
									onClick={() =>
										void archiveThreads(
											t,
											groups.inactive.map((th) => th.id),
										)
									}
								>
									{t("sidebar.archiveAll")}
								</button>
							}
						>
							{() => (
								<ThreadRows
									threads={groups.inactive}
									childMap={groups.children}
									now={now}
								/>
							)}
						</Group>
					)}
					{groups.snoozed.length > 0 && (
						<Group
							fold
							title={t("sidebar.snoozed")}
							icon={<GroupIcon name="bell" />}
							defaultOpen={false}
							count={groups.snoozed.length}
						>
							{() =>
								groups.snoozed.map((th) => (
									<ThreadRow
										key={th.id}
										thread={th}
										now={now}
										time={formatRelative(th.snoozedUntil ?? now, now)}
									/>
								))
							}
						</Group>
					)}
					<ArchivedGroup now={now} />
				</div>
			</div>
		</>
	);
});
