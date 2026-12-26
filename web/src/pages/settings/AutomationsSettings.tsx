/**
 * 设置 → 自动化（M9），D 分组列表：
 * - 「项目定时（每次新建线程）」「线程内定时」两组，每行是 `ScheduleRow`（名称 / 线程、目标、表达式、下次运行、
 *   最近一次状态、`由 agent 创建`、⋯ 菜单与启停）。项目定时组右上「新建」（项目可选）。`?schedule=<id>` 直接打开该定时的
 *   对话框（侧栏折叠行的「全部运行」、失败通知的链接），`?project=<id>` 只列该项目的项目定时（不显示线程内定时）。
 * - 「系统后台作业」（M55，只读）：后台研究四条管线、巡视、每日回顾、主人记忆的写入与主题整理——名称（所属 Bot、未启用徽标）、
 *   节拍 · 上次 · 下次、上次结果；名称链到开关所在的设置页（研究与记忆 → 全局助手，巡视与回顾 → 该 Bot 的详情）。
 * - 「操作记录」：协调者与 orb 内 agent 的操作（审计，新的在前）——动作、`自动` 徽标、失败的错误码 · 时间、发起方、目标线程，
 *   摘要在行下方；「加载更多」每次再取 50 条。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router";
import {
	type AutomationAction,
	type SystemJob,
	useAutomationActions,
	useSystemJobs,
} from "../../api/automation-queries";
import { useProjects } from "../../api/queries";
import {
	type Schedule,
	useSchedule,
	useSchedules,
} from "../../api/schedule-queries";
import { useSpaces } from "../../api/space-queries";
import { BotTag } from "../../components/assistant/bot-options";
import { ScheduleDialog } from "../../components/schedule/ScheduleDialog";
import { editTarget, ScheduleRow } from "../../components/schedule/ScheduleRow";
import { EmptyPanel } from "../../components/settings/agent-config-ui";
import { Badge, type Tone } from "../../components/ui/data";
import type { IconName } from "../../components/ui/icons";
import { Button } from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import {
	Group,
	GroupList,
	GroupRow,
	StatusText,
} from "../../components/ui/workbench";
import { formatDateTime, formatRelative } from "../../lib/format";
import { describeEvery } from "../../lib/schedule";
import { RESEARCH_PATH } from "../../lib/settings-index";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";

const PAGE = 50;
/** `GET automation/actions` 的 limit 上限（服务端对 >200 回 400）。 */
const MAX_ACTIONS = 200;

type Editing =
	| { kind: "new" }
	| { kind: "edit"; schedule: Schedule }
	| { kind: "byId"; id: string };

/** `?schedule=<id>`：先取到定义再按模式打开对话框。 */
function DialogById({ id, onClose }: { id: string; onClose: () => void }) {
	const one = useSchedule(id);
	if (one.isPending) return null;
	if (!one.data) return <LoadError query={one} />;
	return (
		<ScheduleDialog
			scheduleId={id}
			target={editTarget(one.data)}
			onClose={onClose}
		/>
	);
}

/** 一组定时：空时一句说明，还没读到（`schedules` 为 undefined）时只有 `children`。外层 `data-testid` 给测试与验收脚本定位。 */
function ScheduleGroup({
	testId,
	title,
	meta,
	action,
	schedules,
	onEdit,
	children,
}: {
	testId: string;
	title: string;
	meta?: ReactNode;
	action?: ReactNode;
	schedules: readonly Schedule[] | undefined;
	onEdit: (s: Schedule) => void;
	children?: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div data-testid={testId} className="contents">
			<Group title={title} meta={meta} action={action}>
				{children}
				{schedules?.length === 0 && (
					<EmptyPanel>{t("automation.none")}</EmptyPanel>
				)}
				{schedules && schedules.length > 0 && (
					<GroupList>
						{schedules.map((s) => (
							<ScheduleRow
								key={s.id}
								schedule={s}
								showTarget
								onEdit={() => onEdit(s)}
							/>
						))}
					</GroupList>
				)}
			</Group>
		</div>
	);
}

function Schedules(): ReactNode {
	const { t } = useTranslation();
	const [params, setParams] = useSearchParams();
	const projectFilter = params.get("project") ?? undefined;
	const deepLink = params.get("schedule");
	const projects = useProjects();
	const all = useSchedules({});
	const [editing, setEditing] = useState<Editing | null>(null);
	// 打开即从地址里去掉：对话框拦后退时在历史里压着标记，关闭时再改地址会让后退重新打开它
	useEffect(() => {
		if (!deepLink) return;
		setEditing({ kind: "byId", id: deepLink });
		setParams(
			(prev) => {
				const next = new URLSearchParams(prev);
				next.delete("schedule");
				return next;
			},
			{ replace: true },
		);
	}, [deepLink, setParams]);
	const close = () => setEditing(null);
	const edit = (s: Schedule) => setEditing({ kind: "edit", schedule: s });
	const list = all.data?.schedules;
	const projectRuns = list?.filter(
		(s) =>
			s.mode === "new_thread" &&
			(projectFilter === undefined ||
				(projectFilter === "none"
					? !s.projectId
					: s.projectId === projectFilter)),
	);
	const threadRuns = list?.filter((s) => s.mode === "thread");
	const filterName =
		projectFilter === "none"
			? t("sidebar.noProject")
			: projects.data?.projects?.find((p) => p.id === projectFilter)?.name;
	return (
		<>
			<ScheduleGroup
				testId="automation-project-schedules"
				title={t("automation.projectSchedules")}
				meta={
					projectFilter !== undefined && (
						<span className="inline-flex items-center gap-2">
							{t("automation.filteredBy", {
								name: filterName ?? projectFilter,
							})}
							<Link
								to="/settings/automations"
								className="text-accent-ink underline-offset-2 hover:underline"
							>
								{t("automation.showAll")}
							</Link>
						</span>
					)
				}
				action={
					<Button
						size="sm"
						icon="plus"
						onClick={() => setEditing({ kind: "new" })}
					>
						{t("agentPages.new")}
					</Button>
				}
				schedules={projectRuns}
				onEdit={edit}
			>
				{all.isPending && <Skeleton />}
				<LoadError query={all} />
			</ScheduleGroup>
			{projectFilter === undefined && threadRuns && (
				<ScheduleGroup
					testId="automation-thread-schedules"
					title={t("automation.threadSchedules")}
					schedules={threadRuns}
					onEdit={edit}
				/>
			)}
			{editing?.kind === "new" && (
				<ScheduleDialog
					target={{
						mode: "new_thread",
						projectId:
							projectFilter && projectFilter !== "none" ? projectFilter : null,
					}}
					onClose={close}
				/>
			)}
			{editing?.kind === "edit" && (
				<ScheduleDialog
					scheduleId={editing.schedule.id}
					target={editTarget(editing.schedule)}
					onClose={close}
				/>
			)}
			{editing?.kind === "byId" && (
				<DialogById key={editing.id} id={editing.id} onClose={close} />
			)}
		</>
	);
}

/** 一条操作记录的发起方：Space 名 / 助手对话标题 / 线程标题，带链接。 */
function Actor({ a }: { a: AutomationAction }): ReactNode {
	const { t } = useTranslation();
	const spaces = useSpaces();
	const thread = useIndex((s) =>
		a.actorThreadId ? s.threads[a.actorThreadId] : undefined,
	);
	const title = thread
		? parseTitleCard(thread.title).text || t("thread.untitled")
		: a.actorThreadId;
	if (a.actorKind === "space") {
		const space = spaces.data?.spaces?.find(
			(s) => s.threadId === a.actorThreadId,
		);
		return space ? (
			<Link
				to={`/space/${space.id}`}
				className="text-accent-ink hover:underline"
			>
				{t("automation.actor.space", { name: space.name })}
			</Link>
		) : (
			<span>{t("automation.actor.space", { name: title ?? "?" })}</span>
		);
	}
	if (!a.actorThreadId)
		return <span>{t(`automation.actorKind.${a.actorKind}`)}</span>;
	const to =
		a.actorKind === "assistant"
			? `/assistant/${a.actorThreadId}`
			: `/t/${a.actorThreadId}`;
	return (
		<Link to={to} className="text-accent-ink hover:underline">
			{a.actorKind === "assistant"
				? t("automation.actor.assistant", { name: title })
				: t("automation.actor.agent", { name: title })}
		</Link>
	);
}

function Target({ id }: { id: string }): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[id]);
	const spaces = useSpaces();
	const space = spaces.data?.spaces?.find((s) => s.threadId === id);
	if (space)
		return (
			<Link
				to={`/space/${space.id}`}
				className="min-w-0 truncate text-accent-ink hover:underline"
			>
				{t("automation.actor.space", { name: space.name })}
			</Link>
		);
	return (
		<Link
			to={`/t/${id}`}
			className="min-w-0 truncate text-accent-ink hover:underline"
		>
			{thread ? parseTitleCard(thread.title).text || t("thread.untitled") : id}
		</Link>
	);
}

const ACTOR_ICON: Record<AutomationAction["actorKind"], IconName> = {
	space: "chats",
	assistant: "sparkle",
	agent: "robot",
};

function ActionRow({ a }: { a: AutomationAction }): ReactNode {
	const { t } = useTranslation();
	return (
		<GroupRow
			icon={ACTOR_ICON[a.actorKind]}
			title={
				<span data-action={a.id} className="flex min-w-0 items-center gap-1.5">
					<span className="truncate">{t(`automation.action.${a.action}`)}</span>
					{a.origin === "auto" && (
						<Badge icon="bolt" title={t("automation.autoHint")}>
							{t("automation.auto")}
						</Badge>
					)}
					{!a.ok && (
						<Badge tone="err">{a.error ?? t("automation.failed")}</Badge>
					)}
				</span>
			}
			meta={
				<>
					<span className="tabular-nums">{formatDateTime(a.ts)}</span>
					<span aria-hidden>·</span>
					<Actor a={a} />
					{a.targetThreadId && (
						<>
							<span aria-hidden>→</span>
							<Target id={a.targetThreadId} />
						</>
					)}
				</>
			}
		>
			{a.summary && (
				<p className="min-w-0 break-words text-xs/normal text-muted">
					{a.summary}
				</p>
			)}
		</GroupRow>
	);
}

const JOB_ICON: Record<SystemJob["kind"], IconName> = {
	research_web: "globe",
	research_mine: "chats",
	research_internal: "link",
	research_mcp: "envelope",
	patrol: "eye",
	recap: "newspaper",
	memory_retain: "brain",
	memory_curate: "stack",
};

const JOB_TONE: Record<NonNullable<SystemJob["lastStatus"]>, Tone> = {
	ok: "ok",
	failed: "err",
	running: "accent",
};

function SystemJobRow({ j }: { j: SystemJob }): ReactNode {
	const { t } = useTranslation();
	const cadence =
		j.everySeconds !== undefined
			? describeEvery(j.everySeconds, t)
			: j.kind === "research_web" || j.kind === "recap"
				? t(`automation.jobs.cadence.${j.kind}`)
				: undefined;
	return (
		<GroupRow
			icon={JOB_ICON[j.kind]}
			title={
				<span data-job={j.id} className="flex min-w-0 items-center gap-1.5">
					{/* 链到开关所在的设置页：巡视与回顾在所属 Bot 的详情里，记忆整理在助手记忆，其余是主 Bot 的后台研究 */}
					<Link
						to={
							(j.kind === "patrol" || j.kind === "recap") && j.botId
								? `/settings/bots/${encodeURIComponent(j.botId)}`
								: j.kind === "memory_retain" || j.kind === "memory_curate"
									? "/settings/assistant-memory"
									: RESEARCH_PATH
						}
						className="truncate text-fg hover:underline"
					>
						{t(`automation.jobs.kind.${j.kind}`)}
					</Link>
					{j.botId && <BotTag botId={j.botId} />}
					{!j.enabled && <Badge>{t("automation.jobs.off")}</Badge>}
				</span>
			}
			meta={
				<>
					{cadence && (
						<>
							<span>{cadence}</span>
							<span aria-hidden>·</span>
						</>
					)}
					<span className="tabular-nums">
						{j.lastRunAt !== undefined
							? t("automation.jobs.last", {
									when: formatRelative(j.lastRunAt),
								})
							: t("automation.jobs.never")}
					</span>
					{j.nextRunAt !== undefined && (
						<>
							<span aria-hidden>·</span>
							<span className="tabular-nums">
								{t("automation.nextRun", {
									when: formatRelative(j.nextRunAt),
								})}
							</span>
						</>
					)}
				</>
			}
			trailing={
				j.lastStatus && (
					<span title={j.lastDetail} data-job-status={j.lastStatus}>
						<StatusText tone={JOB_TONE[j.lastStatus]}>
							{t(`automation.jobs.status.${j.lastStatus}`)}
						</StatusText>
					</span>
				)
			}
		/>
	);
}

function SystemJobs(): ReactNode {
	const { t } = useTranslation();
	const jobs = useSystemJobs();
	const list = jobs.data?.jobs ?? [];
	return (
		<div data-testid="automation-jobs" className="contents">
			<Group id="system-jobs" title={t("automation.jobs.title")}>
				{jobs.isPending && <Skeleton count={4} />}
				<LoadError query={jobs} />
				{list.length > 0 && (
					<GroupList>
						{list.map((j) => (
							<SystemJobRow key={j.id} j={j} />
						))}
					</GroupList>
				)}
				<p className="px-1.5 text-faint text-xs">{t("automation.jobs.hint")}</p>
			</Group>
		</div>
	);
}

function ActionsLog(): ReactNode {
	const { t } = useTranslation();
	const [limit, setLimit] = useState(PAGE);
	const actions = useAutomationActions({ limit });
	const list = actions.data?.actions ?? [];
	return (
		<div data-testid="automation-actions" className="contents">
			<Group id="action-log" title={t("automation.log")}>
				{actions.isPending && <Skeleton count={4} />}
				<LoadError query={actions} />
				{list.length > 0 && (
					<GroupList>
						{list.map((a) => (
							<ActionRow key={a.id} a={a} />
						))}
					</GroupList>
				)}
				{list.length >= limit && limit < MAX_ACTIONS && (
					<div>
						<Button
							size="sm"
							busy={actions.isFetching}
							onClick={() => setLimit((n) => Math.min(n + PAGE, MAX_ACTIONS))}
						>
							{t("automation.loadMore")}
						</Button>
					</div>
				)}
				{actions.data && list.length === 0 && (
					<EmptyPanel>{t("automation.logEmpty")}</EmptyPanel>
				)}
				<p className="px-1.5 text-faint text-xs">{t("automation.logHint")}</p>
			</Group>
		</div>
	);
}

export default function AutomationsSettings(): ReactNode {
	return (
		<>
			<Schedules />
			<SystemJobs />
			<ActionsLog />
		</>
	);
}
