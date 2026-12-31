/**
 * 信息面板「关联仓库」入口行（M53）：线程 orb 上挂载的关联仓库（`Thread.linkedRepos`），行右侧是个数，
 * 展开后每个仓库一行：挂载名、项目名、状态（克隆中 / 就绪 / 失败与原因）。只有一个时名字和状态直接写在行上，
 * 有失败原因或还能再挂时才点得开。线程在自己的 orb 上（不是 Runner、box、协调宿主）且主项目还有没挂的可用关联时，
 * 展开后能挂载：挂了不到两个时直接列出可挂的关联，再多就收在右上角的「挂载」按钮里；选中即请求
 * （`POST threads/{id}/linked-repos`，克隆在后台进行，状态经线程更新推回）。既没有挂载又没有可挂的关联时不渲染。
 */
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Schemas, unwrap } from "../../api/client";
import { useProjectLinks } from "../../api/project-links-queries";
import { useThread } from "../../state/stores";
import { Badge, ListRow, StatusDot, type Tone } from "../ui/data";
import { Button, ErrorText, IconButton } from "../ui/primitives";
import {
	InfoFact,
	InfoRow,
	InfoTag,
	InfoTags,
	useInfoLayer,
} from "./info-parts";
import { useOrbOf } from "./ThreadHeader";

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

/**
 * 线程主项目里还能中途挂载的关联（可用且还没挂）；线程不在自己的 orb 上（没有 orb、Runner、box、协调宿主、沙箱）
 * 或没有项目时为空，也不查询。
 */
function useMountable(
	threadId: string,
	repos: readonly LinkedRepo[],
): Schemas["ProjectLink"][] {
	const projectId = useThread(threadId, (s) =>
		s.thread?.kind === "work" ? s.thread.projectId : undefined,
	);
	const orb = useOrbOf(threadId);
	const ownOrb =
		!!orb &&
		orb.state !== "deleted" &&
		orb.kind !== "runner" &&
		!orb.box &&
		!orb.coordinator &&
		!orb.sandbox;
	const links = useProjectLinks(projectId ?? "", ownOrb);
	if (!ownOrb || !projectId) return [];
	return (links.data?.links ?? []).filter(
		(l) => l.available && !repos.some((r) => r.projectId === l.linkedProjectId),
	);
}

export function LinkedReposSection({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const repos = useThread(threadId, (s) => s.thread?.linkedRepos) ?? NO_REPOS;
	const { expanded, onToggle } = useInfoLayer("linkedRepos");
	const mountable = useMountable(threadId, repos);
	const [picking, setPicking] = useState(false);
	const mount = useMutation({
		mutationFn: (projectId: string) =>
			unwrap(
				api.POST("/api/v1/threads/{id}/linked-repos", {
					params: { path: { id: threadId } },
					body: { projectId },
				}),
			),
		onSuccess: () => setPicking(false),
	});
	if (repos.length === 0 && mountable.length === 0) return null;
	// 行右侧先报最要紧的状态（有失败报失败，否则有克隆中的报克隆中），再报个数
	const alert = repos.some((r) => r.state === "failed")
		? "failed"
		: repos.some((r) => r.state === "pending")
			? "pending"
			: null;
	const short = repos.length < 2;
	const showPicker = mountable.length > 0 && (picking || short);
	const only = repos.length === 1 ? repos[0] : undefined;
	const onlyBrief = only && (
		<>
			<span className="min-w-0 [overflow-wrap:anywhere]">{only.mountName}</span>
			<InfoTag
				tone={only.state === "ready" ? "neutral" : STATE_TONE[only.state]}
			>
				{t(`linkedRepos.state.${only.state}`)}
			</InfoTag>
		</>
	);
	if (only && !only.error && mountable.length === 0)
		return (
			<InfoFact
				label={t("linkedRepos.title")}
				testId="info-linked-repos"
				hint={[only.projectName, only.repo].filter(Boolean).join(" · ")}
			>
				{onlyBrief}
			</InfoFact>
		);
	return (
		<InfoRow
			icon="link"
			title={t("linkedRepos.title")}
			wide={only !== undefined}
			testId="info-linked-repos"
			expanded={expanded}
			onToggle={onToggle}
			action={
				mountable.length > 0 &&
				!short && (
					<IconButton
						icon="plus"
						box="xs"
						label={t("linkedRepos.mount")}
						active={showPicker}
						onClick={() => {
							mount.reset();
							setPicking((v) => !v);
						}}
					/>
				)
			}
			brief={
				onlyBrief ??
				(alert ? (
					<InfoTag tone={STATE_TONE[alert]}>
						{t(`linkedRepos.state.${alert}`)}
					</InfoTag>
				) : (
					repos.length || undefined
				))
			}
			status={
				onlyBrief ?? (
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
				)
			}
		>
			{repos.length > 0 && (
				<ul className="-mx-1.5 flex flex-col gap-px">
					{repos.map((r) => (
						<RepoRow key={r.projectId} repo={r} />
					))}
				</ul>
			)}
			{showPicker && (
				<div className="mt-2 flex flex-col gap-1.5" data-testid="linked-mount">
					<p className="text-faint text-xs">{t("linkedRepos.mountHint")}</p>
					<ul className="flex flex-col gap-1">
						{mountable.map((l) => (
							<li key={l.linkedProjectId}>
								<Button
									size="sm"
									className="w-full justify-start"
									pending={mount.isPending}
									onClick={() => mount.mutate(l.linkedProjectId)}
								>
									<span className="font-mono">{l.mountName}</span>
									<span className="min-w-0 truncate text-faint">
										{l.linkedProjectName}
									</span>
								</Button>
							</li>
						))}
					</ul>
					<ErrorText error={mount.error} />
				</div>
			)}
		</InfoRow>
	);
}
