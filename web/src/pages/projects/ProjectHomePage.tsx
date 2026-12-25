/**
 * 项目主页（M24，`/projects/<id>`）：描述与仓库行、状态条，最近线程与「提交到 <基线>」（宽时两列等高并排，窄时堆叠）、
 * 项目待办（整行）、关联项目（有关联时）、文件、README、服务。镜像不能读（没有仓库、控制面没有 git、克隆失败或进行中、空仓库）时，
 * 提交 / 文件 / README 三块换成一条说明，线程卡独占整行，其余照常。页头是复制链接 / 复制 clone 命令 / 项目设置
 * 三个图标钮与「新建线程」。设置在 `…/settings/<分组>`。
 */
import type { ReactNode } from "react";
import type { Project } from "../../api/client";
import { useRepoStatus } from "../../api/repo-queries";
import { ErrorText } from "../../components/ui/primitives";
import { FilesSection } from "./home/FilesSection";
import {
	CloneButton,
	CopyLinkButton,
	NewThreadButton,
	SettingsButton,
	useNewThreadTool,
	useProjectMenu,
} from "./home/HeaderActions";
import { LinkedProjectsCard } from "./home/LinkedProjectsCard";
import { ProjectIntro } from "./home/ProjectIntro";
import { ReadmeCard } from "./home/ReadmeCard";
import { RecentCommitsCard } from "./home/RecentCommitsCard";
import { RecentThreadsCard } from "./home/RecentThreadsCard";
import { RepoUnavailable } from "./home/RepoUnavailable";
import { ServicesCard } from "./home/ServicesCard";
import { StatusStrip } from "./home/StatusStrip";
import { TodosCard } from "./home/TodosCard";
import { ProjectGate, ProjectShell } from "./ProjectShell";
import { repoReadable } from "./repo/RepoGate";

export function ProjectHomePage(): ReactNode {
	return <ProjectGate>{(p) => <ProjectHome project={p} />}</ProjectGate>;
}

function ProjectHome({ project }: { project: Project }): ReactNode {
	const repo = useRepoStatus(project.id);
	const status = repo.data;
	const readable = status && repoReadable(status);
	const branch = status?.baseBranch ?? "";
	const newThread = useNewThreadTool(project);
	const menu = useProjectMenu(project);
	return (
		<ProjectShell
			project={project}
			wide
			tools={newThread}
			menu={menu}
			actions={
				<>
					<CopyLinkButton project={project} />
					<CloneButton project={project} />
					<SettingsButton project={project} />
					<NewThreadButton project={project} />
				</>
			}
		>
			<div
				data-testid="project-home"
				className="@container flex flex-col gap-3"
			>
				<ProjectIntro project={project} />
				<StatusStrip project={project} />
				{/* 最近线程与「提交到 <基线>」：容器够宽时两列等高并排，窄时堆叠；镜像不能读（没有提交卡）时线程卡独占整行 */}
				<div
					data-testid="project-home-columns"
					className={`grid gap-3 ${readable ? "@3xl:grid-cols-2" : ""}`}
				>
					<RecentThreadsCard project={project} />
					{readable && (
						<RecentCommitsCard projectId={project.id} branch={branch} />
					)}
				</div>
				<TodosCard project={project} />
				<LinkedProjectsCard project={project} />
				{readable && (
					<>
						<FilesSection projectId={project.id} refName={branch} />
						<ReadmeCard projectId={project.id} refName={branch} />
					</>
				)}
				{status && !readable && (
					<RepoUnavailable project={project} status={status} />
				)}
				{!status && <ErrorText error={repo.error} />}
				<ServicesCard project={project} />
			</div>
		</ProjectShell>
	);
}
