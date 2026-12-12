/**
 * 信息面板「关联仓库」入口行（M53）：线程 orb 上挂载的关联仓库（`Thread.linkedRepos`），行右侧是个数，
 * 展开后每个仓库一行：挂载名、项目名、状态（克隆中 / 就绪 / 失败与原因）。线程没有挂载时不渲染。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { useThread } from "../../state/stores";
import { Badge, ListRow, StatusDot, type Tone } from "../ui/data";
import { InfoRow, InfoTag, InfoTags, useExpandedKey } from "./info-parts";

type LinkedRepo = Schemas["LinkedRepo"];

const NO_REPOS: readonly LinkedRepo[] = [];

const STATE_TONE: Record<LinkedRepo["state"], Tone> = {
	pending: "accent",
	ready: "ok",
	failed: "err",
};

/** 失败原因：`orb_too_old` 换成说明，其余原样。 */
function useRepoError(repo: LinkedRepo): string | undefined {
	const { t } = useTranslation();
	if (!repo.error) return undefined;
	return repo.error === "orb_too_old" ? t("linkedRepos.orbTooOld") : repo.error;
}

function RepoRow({ repo }: { repo: LinkedRepo }): ReactNode {
	const { t } = useTranslation();
	const error = useRepoError(repo);
	const label = t(`linkedRepos.state.${repo.state}`);
	return (
		<li data-testid={`linked-repo-${repo.mountName}`}>
			<ListRow
				leading={
					<StatusDot
						tone={STATE_TONE[repo.state]}
						pulse={repo.state === "pending"}
						label={label}
					/>
				}
				title={
					<>
						<span className="min-w-0 truncate font-medium font-mono">
							{repo.mountName}
						</span>
						<Badge tone={STATE_TONE[repo.state]}>{label}</Badge>
					</>
				}
				meta={
					<span className="min-w-0 truncate">
						{repo.repo
							? `${repo.projectName} · ${repo.repo}`
							: repo.projectName}
					</span>
				}
				detail={
					error && (
						<span
							className={`break-words ${repo.state === "failed" ? "text-err" : "text-faint"}`}
						>
							{repo.state === "failed"
								? t("linkedRepos.failedWith", { error })
								: error}
						</span>
					)
				}
			/>
		</li>
	);
}

export function LinkedReposSection({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const repos = useThread(threadId, (s) => s.thread?.linkedRepos) ?? NO_REPOS;
	const { expanded, onToggle } = useExpandedKey("linkedRepos:expanded");
	if (repos.length === 0) return null;
	// 行右侧先报最要紧的状态（有失败报失败，否则有克隆中的报克隆中），再报个数
	const alert = repos.some((r) => r.state === "failed")
		? "failed"
		: repos.some((r) => r.state === "pending")
			? "pending"
			: null;
	return (
		<InfoRow
			icon="link"
			title={t("linkedRepos.title")}
			testId="info-linked-repos"
			expanded={expanded}
			onToggle={onToggle}
			status={
				<InfoTags
					tags={[
						...(alert
							? [
									{
										key: alert,
										node: (
											<InfoTag tone={STATE_TONE[alert]}>
												{t(`linkedRepos.state.${alert}`)}
											</InfoTag>
										),
									},
								]
							: []),
						{
							key: "count",
							node: (
								<InfoTag>
									{t("linkedRepos.summary", { count: repos.length })}
								</InfoTag>
							),
						},
					]}
				/>
			}
		>
			<ul className="-mx-1.5 flex flex-col gap-px">
				{repos.map((r) => (
					<RepoRow key={r.projectId} repo={r} />
				))}
			</ul>
		</InfoRow>
	);
}
