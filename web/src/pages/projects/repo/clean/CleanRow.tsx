/** 清理分支各处共用的一行：谁做的、在做什么、分支名。 */
import type { ReactNode, Ref } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { RepoBranch } from "../../../../api/repo-queries";
import { Icon } from "../../../../components/ui/icons";
import {
	branchCommit,
	CommitLead,
	commitTitle,
	useAuthorAvatars,
	useRoleFace,
} from "../CommitLead";

export type Faces = ReturnType<typeof useAuthorAvatars>;

/** 没有 role 记录的分支显示提交作者的头像。 */
export const useFaces = (
	projectId: string,
	branches: readonly RepoBranch[],
): Faces =>
	useAuthorAvatars(
		projectId,
		branches.map((b) => b.commit),
	);

export function Bar({ children }: { children: ReactNode }): ReactNode {
	return (
		<div className="flex min-h-14 shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-border border-t px-4 py-2.5 max-sm:pb-[max(0.625rem,env(safe-area-inset-bottom))]">
			{children}
		</div>
	);
}

export function PullRef({ branch: b }: { branch: RepoBranch }): ReactNode {
	const { t } = useTranslation();
	if (!b.pull) return null;
	return (
		<a
			href={b.pull.url}
			target="_blank"
			rel="noreferrer"
			title={t("projectRepo.clean.openPull")}
			onClick={(e) => e.stopPropagation()}
			className="relative z-10 inline-flex h-7 shrink-0 items-center justify-end gap-1 sm:min-w-16 rounded-md px-1.5 text-[var(--violet)] text-xs tabular-nums transition-colors duration-150 hover:bg-hover active:bg-active pointer-coarse:h-9"
		>
			<Icon name="merge" size={13} aria-hidden />#{b.pull.number}
		</a>
	);
}

export function BranchLine({
	branch: b,
	faces,
	lead,
	end,
	dim = false,
	mark = false,
	label = false,
	to,
	sha = false,
	who = false,
	by,
	note,
	compact = false,
	ref,
}: {
	branch: RepoBranch;
	faces: Faces;
	lead?: ReactNode;
	end?: ReactNode;
	dim?: boolean;
	/** 底色标出来（正在处理的、从别处跳来的） */
	mark?: boolean;
	/** 整行是勾选框的标签 */
	label?: boolean;
	/** 整行点进这个分支的提交 */
	to?: string;
	/** 窄屏把提交号写在分支名后面 */
	sha?: boolean;
	/** 没有「谁做的」那一列的宽度时，写在分支名下面 */
	by?: ReactNode;
	/** 提醒：宽屏跟在分支名后面，窄屏自己一行 */
	note?: ReactNode;
	/** 宽屏写出是谁做的 */
	who?: boolean;
	compact?: boolean;
	ref?: Ref<HTMLLIElement>;
}): ReactNode {
	const Tag = label ? "label" : "div";
	const face = useRoleFace();
	const commit = branchCommit(b);
	const { title } = commitTitle(commit);
	return (
		<li ref={ref} data-testid="clean-row" data-ref={b.name}>
			<Tag
				className={`relative flex items-center gap-3 rounded-md px-2.5 py-1.5 transition-[background-color,opacity] duration-200 ${compact ? "min-h-11" : "min-h-13 pointer-coarse:min-h-15"} ${label || to ? "cursor-pointer hover:bg-hover active:bg-active" : ""} ${mark ? "bg-hover" : ""} ${dim ? "opacity-45" : ""}`}
			>
				{lead}
				<CommitLead
					commit={commit}
					size={compact ? 24 : 28}
					badge
					authorAvatar={faces}
				/>
				<span className="ml-0.5 min-w-0 flex-1">
					<span
						title={title}
						className="block truncate font-medium text-fg text-sm"
					>
						{to ? (
							<Link to={to} className="after:absolute after:inset-0">
								{title}
							</Link>
						) : (
							title
						)}
					</span>
					<span className="flex text-faint text-xs max-sm:flex-col sm:gap-2">
						<span className="flex min-w-0 gap-2">
							<code title={b.name} className="min-w-0 truncate">
								{b.name}
							</code>
							{sha && (
								<code className="shrink-0 text-muted sm:hidden">
									{b.commit.shortSha}
								</code>
							)}
						</span>
						{note && <span className="shrink-0 text-warn">{note}</span>}
					</span>
					{by && (
						<span className="block truncate text-faint text-xs tabular-nums lg:hidden">
							{by}
						</span>
					)}
				</span>
				{who && (
					<span
						data-testid="clean-who"
						className="hidden w-28 shrink-0 truncate text-muted text-xs lg:block"
					>
						{b.commit.role ? face(b.commit.role).name : b.commit.authorName}
					</span>
				)}
				{end}
			</Tag>
		</li>
	);
}
