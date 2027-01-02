/**
 * 项目主页的「关联项目」卡片（M53）：本项目可挂载的项目与关联了本项目的项目，行尾写是哪一种；两者都空时不渲染。
 * 标题右侧的入口去设置页的「关联项目」分组。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useProjectLinks } from "../../../api/project-links-queries";
import { useProjects } from "../../../api/queries";
import { Badge, Card, ProjectBadge } from "../../../components/ui/data";
import { LoadError } from "../../../components/ui/QueryState";

function Row({
	id,
	name,
	icon,
	note,
	children,
}: {
	id: string;
	name: string;
	icon?: string | null;
	note?: string;
	children?: ReactNode;
}): ReactNode {
	return (
		<li>
			<Link
				to={`/projects/${id}`}
				className="flex min-h-10 items-center gap-2.5 rounded-md px-2 transition-colors duration-150 hover:bg-hover active:bg-active"
			>
				<ProjectBadge name={name} icon={icon} size={20} />
				<span className="min-w-0 flex-1 truncate text-sm">{name}</span>
				{note && <span className="shrink-0 text-faint text-xs">{note}</span>}
				{children}
			</Link>
		</li>
	);
}

export function LinkedProjectsCard({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const q = useProjectLinks(project.id);
	const icons = new Map(
		useProjects().data?.projects.map((p) => [p.id, p.icon]),
	);
	const links = q.data?.links ?? [];
	const linkedBy = q.data?.linkedBy ?? [];
	// 没读到时不能当成「没有关联」把整张卡藏掉
	if (links.length === 0 && linkedBy.length === 0 && !(q.error && !q.data))
		return null;
	return (
		<div data-testid="project-links-card" className="min-w-0">
			<Card
				title={t("projectLinks.title")}
				icon="link"
				action={
					<Link
						to={`/projects/${project.id}/settings/linked`}
						className="tap font-normal text-muted text-xs transition-colors duration-150 hover:text-fg"
					>
						{t("projectLinks.manage")}
					</Link>
				}
			>
				<LoadError query={q} />
				<ul className="-mx-2">
					{links.map((l) => (
						<Row
							key={l.linkedProjectId}
							id={l.linkedProjectId}
							name={l.linkedProjectName}
							icon={icons.get(l.linkedProjectId)}
							note={
								l.available && l.autoMount
									? t("projectHome.autoMount")
									: undefined
							}
						>
							{!l.available && (
								<Badge tone="warn" title={t("projectLinks.unavailable")}>
									{t("projectLinks.unavailableShort")}
								</Badge>
							)}
						</Row>
					))}
					{linkedBy.map((r) => (
						<Row
							key={`by:${r.projectId}`}
							id={r.projectId}
							name={r.projectName}
							icon={icons.get(r.projectId)}
							note={t("projectHome.linkedBy")}
						/>
					))}
				</ul>
			</Card>
		</div>
	);
}
