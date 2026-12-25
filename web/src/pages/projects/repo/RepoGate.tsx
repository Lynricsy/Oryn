/**
 * 仓库子页（提交 / 分支 / 标签 / 文件，M24 阶段 ②）的门：先取镜像状态，能读时把状态交给 children；
 * 加载中是占位，读状态失败给原因与重试，镜像不能读（没有仓库、没有 git、克隆失败或进行中、空仓库）时只显示 `RepoUnavailable`。
 */
import type { ReactNode } from "react";
import type { Project } from "../../../api/client";
import { type RepoStatus, useRepoStatus } from "../../../api/repo-queries";
import { QueryState, Skeleton } from "../../../components/ui/QueryState";
import { RepoUnavailable } from "../home/RepoUnavailable";

/** 镜像能读：有仓库、控制面有 git、已就绪且不是空仓库。主页与各子页共用这条判断。 */
export function repoReadable(status: RepoStatus): boolean {
	return (
		status.kind !== "none" &&
		status.available &&
		status.state === "ready" &&
		!status.empty
	);
}

export function RepoGate({
	project,
	children,
}: {
	project: Project;
	children: (status: RepoStatus) => ReactNode;
}): ReactNode {
	const repo = useRepoStatus(project.id);
	return (
		<QueryState
			query={repo}
			skeleton={
				<>
					<Skeleton variant="block" height={28} />
					<Skeleton count={6} />
				</>
			}
		>
			{(status) =>
				repoReadable(status) ? (
					children(status)
				) : (
					<RepoUnavailable project={project} status={status} />
				)
			}
		</QueryState>
	);
}
