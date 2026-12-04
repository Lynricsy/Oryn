/**
 * 项目主页（M24，`/projects/<id>`）：描述与仓库行、状态条，其下仿 GitHub 仓库首页分两栏：主栏是文件与 README，
 * 右侧栏依次是项目待办、最近线程、「提交到 <基线>」与服务。正文容器够宽（≥ 56rem）时两栏并排；窄时单栏堆叠，
 * 顺序是待办与线程（要处理的事）、文件与 README、提交与服务。镜像不能读（没有仓库、控制面没有 git、克隆失败或
 * 进行中、空仓库）时，主栏换成一条说明，侧栏不放提交卡，其余照常。页头是复制链接 / 复制 clone 命令 / 项目设置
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
} from "./home/HeaderActions";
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
	return (
		<ProjectShell
			project={project}
			wide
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
				{/* 宽时两列：右列第一行是待办与线程，第二行（1fr 吃掉主栏多出的高度，不在两组之间留缝）是提交与服务，
				    主栏跨两行；窄时按 DOM 顺序单栏堆叠 */}
				<div
					data-testid="project-home-layout"
					className="grid items-start gap-3 @4xl:grid-cols-[minmax(0,1fr)_20rem] @4xl:grid-rows-[auto_1fr]"
				>
					<div className="flex min-w-0 flex-col gap-3 @4xl:col-start-2">
						<TodosCard project={project} />
						<RecentThreadsCard project={project} />
					</div>
					<div
						data-testid="project-home-main"
						className="flex min-w-0 flex-col gap-3 @4xl:col-start-1 @4xl:row-span-2 @4xl:row-start-1"
					>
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
					</div>
					<div className="flex min-w-0 flex-col gap-3 empty:hidden @4xl:col-start-2">
						{readable && (
							<RecentCommitsCard projectId={project.id} branch={branch} />
						)}
						<ServicesCard project={project} />
					</div>
				</div>
			</div>
		</ProjectShell>
	);
}
