/**
 * 项目设置（M24，`/projects/<id>/settings/<分组>`）：纸面内左导航 + 右内容；窄屏是一页分组列表，点进去看该组内容，
 * 靠面包屑里的「设置」回到列表。宽屏没有分组时落到「概览」，不认识的分组也落到「概览」。
 * 两种布局里分组内容在 React 树的同一个位置：旋转屏幕、调整窗口宽度时表单不重建，写到一半的内容与光标都在。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, NavLink, useParams } from "react-router";
import type { Project } from "../../../api/client";
import { Card } from "../../../components/ui/data";
import { Icon, type IconName } from "../../../components/ui/icons";
import { useBreakpoint } from "../../../lib/viewport";
import { ProjectGate, ProjectShell } from "../ProjectShell";
import { AgentTab } from "./AgentTab";
import { EnvironmentTab } from "./EnvironmentTab";
import { GitHubTab } from "./GitHubTab";
import { LinkedTab } from "./LinkedTab";
import { OverviewTab } from "./OverviewTab";
import { SchedulesTab } from "./SchedulesTab";
import { SecretsTab } from "./SecretsTab";
import { SshTab } from "./SshTab";
import { PROJECT_SETTINGS_TABS, type ProjectSettingsTab } from "./tabs";

const TAB_ICON: Record<ProjectSettingsTab, IconName> = {
	overview: "info",
	environment: "wrench",
	agent: "robot",
	github: "github",
	linked: "link",
	schedules: "clock",
	ssh: "hardDrives",
	secrets: "key",
};

const TAB_BODY: Record<
	ProjectSettingsTab,
	(props: { project: Project }) => ReactNode
> = {
	overview: OverviewTab,
	environment: EnvironmentTab,
	agent: AgentTab,
	github: GitHubTab,
	linked: LinkedTab,
	schedules: SchedulesTab,
	ssh: SshTab,
	secrets: SecretsTab,
};

const isTab = (v: string | undefined): v is ProjectSettingsTab =>
	(PROJECT_SETTINGS_TABS as readonly string[]).includes(v ?? "");

export function ProjectSettingsPage(): ReactNode {
	return <ProjectGate>{(p) => <ProjectSettings project={p} />}</ProjectGate>;
}

function ProjectSettings({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const { tab: raw } = useParams();
	const compact = useBreakpoint() === "compact";
	const base = `/projects/${project.id}/settings`;
	const tab = isTab(raw) ? raw : undefined;
	if ((raw !== undefined && !tab) || (!tab && !compact))
		return <Navigate to={`${base}/overview`} replace />;
	const Body = tab ? TAB_BODY[tab] : undefined;
	// Agent 页是一块占满窗口的编辑区：页面自己不滚
	const fill = tab === "agent";
	return (
		<ProjectShell
			project={project}
			wide
			fill={fill}
			crumbs={[
				{ label: t("projectSettings.title"), to: base },
				...(tab ? [{ label: t(`projectSettings.tabs.${tab}`) }] : []),
			]}
		>
			<div
				data-testid={compact ? undefined : "project-settings"}
				className={`project-settings ${fill ? "min-h-0 flex-1" : ""} ${
					compact
						? ""
						: `grid gap-5 min-[600px]:grid-cols-[11rem_minmax(0,1fr)] ${fill ? "grid-rows-[minmax(0,1fr)]" : "items-start"}`
				}`}
			>
				{/* 变窄的第一帧排版早于 JS 收起导航：样式同时按宽度隐藏，免得表单先被压窄、文字折行，输入框的滚动位置跟着变 */}
				{!compact && (
					<nav
						data-testid="project-settings-nav"
						aria-label={t("projectSettings.nav")}
						className={`flex flex-col gap-0.5 max-[600px]:hidden ${fill ? "min-h-0 overflow-y-auto" : "sticky top-0"}`}
					>
						{PROJECT_SETTINGS_TABS.map((k) => (
							<NavLink
								key={k}
								to={`${base}/${k}`}
								className={({ isActive }) =>
									`flex h-8 items-center gap-2 rounded-md px-2 text-sm transition-colors duration-150 ${isActive ? "bg-active font-medium text-fg" : "text-muted hover:bg-hover hover:text-fg"}`
								}
							>
								<Icon
									name={TAB_ICON[k]}
									size={15}
									aria-hidden
									className="shrink-0"
								/>
								<span className="min-w-0 truncate">
									{t(`projectSettings.tabs.${k}`)}
								</span>
							</NavLink>
						))}
					</nav>
				)}
				{Body ? (
					<div
						className={`flex min-w-0 flex-col gap-3 ${fill ? "h-full min-h-0" : ""}`}
					>
						{/* 按项目重建：没存的字不能带到另一个项目里去 */}
						<Body key={project.id} project={project} />
					</div>
				) : (
					<div data-testid="project-settings-list">
						<Card>
							<ul className="-mx-2">
								{PROJECT_SETTINGS_TABS.map((k) => (
									<li key={k}>
										<Link
											to={`${base}/${k}`}
											className="flex min-h-11 items-center gap-3 rounded-md px-2 text-sm hover:bg-hover"
										>
											<Icon
												name={TAB_ICON[k]}
												size={16}
												aria-hidden
												className="shrink-0 text-faint"
											/>
											<span className="min-w-0 flex-1 truncate">
												{t(`projectSettings.tabs.${k}`)}
											</span>
											<Icon
												name="chevronRight"
												size={14}
												aria-hidden
												className="shrink-0 text-faint"
											/>
										</Link>
									</li>
								))}
							</ul>
						</Card>
					</div>
				)}
			</div>
		</ProjectShell>
	);
}
