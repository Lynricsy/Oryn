/**
 * 仓库目录的条目列表（M24 阶段 ②，仿 GitHub 文件表的行）：类型图标（目录是实心的蓝灰文件夹）、名字（Git LFS 文件带
 * 「LFS」徽标）、该条目最后一次提交（类型的图、标题）与多久前；行间发丝线，点进文件页。放在 `RepoBox` 里，自身不带外框与内边距。
 * 子模块不可点（镜像里没有它的内容）。条目被截断时有说明；服务端没来得及找到最后提交的留空。
 * 主页「文件」区块与文件页的目录视图共用。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { RepoTree, RepoTreeEntry } from "../../../api/repo-queries";
import { useNow } from "../../../components/layout/pane-parts";
import { Badge } from "../../../components/ui/data";
import { FileTypeIcon } from "../../../components/ui/FileTypeIcon";
import { EmptyState } from "../../../components/ui/primitives";
import { isWithin } from "../../../lib/file-source";
import { formatDateTime, formatRelative } from "../../../lib/format";
import { describeCommit } from "../../../lib/gitmoji";
import { CommitLead } from "../repo/CommitLead";
import { repoFileHref } from "../repo/paths";

const ROW = "flex min-h-10 items-center gap-3 px-4 py-2 text-sm";

function EntryRow({
	entry,
	now,
}: {
	entry: RepoTreeEntry;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const c = entry.lastCommit;
	const title = c && describeCommit(c.subject).title;
	return (
		<>
			<FileTypeIcon name={entry.name} kind={entry.type} size={16} />
			<span className="flex min-w-0 flex-1 items-center gap-1.5 sm:flex-none sm:basis-[32%]">
				<span className="min-w-0 truncate group-hover:text-accent-ink group-hover:underline">
					{entry.name}
				</span>
				{entry.lfs && (
					<Badge title={t("projectRepo.lfs.badgeTitle")}>
						{t("projectRepo.lfs.badge")}
					</Badge>
				)}
			</span>
			<span className="hidden min-w-0 flex-1 items-center gap-2 text-muted sm:flex">
				{c && <CommitLead commit={c} />}
				<span className="min-w-0 truncate" title={c?.subject}>
					{title}
				</span>
			</span>
			<span
				className="shrink-0 text-faint text-xs tabular-nums"
				title={c && formatDateTime(c.ts)}
			>
				{c && formatRelative(c.ts, now)}
			</span>
		</>
	);
}

export function RepoEntryList({
	projectId,
	refName,
	tree,
	from = "",
}: {
	projectId: string;
	refName: string;
	tree: RepoTree;
	/** 刚从哪个路径回来：它所在的那一行垫底色，好接着往下找 */
	from?: string;
}): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	// git 没有空目录，只有刚建好、还没提交文件的仓库会这样
	if (tree.entries.length === 0)
		return <EmptyState icon="folder" title={t("projectRepo.files.none")} />;
	return (
		<>
			<ul data-testid="repo-entry-list">
				{tree.entries.map((e) => (
					<li
						key={e.path}
						data-testid="repo-entry"
						data-path={e.path}
						className="border-border border-t first:border-t-0"
					>
						{e.type === "submodule" ? (
							<div className={`${ROW} text-muted`}>
								<EntryRow entry={e} now={now} />
							</div>
						) : (
							<Link
								to={repoFileHref(projectId, e.path, refName)}
								className={`group ${ROW} transition-colors duration-150 hover:bg-hover ${from && isWithin(from, e.path) ? "bg-hover" : ""}`}
							>
								<EntryRow entry={e} now={now} />
							</Link>
						)}
					</li>
				))}
			</ul>
			{tree.truncated && (
				<p className="border-border border-t px-4 py-2 text-faint text-xs">
					{t("projectRepo.files.truncated")}
				</p>
			)}
		</>
	);
}
