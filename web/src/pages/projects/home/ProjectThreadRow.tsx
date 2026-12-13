/**
 * 项目页里的一行线程（M24）：状态图标、标题卡图标（同侧栏）、标题、PR 摘要（第一个打开的 PR，没有就取第一个）、
 * 已交付 / 已归档徽标、最后活动时间。不复用侧栏的 ThreadRow：那个绑着侧栏的样式变量、选中态与 fork 子树，这里是纸面上的行。
 * 线程属于别的项目、只是挂载了本项目的仓库（M53）时多一个「跨项目」徽标，悬停显示线程主项目的名字。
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
import { Badge, StatusDot, TitleGlyph } from "../../../components/ui/data";
import { Icon } from "../../../components/ui/icons";
import { ThreadStateIcon } from "../../../components/ui/primitives";
import { formatRelative } from "../../../lib/format";
import { activityOf } from "../../../lib/inbox";
import { parseTitleCard } from "../../../lib/title";

export function ProjectThreadRow({
	thread,
	projectId,
	now,
}: {
	thread: Thread;
	/** 所在项目页的项目：线程的主项目不是它时显示「跨项目」 */
	projectId: string;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const cross = thread.projectId !== projectId;
	const projects = useProjects();
	const home = cross
		? projects.data?.projects.find((p) => p.id === thread.projectId)?.name
		: undefined;
	const card = parseTitleCard(thread.title);
	const pull =
		thread.pulls?.find((p) => p.state === "open") ?? thread.pulls?.[0];
	return (
		<li>
			<Link
				to={`/t/${thread.id}`}
				data-testid="project-thread-row"
				data-thread={thread.id}
				className="flex min-h-10 items-center gap-3 rounded-md px-2 py-1.5 text-sm transition-colors duration-150 hover:bg-hover"
			>
				<ThreadStateIcon state={thread.state} size={14} error={thread.error} />
				{card.icon && <TitleGlyph icon={card.icon} />}
				<span className="min-w-0 flex-1 truncate">
					{card.text || t("thread.untitled")}
				</span>
				{pull && (
					<span
						title={prStatusText(pull, t)}
						className="inline-flex shrink-0 items-center gap-1 text-muted text-xs tabular-nums"
					>
						<Icon name={prIcon(pull)} size={12} aria-hidden />#{pull.number}
						{pull.checks && (
							<StatusDot
								tone={CHECK_TONE[pull.checks]}
								label={t(`thread.pr.checks.${pull.checks}`)}
							/>
						)}
					</span>
				)}
				{thread.shippedAt !== undefined && (
					<Badge tone="ok" icon="checkCircle">
						{t("projectHome.shipped")}
					</Badge>
				)}
				{thread.archivedAt !== undefined && (
					<Badge icon="archive">{t("sidebar.archived")}</Badge>
				)}
				{cross && (
					<span title={home} className="inline-flex shrink-0">
						<Badge icon="link">{t("projectHome.crossProject")}</Badge>
					</span>
				)}
				<span className="shrink-0 text-2xs text-faint tabular-nums">
					{formatRelative(activityOf(thread), now)}
				</span>
			</Link>
		</li>
	);
}
