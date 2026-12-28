/**
 * 侧栏悬停卡片的内容：线程（含助手对话）、子 agent、项目、空间、定时、Bot、房间各一种，共用一套骨架 `CardFrame`：
 * 头部（徽标 + 名称 + 状态一行，底下一层取自条目颜色的柔光）→ 此刻最要紧的一段话 → 事实表 / 状态条 / 最近的线程 → 页脚时间。
 *
 * 数据只读侧栏已经在用的索引与查询缓存，按 id 实时订阅；条目已不存在时不渲染。没有值的事实整行不出，不写占位。
 * 例外是用量（`usage.tsx`）与 orb 占用（`orb.tsx`）：侧栏没有这份数据，卡片弹出时才取。
 */

import type { TFunction } from "i18next";
import {
	type CSSProperties,
	type ReactNode,
	type Ref,
	useEffect,
	useId,
	useMemo,
} from "react";
import { useTranslation } from "react-i18next";
import { useBots } from "../../../api/bot-queries";
import type { Schemas, Thread, ThreadState } from "../../../api/client";
import { useBotIdentityRaw } from "../../../api/identity-queries";
import { useOwnerQuestions } from "../../../api/owner-question-queries";
import { useArchivedThreads, useProjects } from "../../../api/queries";
import { useRooms } from "../../../api/room-queries";
import { useSchedules } from "../../../api/schedule-queries";
import { useSpaces } from "../../../api/space-queries";
import { useArchivedConversations } from "../../../lib/assistant-conversations";
import { selectBotWorkers } from "../../../lib/bot-workers";
import { useSharedClock } from "../../../lib/clock";
import { formatRelative } from "../../../lib/format";
import { activityOf, waitingInputOf } from "../../../lib/inbox";
import { shownState } from "../../../lib/review";
import { describeSchedule } from "../../../lib/schedule";
import { hueVar, threadHue } from "../../../lib/thread-color";
import { isCoordinatorThread } from "../../../lib/thread-kind";
import { parseTitleCard } from "../../../lib/title";
import { modelLabel } from "../../../lib/user-tokens";
import { workAlertOf, workStateDetails } from "../../../lib/work-state";
import { useNotifications } from "../../../state/notifications";
import { useIndex } from "../../../state/stores";
import { AssistantMark } from "../../assistant/AssistantMark";
import { useBotName } from "../../assistant/bot-name";
import {
	CHECK_TONE,
	prIcon,
	prRepoLabel,
	prStatusText,
} from "../../github/PrChip";
import { MemberStack, useBotNames } from "../../room/members";
import { approvalLine } from "../../thread/approval-title";
import { AgentAvatar, agentStateLabel } from "../../transcript/AgentAvatar";
import {
	Badge,
	nameHue,
	ProjectBadge,
	StatusDot,
	TitleGlyph,
} from "../../ui/data";
import { Floating } from "../../ui/Floating";
import { Icon, type IconName } from "../../ui/icons";
import { ModelLogo } from "../../ui/ModelLogo";
import { ThreadStateIcon, threadStateLabel } from "../../ui/primitives";
import { EmptyLine } from "../../ui/QueryState";
import { OrbLoad, OrbTotals, useCardOrbs } from "./orb";
import { type HoverTarget, hoverTargetOf } from "./target";
import { ThreadUsage, WeekUsage } from "./usage";

type Project = Schemas["Project"];

interface Surface {
	row: HTMLElement;
	cardRef: Ref<HTMLDivElement | null>;
}
type CardProps = Surface & { id: string };

const CARDS: Record<HoverTarget["kind"], (p: CardProps) => ReactNode> = {
	thread: ThreadCard,
	subagent: SubagentCard,
	project: ProjectCard,
	space: SpaceCard,
	schedule: ScheduleCard,
	bot: BotCard,
	room: RoomCard,
};

export function SidebarHoverCard({ row, cardRef }: Surface): ReactNode {
	const target = hoverTargetOf(row);
	if (!target) return null;
	const Card = CARDS[target.kind];
	return <Card key={target.id} id={target.id} row={row} cardRef={cardRef} />;
}

// ---------------------------------------------------------------- 骨架

/** 页脚：最近活动在左，创建时间在右。 */
function CardFrame({
	row,
	cardRef,
	mark,
	title,
	meta,
	hue,
	active,
	created,
	children,
}: Surface & {
	/** 左上角 32px 的徽标 */
	mark: ReactNode;
	title: string;
	/** 名称下面的一行：状态、归属 */
	meta?: ReactNode;
	/** 顶部柔光的色相；没有自己颜色的条目不铺 */
	hue?: number;
	active?: number;
	created?: number;
	children?: ReactNode;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const id = useId();
	const now = useSharedClock(60_000);
	const anchor = useMemo(() => ({ current: row }), [row]);
	useEffect(() => {
		row.setAttribute("aria-describedby", id);
		return () => row.removeAttribute("aria-describedby");
	}, [row, id]);
	const below = row.dataset.hcSide === "bottom";
	return (
		<Floating
			ref={cardRef}
			id={id}
			role="tooltip"
			data-testid="hover-card"
			anchor={anchor}
			side={below ? "bottom" : "right"}
			// 行离侧栏外缘 8px：再过 6px 落在栏间的缝上，不压住侧栏
			gap={below ? 4 : 14}
			maxHeight={520}
			bare
			motion={false}
			className="w-80 max-w-[calc(100vw-1rem)] cursor-default overflow-hidden text-left font-normal text-fg"
		>
			{hue !== undefined && (
				<span
					aria-hidden
					className="hover-card-wash pointer-events-none absolute inset-x-0 top-0 h-28"
					style={hueVar(hue)}
				/>
			)}
			<div className="relative flex min-h-0 flex-col gap-3 overflow-y-auto overscroll-contain p-3.5 *:shrink-0">
				<div className="flex items-start gap-3">
					<span className="grid h-8 min-w-8 shrink-0 place-items-center">
						{mark}
					</span>
					<div className="flex min-w-0 flex-1 flex-col gap-0.5">
						<div className="font-semibold text-sm leading-5 [overflow-wrap:anywhere]">
							{title}
						</div>
						{meta && (
							<div className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-muted text-xs leading-[18px]">
								{meta}
							</div>
						)}
					</div>
				</div>
				{children}
			</div>
			{(active !== undefined || created !== undefined) && (
				<div className="relative flex shrink-0 justify-between gap-3 border-fg/8 border-t px-3.5 py-2 text-2xs text-faint tabular-nums">
					<span>
						{active !== undefined &&
							t("hoverCard.active", { when: formatRelative(active, now) })}
					</span>
					<span>
						{created !== undefined &&
							t("hoverCard.created", {
								date: new Intl.DateTimeFormat(i18n.language, {
									dateStyle: "medium",
								}).format(created),
							})}
					</span>
				</div>
			)}
		</Floating>
	);
}

/** 没有自己徽标的条目：图标落在 32px 的淡底方块里。 */
function MarkTile({ children }: { children: ReactNode }): ReactNode {
	return (
		<span className="grid h-8 w-8 place-items-center rounded-sm bg-fg/6 text-muted">
			{children}
		</span>
	);
}

const NOTE_TONE = {
	plain: "bg-fg/5 text-fg",
	accent: "bg-accent-soft text-fg",
	err: "bg-err/10 text-fg",
} as const;

/** 此刻最要紧的一段话：正在做什么、在等你回答什么、为什么出错、目标是什么。 */
function Note({
	tone = "plain",
	children,
}: {
	tone?: keyof typeof NOTE_TONE;
	children: string;
}): ReactNode {
	return (
		<p
			className={`m-0 rounded-sm px-2.5 py-2 text-xs leading-[18px] [overflow-wrap:anywhere] ${NOTE_TONE[tone]}`}
		>
			{/* 截断放在内层：写在带内边距的块上，下一行会从底部内边距里露出来 */}
			<span className="line-clamp-4 whitespace-pre-line">{children}</span>
		</p>
	);
}

interface Fact {
	label: string;
	value: ReactNode;
}

/** 事实表：没有值的行由调用方用 `false` 略去。 */
function Facts({ rows }: { rows: readonly (Fact | false)[] }): ReactNode {
	const shown = rows.filter((r) => r !== false);
	if (shown.length === 0) return null;
	return (
		<dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs leading-[18px]">
			{shown.map((r) => (
				<div key={r.label} className="contents">
					<dt className="text-faint">{r.label}</dt>
					<dd className="m-0 min-w-0">{r.value}</dd>
				</div>
			))}
		</dl>
	);
}

/** 事实的一行值：小图标 + 截断的文字。 */
function Line({
	mark,
	children,
}: {
	mark?: ReactNode;
	children: ReactNode;
}): ReactNode {
	return (
		<span className="flex min-w-0 items-center gap-1.5">
			{mark}
			<span className="min-w-0 truncate">{children}</span>
		</span>
	);
}

function LineIcon({ name }: { name: IconName }): ReactNode {
	return (
		<Icon name={name} size={12} aria-hidden className="shrink-0 text-faint" />
	);
}

function ProjectLine({ project }: { project: Project }): ReactNode {
	return (
		<Line
			mark={<ProjectBadge name={project.name} icon={project.icon} size={14} />}
		>
			{project.name}
		</Line>
	);
}

/** 状态条的段：需要你的在前。强调色与错误色只给等你与出错，其余是正文色的深浅。 */
const STATE_FILL: readonly (readonly [ThreadState, string])[] = [
	["awaiting_input", "bg-accent"],
	["error", "bg-err"],
	["working", "bg-fg/60"],
	["provisioning", "bg-fg/35"],
	["idle", "bg-fg/15"],
];

const RECENT = 3;

/** 一组线程的概况：按状态分段的条、图例与最近活动的几条。 */
function ThreadDigest({
	title,
	threads,
}: {
	title: string;
	/** 已按要显示的先后排好 */
	threads: readonly Thread[];
}): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(60_000);
	if (threads.length === 0)
		return <EmptyLine>{t("hoverCard.noThreads")}</EmptyLine>;
	const counts = STATE_FILL.map(([state, fill]) => ({
		state,
		fill,
		n: threads.reduce((sum, th) => sum + (th.state === state ? 1 : 0), 0),
	})).filter((c) => c.n > 0);
	return (
		<div className="flex flex-col gap-2">
			<div aria-hidden className="flex h-1.5 gap-0.5">
				{counts.map((c) => (
					<span
						key={c.state}
						className={`min-w-1.5 rounded-full ${c.fill}`}
						style={{ flexGrow: c.n } satisfies CSSProperties}
					/>
				))}
			</div>
			<div className="flex flex-wrap gap-x-3 gap-y-0.5 text-2xs text-muted tabular-nums">
				{counts.map((c) => (
					<span key={c.state} className="inline-flex items-center gap-1.5">
						<span
							aria-hidden
							className={`h-1.5 w-1.5 rounded-full ${c.fill}`}
						/>
						{t(`threadState.${c.state}`)} {c.n}
					</span>
				))}
			</div>
			<div className="mt-1 flex flex-col gap-1">
				<div className="text-2xs text-faint">{title}</div>
				{threads.slice(0, RECENT).map((th) => (
					<div
						key={th.id}
						className="flex min-w-0 items-center gap-2 text-xs leading-5"
					>
						<ThreadStateIcon state={th.state} size={12} error={th.error} />
						<span className="min-w-0 flex-1 truncate">
							{threadTitle(th, t)}
						</span>
						<span className="shrink-0 text-2xs text-faint tabular-nums">
							{formatRelative(activityOf(th), now)}
						</span>
					</div>
				))}
			</div>
		</div>
	);
}

// ---------------------------------------------------------------- 取数

function threadTitle(th: Thread, t: TFunction): string {
	return (
		parseTitleCard(th.title).text ||
		t(th.kind === "assistant" ? "assistant.untitled" : "thread.untitled")
	);
}

function useProject(id: string | undefined): Project | undefined {
	return useProjects().data?.projects.find((p) => p.id === id);
}

/** 未归档的工作线程里符合 `match` 的，最近活动的在前（口径同侧栏计数与项目总览）。 */
function useWorkThreads(match: (th: Thread) => boolean): Thread[] {
	const threads = useIndex((s) => s.threads);
	return Object.values(threads)
		.filter((th) => !th.archivedAt && !isCoordinatorThread(th) && match(th))
		.sort((a, b) => activityOf(b) - activityOf(a));
}

/** 索引里的线程；已归档的不在索引里，从「已归档」分组的查询缓存里取（不另发请求）。 */
function useAnyThread(id: string): Thread | undefined {
	const live = useIndex((s) => s.threads[id]);
	const work = useArchivedThreads(false).data?.threads;
	const chats = useArchivedConversations(false).data?.threads;
	return (
		live ??
		work?.find((th) => th.id === id) ??
		chats?.find((th) => th.id === id)
	);
}

/** 子孙线程里在等你、出错的条数：行上的状态图标取自它们时（`rollupState`），卡片要说得出原因。 */
function useDescendantAlerts(id: string): { state: ThreadState; n: number }[] {
	const threads = useIndex((s) => s.threads);
	return useMemo(() => {
		const all = Object.values(threads).filter((th) => !th.archivedAt);
		const family = new Set([id]);
		// 边遍历边加入：Set 的迭代会走到新加的成员，环由去重截断
		for (const parent of family)
			for (const th of all) if (th.parentThreadId === parent) family.add(th.id);
		family.delete(id);
		return (["awaiting_input", "error"] as const)
			.map((state) => ({
				state,
				n: all.filter((th) => family.has(th.id) && th.state === state).length,
			}))
			.filter((a) => a.n > 0);
	}, [threads, id]);
}

// ---------------------------------------------------------------- 线程

const PULLS_SHOWN = 3;

function ThreadCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const thread = useAnyThread(id);
	const project = useProject(thread?.projectId);
	const space = useSpaces().data?.spaces.find((s) => s.id === thread?.spaceId);
	const input = useNotifications((s) =>
		thread?.state === "awaiting_input"
			? waitingInputOf(s.items, thread)
			: undefined,
	);
	const alerts = useDescendantAlerts(id);
	const now = useSharedClock(60_000);
	if (!thread) return null;
	const { icon } = parseTitleCard(thread.title);
	const { state, model, pulls = [], schedule, snoozedUntil } = thread;
	const question =
		input &&
		(approvalLine(input.quickAnswer?.question, input.body, t) ??
			(input.body || input.quickAnswer?.question));
	const alert = workAlertOf(thread);
	const hue =
		threadHue(thread.color) ?? (project ? nameHue(project.name) : undefined);
	const status = thread.archivedAt
		? thread.shippedAt
			? t("space.shippedAt", { when: formatRelative(thread.shippedAt, now) })
			: t("space.archivedAt", { when: formatRelative(thread.archivedAt, now) })
		: threadStateLabel(t, state, thread.error, thread.review);
	const shown = shownState(state, thread.review);
	const tone =
		shown === "awaiting_input"
			? "text-accent-ink"
			: shown === "error"
				? "text-err"
				: "";
	return (
		<CardFrame
			{...surface}
			hue={hue}
			mark={
				icon ? (
					<TitleGlyph icon={icon} size={32} />
				) : (
					<MarkTile>
						<ThreadStateIcon
							state={state}
							size={16}
							error={thread.error}
							review={thread.review}
						/>
					</MarkTile>
				)
			}
			title={threadTitle(thread, t)}
			meta={
				<>
					{icon && (
						<ThreadStateIcon
							state={state}
							size={12}
							error={thread.error}
							review={thread.review}
						/>
					)}
					<span className={tone}>{status}</span>
					{!thread.archivedAt && (
						<span className="text-faint">
							{formatRelative(thread.stateChangedAt, now)}
						</span>
					)}
					{thread.unread && <Badge tone="accent">{t("sidebar.unread")}</Badge>}
				</>
			}
			active={activityOf(thread)}
			created={thread.createdAt}
		>
			{state === "working" && thread.activity && <Note>{thread.activity}</Note>}
			{question && <Note tone="accent">{question}</Note>}
			{state === "error" && thread.error?.reason && (
				<Note tone="err">{thread.error.reason}</Note>
			)}
			<Facts
				rows={[
					!!project && {
						label: t("hoverCard.project"),
						value: <ProjectLine project={project} />,
					},
					!!space && {
						label: t("hoverCard.space"),
						value: (
							<Line
								mark={
									<ProjectBadge name={space.name} icon={space.icon} size={14} />
								}
							>
								{space.name}
							</Line>
						),
					},
					!!thread.originBotId && {
						label: t("hoverCard.origin"),
						value: <BotLine botId={thread.originBotId} />,
					},
					!!model && {
						label: t("hoverCard.model"),
						value: (
							<Line
								mark={
									<ModelLogo
										provider={model.provider}
										model={model.id}
										size={13}
									/>
								}
							>
								{modelLabel(
									thread.thinkingLevel
										? `${model.id}:${thread.thinkingLevel}`
										: model.id,
									undefined,
								)}
							</Line>
						),
					},
					{
						label: t("hoverCard.usage"),
						value: <ThreadUsage id={id} since={thread.createdAt} />,
					},
					!!thread.orbId && {
						label: t("panel.orb"),
						value: <OrbLoad orbId={thread.orbId} threadId={id} />,
					},
					!!thread.worktree && {
						label: t("hoverCard.branch"),
						value: (
							<Line mark={<LineIcon name="branch" />}>
								{thread.worktree.branch}
							</Line>
						),
					},
					pulls.length > 0 && {
						label: t("hoverCard.pulls"),
						value: (
							<span className="flex flex-col gap-1">
								{pulls.slice(0, PULLS_SHOWN).map((p) => (
									<PullLine
										key={`${p.repo}#${p.number}`}
										pull={p}
										repo={prRepoLabel(
											p,
											project?.github?.fullName,
											thread.linkedRepos,
										)}
									/>
								))}
								{pulls.length > PULLS_SHOWN && (
									<span className="text-faint">
										{t("hoverCard.morePulls", {
											count: pulls.length - PULLS_SHOWN,
										})}
									</span>
								)}
							</span>
						),
					},
					// 已推送干净的不占一行；要推送的写全各仓库的数量与采样时间
					alert !== null && {
						label: t("hoverCard.push"),
						value: (
							<span
								className={`whitespace-pre-line ${alert === "push" ? "text-warn-ink" : ""}`}
							>
								{workStateDetails(t, thread, now)}
							</span>
						),
					},
					!!thread.linkedRepos?.length && {
						label: t("hoverCard.linked"),
						value: (
							<Line mark={<LineIcon name="link" />}>
								{thread.linkedRepos.map((r) => r.mountName).join(", ")}
							</Line>
						),
					},
					(!!thread.childCount || alerts.length > 0) && {
						label: t("hoverCard.children"),
						value: (
							<span className="flex flex-wrap gap-x-2">
								{!!thread.childCount && (
									<span>
										{t("hoverCard.childrenDone", {
											done: thread.childDoneCount ?? 0,
											total: thread.childCount,
										})}
									</span>
								)}
								{alerts.map((a) => (
									<span
										key={a.state}
										className={
											a.state === "error" ? "text-err" : "text-accent-ink"
										}
									>
										{t(`threadState.${a.state}`)} {a.n}
									</span>
								))}
							</span>
						),
					},
					!!thread.subagents?.length && {
						label: t("hoverCard.subagents"),
						value: t("hoverCard.subagentsRunning", {
							count: thread.subagents.length,
						}),
					},
					!!schedule && {
						label: t("hoverCard.schedule"),
						value: (
							<Line mark={<LineIcon name="clock" />}>
								{nextRunText(t, schedule, now)}
							</Line>
						),
					},
					snoozedUntil !== undefined &&
						snoozedUntil > now && {
							label: t("hoverCard.snoozed"),
							value: formatRelative(snoozedUntil, now),
						},
					thread.labels.length > 0 && {
						label: t("hoverCard.labels"),
						value: (
							<span className="flex flex-wrap gap-1">
								{thread.labels.map((l) => (
									<Badge key={l}>{l}</Badge>
								))}
							</span>
						),
					},
				]}
			/>
		</CardFrame>
	);
}

function nextRunText(
	t: TFunction,
	s: { enabled: boolean; nextRunAt?: number },
	now: number,
): string {
	if (!s.enabled) return t("schedule.paused");
	return s.nextRunAt === undefined
		? t("sidebar.scheduled")
		: t("titleMenu.scheduleNext", { when: formatRelative(s.nextRunAt, now) });
}

function PullLine({
	pull,
	repo = "",
}: {
	pull: Schemas["ThreadPull"];
	/** 编号前的仓库名；主仓库的 PR 省略 */
	repo?: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="flex min-w-0 items-center gap-1.5">
			<LineIcon name={prIcon(pull)} />
			<span className="max-w-1/2 shrink-0 truncate tabular-nums">
				{`${repo}#${pull.number}`}
			</span>
			<span className="min-w-0 flex-1 truncate text-muted">{pull.title}</span>
			{pull.checks ? (
				<StatusDot
					tone={CHECK_TONE[pull.checks]}
					label={prStatusText(pull, t)}
				/>
			) : (
				<span className="shrink-0 text-2xs text-faint">
					{prStatusText(pull, t)}
				</span>
			)}
		</span>
	);
}

function BotLine({ botId }: { botId: string }): ReactNode {
	const name = useBotName(botId);
	return <Line mark={<AssistantMark size={14} botId={botId} />}>{name}</Line>;
}

// ---------------------------------------------------------------- 子 agent

function SubagentCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const cut = id.indexOf("/");
	const thread = useIndex((s) => s.threads[id.slice(0, cut)]);
	const sub = thread?.subagents?.find((s) => s.id === id.slice(cut + 1));
	if (!thread || !sub) return null;
	const status = agentStateLabel(t, sub.status) ?? sub.agent;
	return (
		<CardFrame
			{...surface}
			mark={
				<AgentAvatar
					agent={sub.agent}
					state={sub.status}
					size={26}
					title={status}
				/>
			}
			title={sub.description || sub.id}
			meta={status}
		>
			{sub.intent && <Note>{sub.intent}</Note>}
			<Facts
				rows={[
					{ label: t("hoverCard.agent"), value: <Line>{sub.agent}</Line> },
					// 名称取的是派发描述时，另写出 id（主会话里按它称呼）
					!!sub.description && {
						label: "ID",
						value: (
							<span className="break-all font-mono text-2xs">{sub.id}</span>
						),
					},
					{
						label: t("hoverCard.thread"),
						value: <Line>{threadTitle(thread, t)}</Line>,
					},
				]}
			/>
		</CardFrame>
	);
}

// ---------------------------------------------------------------- 项目与空间

function ProjectCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const project = useProject(id);
	const threads = useWorkThreads((th) => th.projectId === id);
	const orbs = useCardOrbs((o) => o.projectId === id);
	if (!project) return null;
	const open = threads.flatMap((th) =>
		(th.pulls ?? []).filter((p) => p.state === "open"),
	);
	// 同一个 PR 可以关联到几条线程
	const pulls = new Map(open.map((p) => [`${p.repo}#${p.number}`, p]));
	let failing = 0;
	for (const p of pulls.values()) if (p.checks === "failure") failing++;
	const repo = project.hosted
		? t("hostedRepo.label")
		: (project.github?.fullName ??
			project.repoUrl?.replace(/^[a-z]+:\/\/(?:[^@/]*@)?|\.git$/g, ""));
	return (
		<CardFrame
			{...surface}
			hue={nameHue(project.name)}
			mark={<ProjectBadge name={project.name} icon={project.icon} size={32} />}
			title={project.name}
			meta={
				project.description && (
					<span className="line-clamp-2 [overflow-wrap:anywhere]">
						{project.description}
					</span>
				)
			}
			active={threads[0] && activityOf(threads[0])}
			created={project.createdAt}
		>
			<Facts
				rows={[
					!!repo && {
						label: t("hoverCard.repo"),
						value: (
							<Line
								mark={<LineIcon name={project.github ? "github" : "folder"} />}
							>
								{repo}
							</Line>
						),
					},
					!!project.baseBranch && {
						label: t("hoverCard.branch"),
						value: (
							<Line mark={<LineIcon name="branch" />}>
								{project.baseBranch}
							</Line>
						),
					},
					pulls.size > 0 && {
						label: t("hoverCard.pulls"),
						value: (
							<span className="flex flex-wrap gap-x-2">
								<span>{t("hoverCard.openPulls", { count: pulls.size })}</span>
								{failing > 0 && (
									<span className="text-err">
										{t("hoverCard.failingPulls", { count: failing })}
									</span>
								)}
							</span>
						),
					},
					orbs.length > 0 && {
						label: t("panel.orb"),
						value: <OrbTotals orbs={orbs} />,
					},
				]}
			/>
			<ThreadDigest title={t("hoverCard.recent")} threads={threads} />
			<WeekUsage title={t("hoverCard.usageWeek")} project={id} />
		</CardFrame>
	);
}

function SpaceCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const space = useSpaces().data?.spaces.find((s) => s.id === id);
	const project = useProject(space?.projectId);
	const chat = useIndex((s) => (space ? s.threads[space.threadId] : undefined));
	const asking = useOwnerQuestions().filter((q) => q.spaceId === id).length;
	const threads = useWorkThreads((th) => th.spaceId === id);
	const orbs = useCardOrbs(
		(o) => o.id === chat?.orbId || threads.some((th) => th.orbId === o.id),
	);
	if (!space) return null;
	const latest = Math.max(
		threads[0] ? activityOf(threads[0]) : 0,
		chat ? activityOf(chat) : 0,
	);
	return (
		<CardFrame
			{...surface}
			hue={nameHue(space.name)}
			mark={<ProjectBadge name={space.name} icon={space.icon} size={32} />}
			title={space.name}
			meta={
				<>
					{chat && (
						<>
							<ThreadStateIcon
								state={chat.state}
								size={12}
								error={chat.error}
							/>
							<span>{threadStateLabel(t, chat.state, chat.error)}</span>
						</>
					)}
					{asking > 0 && (
						<Badge tone="accent">
							{t("space.questions.badge", { count: asking })}
						</Badge>
					)}
				</>
			}
			active={latest || undefined}
			created={space.createdAt}
		>
			{space.goal ? (
				<Note>{space.goal}</Note>
			) : (
				<EmptyLine>{t("hoverCard.noGoal")}</EmptyLine>
			)}
			<Facts
				rows={[
					!!project && {
						label: t("hoverCard.defaultProject"),
						value: <ProjectLine project={project} />,
					},
					orbs.length > 0 && {
						label: t("panel.orb"),
						value: <OrbTotals orbs={orbs} />,
					},
				]}
			/>
			<ThreadDigest title={t("hoverCard.recent")} threads={threads} />
			<WeekUsage title={t("hoverCard.usageWeek")} space={id} />
		</CardFrame>
	);
}

// ---------------------------------------------------------------- 定时

function ScheduleCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const now = useSharedClock(60_000);
	const schedule = useSchedules({ mode: "new_thread" }).data?.schedules.find(
		(s) => s.id === id,
	);
	const project = useProject(schedule?.projectId);
	const runs = useWorkThreads((th) => th.scheduleRun?.scheduleId === id);
	if (!schedule) return null;
	const { lastRun } = schedule;
	return (
		<CardFrame
			{...surface}
			hue={project ? nameHue(project.name) : undefined}
			mark={
				<MarkTile>
					<Icon name="repeat" size={18} aria-hidden />
				</MarkTile>
			}
			title={schedule.name || t("sidebar.scheduledRuns")}
			meta={describeSchedule(schedule, t)}
			created={schedule.createdAt}
		>
			{schedule.prompt && <Note>{schedule.prompt}</Note>}
			<Facts
				rows={[
					{
						label: t("hoverCard.next"),
						value: schedule.enabled
							? schedule.nextRunAt === undefined
								? t("common.none")
								: formatRelative(schedule.nextRunAt, now)
							: t("schedule.paused"),
					},
					!!lastRun && {
						label: t("hoverCard.last"),
						value: (
							<span className={lastRun.status === "failed" ? "text-err" : ""}>
								{t(`schedule.runStatus.${lastRun.status}`)}
								{" · "}
								{formatRelative(lastRun.startedAt, now)}
								{" · "}
								{t("hoverCard.runCount", { count: schedule.runCount })}
							</span>
						),
					},
					!!lastRun?.threadId && {
						label: t("hoverCard.lastUsage"),
						value: (
							<ThreadUsage id={lastRun.threadId} since={lastRun.startedAt} />
						),
					},
					!!project && {
						label: t("hoverCard.project"),
						value: <ProjectLine project={project} />,
					},
				]}
			/>
			<ThreadDigest title={t("hoverCard.runs")} threads={runs} />
		</CardFrame>
	);
}

// ---------------------------------------------------------------- Bot 与房间

function BotCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const name = useBotName(id);
	const { title, duties } = useBotIdentityRaw(id).data ?? {};
	const bot = useBots().data?.bots.find((b) => b.id === id);
	const threads = useIndex((s) => s.threads);
	const main = useMemo(
		() => Object.values(threads).find((th) => th.main && th.botId === id),
		[threads, id],
	);
	const workers = useMemo(() => selectBotWorkers(threads, id), [threads, id]);
	return (
		<CardFrame
			{...surface}
			mark={<AssistantMark size={32} botId={id} />}
			title={name}
			meta={
				<>
					{title && <span>{title}</span>}
					{main && (
						<span className="inline-flex items-center gap-1.5">
							<ThreadStateIcon
								state={main.state}
								size={12}
								error={main.error}
							/>
							{threadStateLabel(t, main.state, main.error)}
						</span>
					)}
				</>
			}
			active={main && activityOf(main)}
			created={bot?.createdAt}
		>
			{main?.state === "working" && main.activity && (
				<Note>{main.activity}</Note>
			)}
			{duties && (
				<p className="m-0 line-clamp-4 whitespace-pre-line text-muted text-xs leading-[18px] [overflow-wrap:anywhere]">
					{duties}
				</p>
			)}
			<Facts
				rows={[
					!!main?.orbId && {
						label: t("panel.orb"),
						value: <OrbLoad orbId={main.orbId} threadId={main.id} />,
					},
				]}
			/>
			{workers.length > 0 && (
				<ThreadDigest title={t("hoverCard.dispatched")} threads={workers} />
			)}
			{main && (
				<WeekUsage title={t("hoverCard.chatUsageWeek")} thread={main.id} />
			)}
		</CardFrame>
	);
}

function RoomCard({ id, ...surface }: CardProps): ReactNode {
	const { t } = useTranslation();
	const names = useBotNames();
	const live = useRooms().data?.rooms.find((r) => r.id === id);
	const archived = useRooms(true, false).data?.rooms.find((r) => r.id === id);
	const room = live ?? archived;
	if (!room) return null;
	const members = room.members.filter((m) => m.active);
	const last = room.lastMessage;
	const author =
		last?.authorKind === "owner"
			? t("hoverCard.owner")
			: last?.botId && names(last.botId);
	return (
		<CardFrame
			{...surface}
			mark={<MemberStack members={room.members} size={24} />}
			title={room.name}
			meta={
				<>
					{room.topic && (
						<span className="line-clamp-2 [overflow-wrap:anywhere]">
							{room.topic}
						</span>
					)}
					{members.some((m) => m.working) && <span>{t("rooms.busy")}</span>}
					{room.unread > 0 && (
						<Badge tone="accent">
							{t("hoverCard.unread", { count: room.unread })}
						</Badge>
					)}
				</>
			}
			active={room.updatedAt}
			created={room.createdAt}
		>
			{last?.text && (
				<Note>{author ? `${author}: ${last.text}` : last.text}</Note>
			)}
			<Facts
				rows={[
					{
						label: t("hoverCard.members"),
						value: members.map((m) => names(m.botId)).join(", "),
					},
				]}
			/>
		</CardFrame>
	);
}
