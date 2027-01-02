/**
 * 项目页里的一行线程：做事的 agent 或 role 的头像（在跑的角上有圈）、标题、没看过的点、定时、PR（第一个打开的，没有就取第一个）、
 * 已交付 / 已归档 / 跨项目、等你 / 出错的标签、最后活动时间。主页的「最近」与线程子页共用。
 * 线程属于别的项目、只是挂载了本项目的仓库（M53）时标「跨项目」，悬停显示线程主项目的名字。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Thread } from "../../../api/client";
import { useProjects } from "../../../api/queries";
import {
	CHECK_TONE,
	prIcon,
	prStatusText,
} from "../../../components/github/PrChip";
import { UnreadDot } from "../../../components/layout/pane-parts";
import "../../../components/rail/rail.css";
import { ThreadFace } from "../../../components/rail/thread-face";
import { Badge, StatusDot } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { threadStateLabel } from "../../../components/ui/primitives";
import { formatRelative } from "../../../lib/format";
import { activityOf } from "../../../lib/inbox";
import { shownState } from "../../../lib/review";
import { parseTitleCard } from "../../../lib/title";
import type { HomeKind, HomeThread } from "./home-threads";
import "./home.css";

/** 「等你」「出错」；在跑的只看头像角上的圈。 */
export function StateTag({ kind }: { kind: HomeKind }): ReactNode {
	const { t } = useTranslation();
	if (kind === "wait")
		return <Badge tone="accent">{t("projectHome.tag.wait")}</Badge>;
	if (kind === "err")
		return <Badge tone="err">{t("projectHome.tag.err")}</Badge>;
	return null;
}

/** 定时建出的线程：标「定时」，同一个定时还有没列出来的写上几次。 */
export function ScheduleTag({
	item,
}: {
	item: Pick<HomeThread, "thread" | "unlisted">;
}): ReactNode {
	const { t } = useTranslation();
	if (!item.thread.scheduleRun) return null;
	return (
		<Badge
			icon="clock"
			title={
				item.unlisted
					? t("projectHome.scheduledHint", { count: item.unlisted })
					: undefined
			}
		>
			{item.unlisted
				? t("projectHome.scheduledMore", { count: item.unlisted })
				: t("projectHome.scheduled")}
		</Badge>
	);
}

export function ProjectThreadRow({
	thread,
	projectId,
	now,
	item,
}: {
	thread: Thread;
	/** 所在项目页的项目：线程的主项目不是它时显示「跨项目」 */
	projectId: string;
	now: number;
	/** 主页排过的那一项（定时还有几次没列） */
	item?: HomeThread;
}): ReactNode {
	const { t } = useTranslation();
	const cross = thread.projectId !== projectId;
	const projects = useProjects();
	const home = cross
		? projects.data?.projects.find((p) => p.id === thread.projectId)?.name
		: undefined;
	const title = parseTitleCard(thread.title).text || t("thread.untitled");
	const pull =
		thread.pulls?.find((p) => p.state === "open") ?? thread.pulls?.[0];
	const state = shownState(thread.state, thread.review);
	const running = state === "working" || state === "provisioning";
	const label = threadStateLabel(t, thread.state, thread.error, thread.review);
	const shipped = thread.shippedAt !== undefined;
	return (
		<li data-move={thread.id} className="ph-item">
			<Link
				to={`/t/${thread.id}`}
				data-testid="project-thread-row"
				data-thread={thread.id}
				className="flex min-h-11 items-center gap-2.5 rounded-md px-2 py-1.5 text-sm transition-colors duration-150 hover:bg-hover active:bg-active"
			>
				<ThreadFace
					thread={thread}
					size={24}
					{...(running ? { state: "run" } : {})}
				/>
				<span className="flex min-w-0 flex-1 items-center gap-1.5">
					<span title={title} className="min-w-0 truncate">
						{title}
					</span>
					{thread.unread && <UnreadDot />}
				</span>
				<ScheduleTag item={item ?? { thread }} />
				{cross && (
					<span title={home} className="inline-flex shrink-0">
						<Badge icon="link">{t("projectHome.crossProject")}</Badge>
					</span>
				)}
				{pull && (
					<span
						title={prStatusText(pull, t)}
						className={`shrink-0 items-center gap-1 text-muted text-xs tabular-nums ${shipped ? "hidden sm:inline-flex" : "inline-flex"}`}
					>
						<Icon name={prIcon(pull)} size={12} aria-hidden />#{pull.number}
						{pull.state === "open" && pull.checks && (
							<StatusDot
								tone={CHECK_TONE[pull.checks]}
								label={t(`thread.pr.checks.${pull.checks}`)}
							/>
						)}
					</span>
				)}
				{shipped && (
					<Badge tone="ok" icon="checkCircle">
						{t("projectHome.shipped")}
					</Badge>
				)}
				{thread.archivedAt !== undefined && (
					<Badge icon="archive">{t("sidebar.archived")}</Badge>
				)}
				{state === "awaiting_input" || state === "error" ? (
					<span title={label} className="inline-flex shrink-0">
						<StateTag kind={state === "error" ? "err" : "wait"} />
					</span>
				) : (
					running && <span className="sr-only">{label}</span>
				)}
				<span className="ph-time">
					{formatRelative(activityOf(thread), now)}
				</span>
			</Link>
		</li>
	);
}
