/**
 * 项目主页（M24，`/projects/<id>`）：描述与仓库行（基线分支点了到代码）；线程占最大一块，旁边是配置失败、近 7 天花费、
 * 开着的 PR、服务、关联项目（窄时排到线程下面，配置失败排在线程前面）；再往下是项目待办、文件、README。
 * 镜像不能读（没有仓库、控制面没有 git、克隆失败或进行中、空仓库）时，文件与 README 换成一条说明。
 * 页头是复制链接 / 复制 clone 命令 / 项目设置三个图标钮与「新建线程」。设置在 `…/settings/<分组>`。
 */
import type { ReactNode } from "react";
import type { Project } from "../../api/client";
import { useRepoStatus } from "../../api/repo-queries";
import { LoadError } from "../../components/ui/QueryState";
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
import { PullsCard } from "./home/PullsCard";
import { ReadmeCard } from "./home/ReadmeCard";
import { RepoUnavailable } from "./home/RepoUnavailable";
import { ServicesCard } from "./home/ServicesCard";
import { SetupAlert } from "./home/SetupAlert";
import { SpendCard } from "./home/SpendCard";
import { ThreadsCard } from "./home/ThreadsCard";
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
				className="@container flex flex-col gap-4"
			>
				<ProjectIntro project={project} />
				<div className="ph-top">
					<SetupAlert project={project} />
					<ThreadsCard project={project} />
					<div className="ph-side">
						<SpendCard project={project} />
						<PullsCard project={project} />
						<ServicesCard project={project} />
						<LinkedProjectsCard project={project} />
					</div>
				</div>
				<TodosCard project={project} />
				{readable && (
					<>
						<FilesSection projectId={project.id} refName={branch} />
						<ReadmeCard projectId={project.id} refName={branch} />
					</>
				)}
				{status && !readable && (
					<RepoUnavailable project={project} status={status} />
				)}
				<LoadError query={repo} />
			</div>
		</ProjectShell>
	);
}
