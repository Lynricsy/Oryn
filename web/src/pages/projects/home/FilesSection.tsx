/**
 * 项目主页的「文件」区块（M24 阶段 ②，仿 GitHub 仓库首页）：上方工具条是基线分支胶囊（进文件页）与分支 / 标签入口；
 * 下面的文件表以基线分支的最新提交为表头（作者与 Co-authored-by 共同作者的圆形头像叠放和名字、subject、短 sha、
 * 多久前，右侧「N 次提交」进提交子页），再是根目录条目。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useRepoCommits, useRepoTree } from "../../../api/repo-queries";
import { useNow } from "../../../components/layout/pane-parts";
import { Icon, type IconName } from "../../../components/ui/icons";
import { LoadError, Skeleton } from "../../../components/ui/QueryState";
import { HeadCommit, HistoryLink } from "./HeadCommit";
import { RepoBox } from "./RepoBox";
import { RepoEntryList } from "./RepoEntryList";

const NAV = [
	["branches", "branch"],
	["tags", "tag"],
] as const satisfies readonly (readonly [string, IconName])[];

export function FilesSection({
	projectId,
	refName,
}: {
	projectId: string;
	refName: string;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const tree = useRepoTree(projectId, refName, "");
	// 与「提交到 <基线>」同一个查询（同 key），不多发请求
	const commits = useRepoCommits(projectId, { ref: refName });
	const list = commits.data?.pages[0]?.commits ?? [];
	const head = list.find((c) => c.sha === tree.data?.commit) ?? list[0];
	return (
		<div data-testid="project-files" className="flex flex-col gap-2">
			<div className="flex flex-wrap items-center gap-x-4 gap-y-2">
				<Link
					to={`/projects/${projectId}/files`}
					title={t("projectRepo.nav.files")}
					className="inline-flex h-8 min-w-0 items-center gap-1.5 rounded-md border border-border bg-panel px-3 shadow-xs transition-colors duration-150 hover:bg-hover"
				>
					<Icon name="branch" size={14} aria-hidden className="text-faint" />
					<span className="min-w-0 truncate font-medium font-mono text-xs">
						{refName}
					</span>
				</Link>
				{NAV.map(([sub, icon]) => (
					<Link
						key={sub}
						to={`/projects/${projectId}/${sub}`}
						className="inline-flex items-center gap-1 text-muted text-sm hover:text-accent-ink"
					>
						<Icon name={icon} size={14} aria-hidden />
						{t(`projectRepo.nav.${sub}`)}
					</Link>
				))}
			</div>
			<RepoBox
				header={
					head && (
						<HeadCommit
							projectId={projectId}
							commit={head}
							now={now}
							history={
								<HistoryLink
									to={`/projects/${projectId}/commits`}
									total={commits.data?.pages[0]?.total}
								/>
							}
						/>
					)
				}
			>
				{tree.error ? (
					<div className="px-4 py-3">
						<LoadError query={tree} />
					</div>
				) : (
					tree.isPending && (
						<div className="px-4">
							<Skeleton variant="rows" count={6} />
						</div>
					)
				)}
				{tree.data && (
					<RepoEntryList
						projectId={projectId}
						refName={refName}
						tree={tree.data}
					/>
				)}
			</RepoBox>
		</div>
	);
}
