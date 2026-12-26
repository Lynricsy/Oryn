/**
 * 自动化页的「系统」：
 * - 「系统后台作业」（M55，只读）：后台研究四条管线、巡视、每日回顾、主人记忆的写入与主题整理——名称（所属 Bot）、节拍 · 上次 ·
 *   下次、上次结果；名称链到开关所在的设置页（研究与记忆 → 全局助手，巡视与回顾 → 该 Bot 的详情），没启用的行尾是「去启用」。
 * - 「操作记录」：协调者与 orb 内 agent 的操作（审计，新的在前）——动作、`自动` 徽标、失败的错误码 · 时间、发起方、目标线程，
 *   摘要在行下方；「加载更多」每次再取 50 条。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import {
	type AutomationAction,
	type SystemJob,
	useAutomationActions,
	useSystemJobs,
} from "../../api/automation-queries";
import { useSpaces } from "../../api/space-queries";
import { formatDateTime, formatRelative } from "../../lib/format";
import { describeEvery } from "../../lib/schedule";
import { RESEARCH_PATH } from "../../lib/settings-index";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { BotTag } from "../assistant/bot-options";
import { EmptyPanel } from "../settings/agent-config-ui";
import { Badge } from "../ui/data";
import type { IconName } from "../ui/icons";
import { Button, buttonClass } from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import { Group, GroupList, GroupRow } from "../ui/workbench";
import { RunTag } from "./RunTag";

const PAGE = 50;
/** `GET automation/actions` 的 limit 上限（服务端对 >200 回 400）。 */
const MAX_ACTIONS = 200;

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

function SystemJobRow({ j }: { j: SystemJob }): ReactNode {
	const { t } = useTranslation();
	const cadence =
		j.everySeconds !== undefined
			? describeEvery(j.everySeconds, t)
			: j.kind === "research_web" || j.kind === "recap"
				? t(`automation.jobs.cadence.${j.kind}`)
				: undefined;
	// 链到开关所在的设置页：巡视与回顾在所属 Bot 的详情里，记忆整理在助手记忆，其余是主 Bot 的后台研究
	const to =
		(j.kind === "patrol" || j.kind === "recap") && j.botId
			? `/settings/bots/${encodeURIComponent(j.botId)}`
			: j.kind === "memory_retain" || j.kind === "memory_curate"
				? "/settings/assistant-memory"
				: RESEARCH_PATH;
	return (
		<GroupRow
			icon={JOB_ICON[j.kind]}
			title={
				<span data-job={j.id} className="flex min-w-0 items-center gap-1.5">
					<Link to={to} className="truncate text-fg hover:underline">
						{t(`automation.jobs.kind.${j.kind}`)}
					</Link>
					{j.botId && <BotTag botId={j.botId} />}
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
				!j.enabled ? (
					<Link to={to} className={buttonClass("secondary", "sm")}>
						{t("automation.enable")}
					</Link>
				) : (
					<span title={j.lastDetail} data-job-status={j.lastStatus ?? ""}>
						{/* 巡视不记每轮的结果：只说跑过，不冒充正常 */}
						<RunTag
							state={
								j.lastStatus ?? (j.lastRunAt === undefined ? "never" : "plain")
							}
						>
							{j.lastStatus
								? t(`automation.jobs.status.${j.lastStatus}`)
								: j.lastRunAt === undefined
									? t("automation.state.never")
									: t("automation.jobs.ran")}
						</RunTag>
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
			<Group
				id="action-log"
				title={t("automation.log")}
				meta={t("automation.logSpan")}
			>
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
			</Group>
		</div>
	);
}

export function SystemTab(): ReactNode {
	return (
		<>
			<SystemJobs />
			<ActionsLog />
		</>
	);
}
