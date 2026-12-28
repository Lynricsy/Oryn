/**
 * 仓库子页的子导航（M24 阶段 ②）：提交 / 分支 / 标签 / 文件 / 分析五个分段链接，选中项是纸面色的小块（同线程子页的状态筛选）。
 * 提交、分支、标签后面写着数目（窄屏不写）。放在各仓库子页正文的最上面；文件页的任意路径下都选中「文件」（NavLink 匹配子路径）。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { NavLink } from "react-router";
import { useRepoCounts } from "../../../api/repo-queries";
import { Icon, type IconName } from "../../../components/ui/icons";
import { tabClass } from "../../../components/ui/primitives";
import { formatCount } from "../../../lib/format";

const TABS = [
	["commits", "commit"],
	["branches", "branch"],
	["tags", "tag"],
	["files", "folder"],
	["analysis", "chart"],
] as const satisfies readonly (readonly [string, IconName])[];

export function RepoNav({ projectId }: { projectId: string }): ReactNode {
	const { t } = useTranslation();
	const counts = useRepoCounts(projectId).data;
	return (
		<nav
			aria-label={t("projectRepo.nav.label")}
			data-testid="repo-nav"
			className="flex w-fit shrink-0 items-center gap-0.5 rounded-full bg-inset p-0.5"
		>
			{TABS.map(([sub, icon]) => (
				<NavLink
					key={sub}
					to={`/projects/${projectId}/${sub}`}
					className={({ isActive }) =>
						`${tabClass(isActive)} h-6 ${isActive ? "bg-panel shadow-xs" : ""}`
					}
				>
					<Icon name={icon} size={13} aria-hidden />
					{t(`projectRepo.nav.${sub}`)}
					{counts && sub !== "files" && sub !== "analysis" && (
						<span className="hidden font-normal text-faint tabular-nums sm:inline">
							{formatCount(counts[sub])}
						</span>
					)}
				</NavLink>
			))}
		</nav>
	);
}
