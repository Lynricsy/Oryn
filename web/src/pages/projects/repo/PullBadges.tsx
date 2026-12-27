import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { RepoPull } from "../../../api/repo-queries";
import { Badge } from "../../../components/ui/data";

/** 开着的 PR 的先后：有冲突、检查没过、没在跑、还在跑。 */
export function pullRank(p: RepoPull): number {
	if (p.conflict) return 0;
	if (p.checks?.state === "failure") return 1;
	return p.checks?.state === "pending" ? 3 : 2;
}

/** PR 的状态：只写事实（已合并、有冲突、检查没过几项…），不替人下「可以合并」的结论。 */
export function PullBadges({ pull: p }: { pull: RepoPull }): ReactNode {
	const { t } = useTranslation();
	if (p.state !== "open")
		return p.state === "merged" ? (
			<Badge tone="frost" icon="merge">
				{t("projectRepo.pull.merged")}
			</Badge>
		) : (
			<Badge icon="close">{t("projectRepo.pull.closed")}</Badge>
		);
	return (
		<>
			{p.conflict && (
				<Badge tone="err" icon="alert">
					{t("projectRepo.pull.conflict")}
				</Badge>
			)}
			{p.draft && (
				<Badge icon="circleDashed">{t("projectRepo.pull.draft")}</Badge>
			)}
			<Checks pull={p} />
		</>
	);
}

function Checks({ pull: p }: { pull: RepoPull }): ReactNode {
	const { t } = useTranslation();
	const c = p.checks;
	if (!c)
		return p.conflict || p.draft ? null : (
			<Badge icon="circleDashed">{t("projectRepo.pull.noChecks")}</Badge>
		);
	if (c.state === "failure")
		return (
			<Badge tone="err" icon="xCircle">
				{t("projectRepo.pull.failure")}
				{c.failed ? ` ${c.failed}` : ""}
			</Badge>
		);
	if (c.state === "pending") {
		const done = (c.passed ?? 0) + (c.failed ?? 0);
		return (
			<Badge tone="accent" icon="circleHalf">
				{t("projectRepo.pull.pending")}
				{c.pending ? ` ${done}/${done + c.pending}` : ""}
			</Badge>
		);
	}
	return (
		<Badge tone="ok" icon="checkCircle">
			{t("projectRepo.pull.success")}
		</Badge>
	);
}
