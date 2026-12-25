/**
 * 项目主页的「最近线程」（M24）：本项目最近一次收到提示的 5 个线程（`promptedAt`，含已归档，安静的项目也不会空着），
 * 行尾时间显示最后活跃；「查看全部」去线程子页。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useNow } from "../../../components/layout/pane-parts";
import { Card } from "../../../components/ui/data";
import {
	EmptyLine,
	LoadError,
	Skeleton,
} from "../../../components/ui/QueryState";
import { useProjectThreads } from "../project-threads";
import { NewThreadButton } from "./HeaderActions";
import { ProjectThreadRow } from "./ProjectThreadRow";

const RECENT = 5;

export function RecentThreadsCard({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const { threads, archivedQueries } = useProjectThreads(project.id);
	const recent = threads.slice(0, RECENT);
	return (
		<div data-testid="project-recent" className="min-w-0">
			<Card
				className="h-full"
				title={t("projectHome.recentThreads")}
				icon="chats"
				action={
					<Link
						to={`/projects/${project.id}/threads`}
						className="font-normal text-accent-ink text-xs hover:underline"
					>
						{t("projectHome.viewAll")}
					</Link>
				}
			>
				{archivedQueries.map((q, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 固定的两个查询，顺序不变
					<LoadError key={i} query={q} />
				))}
				{recent.length > 0 ? (
					<ul className="-mx-2">
						{recent.map((th) => (
							<ProjectThreadRow
								key={th.id}
								thread={th}
								projectId={project.id}
								now={now}
							/>
						))}
					</ul>
				) : archivedQueries.some((q) => q.data === undefined) ? (
					archivedQueries.some((q) => q.data === undefined && !q.error) && (
						<Skeleton variant="rows" count={3} />
					)
				) : (
					<div className="flex flex-col items-start gap-2 py-1">
						<EmptyLine>{t("projectHome.noThreads")}</EmptyLine>
						<NewThreadButton project={project} labeled />
					</div>
				)}
			</Card>
		</div>
	);
}
