/**
 * 项目主页的「关联项目」卡片（M53）：本项目可挂载的项目（项目名、挂载名、缺省挂载徽标）与关联了本项目的项目；
 * 两者都空时不渲染。标题右侧的入口去设置页的「关联项目」分组。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useProjectLinks } from "../../../api/project-links-queries";
import { Badge, Card } from "../../../components/ui/data";

export function LinkedProjectsCard({
	project,
}: {
	project: Project;
}): ReactNode {
	const { t } = useTranslation();
	const data = useProjectLinks(project.id).data;
	if (!data || (data.links.length === 0 && data.linkedBy.length === 0))
		return null;
	return (
		<div data-testid="project-links-card" className="min-w-0">
			<Card
				title={t("projectLinks.title")}
				icon="link"
				action={
					<Link
						to={`/projects/${project.id}/settings/linked`}
						className="font-normal text-accent-ink text-xs hover:underline"
					>
						{t("projectLinks.manage")}
					</Link>
				}
			>
				<div className="flex flex-col gap-3">
					{data.links.length > 0 && (
						<ul className="flex flex-col gap-1.5">
							{data.links.map((l) => (
								<li
									key={l.linkedProjectId}
									className={`flex min-w-0 items-center gap-2 ${l.available ? "" : "opacity-60"}`}
								>
									<Link
										to={`/projects/${l.linkedProjectId}`}
										className="min-w-0 truncate text-fg text-sm hover:underline"
									>
										{l.linkedProjectName}
									</Link>
									<span className="min-w-0 truncate font-mono text-faint text-xs">
										{l.mountName}
									</span>
									{l.autoMount && (
										<Badge tone="accent">
											{t("projectLinks.autoMountBadge")}
										</Badge>
									)}
									{!l.available && (
										<Badge tone="warn" title={t("projectLinks.unavailable")}>
											{t("projectLinks.unavailableShort")}
										</Badge>
									)}
								</li>
							))}
						</ul>
					)}
					{data.linkedBy.length > 0 && (
						<section className="flex flex-col gap-1.5">
							<h4 className="font-medium text-faint text-xs">
								{t("projectLinks.linkedBy")}
							</h4>
							<ul className="flex flex-col gap-1.5">
								{data.linkedBy.map((r) => (
									<li key={r.projectId} className="min-w-0 truncate">
										<Link
											to={`/projects/${r.projectId}`}
											className="text-fg text-sm hover:underline"
										>
											{r.projectName}
										</Link>
									</li>
								))}
							</ul>
						</section>
					)}
				</div>
			</Card>
		</div>
	);
}
