/**
 * 项目主页的开头（M24）：一行描述，以及仓库行（来源图标、地址或「Oryn 托管」、镜像同步状态），基线分支是进代码的入口；
 * 没有仓库时说明「无仓库」。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useRepoStatus } from "../../../api/repo-queries";
import { Icon } from "../../../components/ui/icons";
import { isGitHubRepo, repoLabel } from "../repo-label";
import { RepoSyncStatus } from "./RepoSyncStatus";

/** 基线分支，点了到代码。分支名还不知道时写「文件」。 */
function CodeLink({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const status = useRepoStatus(project.id).data;
	const branch = status?.baseBranch || project.baseBranch;
	return (
		<Link
			to={`/projects/${project.id}/files`}
			data-testid="project-code"
			title={`${t("projectHome.openCode")}${branch ? ` · ${branch}` : ""}`}
			className="tap inline-flex h-8 min-w-0 max-w-max grow basis-28 items-center gap-1.5 rounded-md bg-inset px-2.5 text-fg transition-colors duration-150 hover:bg-hover active:bg-active"
		>
			<Icon
				name={branch ? "branch" : "code"}
				size={13}
				aria-hidden
				className="shrink-0 text-muted"
			/>
			<span
				className={`min-w-0 max-w-44 truncate font-semibold text-sm ${branch ? "font-mono" : ""}`}
			>
				{branch || t("projectRepo.nav.files")}
			</span>
			<Icon
				name="chevronRight"
				size={11}
				aria-hidden
				className="shrink-0 text-faint"
			/>
		</Link>
	);
}

export function ProjectIntro({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const label = project.repoUrl ? repoLabel(project.repoUrl) : "";
	const github = isGitHubRepo(project.repoUrl);
	return (
		<div className="flex flex-col gap-1.5">
			{project.description && (
				<p className="text-muted text-sm">{project.description}</p>
			)}
			<p
				data-testid="project-repo"
				className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-faint text-xs"
			>
				{project.hosted ? (
					<>
						<span className="inline-flex min-w-0 items-center gap-1">
							<Icon
								name="hostedRepo"
								size={12}
								aria-hidden
								className="shrink-0"
							/>
							<span className="min-w-0 truncate">{t("hostedRepo.label")}</span>
						</span>
						<CodeLink project={project} />
					</>
				) : project.repoUrl ? (
					<>
						<span
							title={label}
							className="inline-flex min-w-0 max-w-max grow basis-24 items-center gap-1"
						>
							<Icon
								name={github ? "github" : "code"}
								size={12}
								aria-hidden
								className="shrink-0"
							/>
							<span className="min-w-0 truncate font-mono">
								{/* 窄屏省掉前面的域名，图标已经说明是 GitHub */}
								{github && (
									<span className="hidden sm:inline">github.com/</span>
								)}
								{github ? label.replace(/^github\.com\//, "") : label}
							</span>
						</span>
						<CodeLink project={project} />
					</>
				) : (
					<span className="inline-flex items-center gap-1">
						<Icon name="folder" size={12} aria-hidden />
						{t("projects.noRepo")}
					</span>
				)}
				<RepoSyncStatus project={project} />
			</p>
		</div>
	);
}
