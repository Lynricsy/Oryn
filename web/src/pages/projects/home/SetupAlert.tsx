/**
 * 最近一次环境配置失败：宽屏在右栏最上面，窄屏在线程卡前面，一进来就看得到。点了去出事的线程，没有线程时去设置的「环境」。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Project } from "../../../api/client";
import { useOrbs } from "../../../api/queries";
import { useNow } from "../../../components/layout/pane-parts";
import { Icon } from "../../../components/ui/icons";
import { formatRelative } from "../../../lib/format";
import { latestSetupOrb } from "../project-orbs";

export function SetupAlert({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const now = useNow();
	const orbs = useOrbs().data?.orbs ?? [];
	const orb = latestSetupOrb(
		orbs.filter((o) => o.projectId === project.id && !o.deletedAt),
	);
	if (orb?.lastSetup.ok !== false) return null;
	return (
		<Link
			to={
				orb.threadIds[0]
					? `/t/${orb.threadIds[0]}`
					: `/projects/${project.id}/settings/environment`
			}
			data-testid="project-setup-failed"
			className="ph-alert flex min-h-11 items-center gap-2.5 rounded-lg border border-err/30 bg-err/8 px-3.5 text-sm transition-colors duration-150 hover:bg-err/12"
		>
			<Icon name="alert" size={16} aria-hidden className="shrink-0 text-err" />
			<span className="min-w-0 flex-1 truncate font-medium text-err">
				{t("projectHome.setupFailed")}
			</span>
			<span className="shrink-0 text-muted text-xs tabular-nums">
				{formatRelative(orb.lastSetup.finishedAt, now)}
			</span>
			<Icon
				name="chevronRight"
				size={12}
				aria-hidden
				className="shrink-0 text-muted"
			/>
		</Link>
	);
}
