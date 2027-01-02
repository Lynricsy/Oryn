/**
 * 项目设置「概览」（M24）：基本信息（名称、描述、仓库、图标、基线分支、git 提交身份）、仓库卡（有仓库地址时是
 * 「仓库镜像」：大小与同步时间、立即同步；托管或没有仓库时是「托管仓库」：克隆地址与推送后 Webhook，或创建托管仓库）
 * 与危险操作（归档 / 取消归档、删除；托管项目的说明写明仓库只读 / 一并删除）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import { api, type Project, unwrap } from "../../../api/client";
import { qk } from "../../../api/queries";
import { useRepoStatus } from "../../../api/repo-queries";
import { useGrowingInput } from "../../../components/composer/useGrowingInput";
import { BadgeIconPicker } from "../../../components/settings/BadgeIconPicker";
import { SettingRow } from "../../../components/settings/SettingRow";
import { useAsync } from "../../../components/settings/useAsync";
import { Card } from "../../../components/ui/data";
import {
	Button,
	ErrorText,
	TextArea,
	TextInput,
} from "../../../components/ui/primitives";
import { LoadError } from "../../../components/ui/QueryState";
import { Segmented } from "../../../components/ui/Segmented";
import { confirmAction } from "../../../lib/confirm";
import { formatBytes, formatRelative } from "../../../lib/format";
import { isImeKeyEvent } from "../../../lib/ime";
import { leaveNow } from "../../../lib/leave-page";
import { RepoSyncText, useRepoSyncAction } from "../home/RepoSyncStatus";
import type { ProjectForm, SetField } from "../project-form";
import { RepoPicker } from "../RepoPicker";
import { HostedRepoCard } from "./HostedRepoCard";
import { ProjectSectionForm, useProjectForm } from "./ProjectSectionForm";

/** 危险操作的一行：标题与说明在左，按钮在右（窄屏换行）。 */
function DangerRow({
	title,
	hint,
	children,
}: {
	title: string;
	hint: string;
	children: ReactNode;
}): ReactNode {
	return (
		<div className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2">
			<div className="flex min-w-0 flex-1 basis-60 flex-col gap-0.5">
				<span className="font-medium text-sm">{title}</span>
				<span className="text-muted text-xs">{hint}</span>
			</div>
			{children}
		</div>
	);
}

function DangerCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const navigate = useNavigate();
	const archive = useAsync();
	const del = useAsync();
	const mounted = useRef(false);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	const deleteHint = project.hosted
		? "projectSettings.deleteHintHosted"
		: "projectSettings.deleteHint";
	const setArchived = (archived: boolean) =>
		void archive.run(async () => {
			const next = await unwrap(
				api.PATCH("/api/v1/projects/{id}", {
					params: { path: { id: project.id } },
					body: { archived },
				}),
			);
			// 归档后项目离开未归档列表：先把单取的缓存填上，页面不会在列表刷新期间闪回加载
			qc.setQueryData(qk.project(project.id), next);
			await qc.invalidateQueries({ queryKey: qk.projects });
		});
	return (
		<div data-testid="project-danger">
			<Card title={t("projectSettings.danger")} icon="alert">
				<div className="flex flex-col divide-y divide-border">
					{project.archivedAt ? (
						<DangerRow
							title={t("projectShell.unarchive")}
							hint={t("projectSettings.unarchiveHint")}
						>
							<Button
								size="sm"
								icon="archive"
								pending={archive.busy}
								onClick={() => setArchived(false)}
							>
								{t("projectShell.unarchive")}
							</Button>
						</DangerRow>
					) : (
						<DangerRow
							title={t("projectSettings.archive")}
							hint={t(
								project.hosted
									? "projectSettings.archiveHintHosted"
									: "projectSettings.archiveHint",
							)}
						>
							<Button
								size="sm"
								icon="archive"
								pending={archive.busy}
								onClick={async () => {
									if (
										await confirmAction({
											title: t("projectSettings.archiveConfirm", {
												name: project.name,
											}),
											body: t(
												project.hosted
													? "projectSettings.archiveConfirmBodyHosted"
													: "projectSettings.archiveConfirmBody",
											),
											action: t("common.archive"),
										})
									)
										setArchived(true);
								}}
							>
								{t("common.archive")}
							</Button>
						</DangerRow>
					)}
					<DangerRow title={t("projectSettings.delete")} hint={t(deleteHint)}>
						<Button
							size="sm"
							variant="danger"
							icon="trash"
							pending={del.busy}
							onClick={async () => {
								if (
									!(await confirmAction({
										title: t("projects.deleteConfirm", { name: project.name }),
										body: t(deleteHint),
										action: t("common.delete"),
										danger: true,
									}))
								)
									return;
								const ok = await del.run(async () => {
									await unwrap(
										api.DELETE("/api/v1/projects/{id}", {
											params: { path: { id: project.id } },
										}),
									);
								});
								if (!ok) return;
								// 先离开本页再刷新列表：否则列表刷新后这里会短暂显示「项目不存在」。等结果期间已经走开的不带回来
								if (mounted.current)
									leaveNow(() => void navigate("/projects", { replace: true }));
								void qc.invalidateQueries({ queryKey: qk.projects });
							}}
						>
							{t("common.delete")}
						</Button>
					</DangerRow>
				</div>
				<ErrorText error={archive.error ?? del.error} />
			</Card>
		</div>
	);
}

/** 「仓库镜像」卡：就绪时写镜像大小与同步时间，其余状态同主页仓库行的文字；右侧「立即同步」。 */
function RepoMirrorCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const repo = useRepoStatus(project.id);
	const status = repo.data;
	const action = useRepoSyncAction(project.id, status);
	return (
		<div data-testid="project-repo-mirror">
			<Card title={t("projectRepo.settings.title")} icon="branch">
				<div className="flex flex-wrap items-center gap-x-4 gap-y-2 py-1">
					<span className="min-w-0 flex-1 basis-40 text-muted text-sm">
						{status?.state === "ready" &&
						!status.syncing &&
						status.syncedAt !== undefined ? (
							t("projectRepo.settings.mirror", {
								size: formatBytes(status.sizeBytes ?? 0),
								ago: formatRelative(status.syncedAt),
							})
						) : status ? (
							<RepoSyncText status={status} />
						) : null}
					</span>
					{action.syncable && (
						<Button
							size="sm"
							icon="refresh"
							pending={action.busy}
							onClick={action.sync}
						>
							{t("projectRepo.sync")}
						</Button>
					)}
				</div>
				<LoadError query={repo} />
			</Card>
		</div>
	);
}

/** 仓库地址与「从 GitHub 选择」；托管项目不能改用外部仓库，不显示。 */
function RepoRow({
	project,
	f,
	set,
}: {
	project: Project;
	f: ProjectForm;
	set: SetField;
}): ReactNode {
	const { t } = useTranslation();
	// 绑定停了：说明原因，并要主人明确重选一次才带上新编号
	const paused =
		project.github?.repoId && !project.github.bound
			? project.github.bindStatus
			: undefined;
	return (
		<SettingRow
			title={t("projectSettings.fields.repo")}
			stack
			note={
				paused && (
					<span className="text-warn-ink">
						{paused === "not_found"
							? t("github.project.moved")
							: t(`errors.github_${paused}`)}
					</span>
				)
			}
		>
			<div className="relative flex w-full min-w-0 items-center gap-1 max-sm:flex-wrap sm:w-[27rem] max-sm:[&>button]:-ml-2">
				<TextInput
					className="min-w-0 flex-1 font-mono max-sm:basis-full"
					inputMode="url"
					autoCapitalize="off"
					autoCorrect="off"
					spellCheck={false}
					aria-label={t("projects.repoUrl")}
					placeholder="https://github.com/…"
					value={f.repoUrl ?? ""}
					onChange={(e) => {
						set("repoUrl", e.target.value || undefined);
						if (f.confirmRepoId) set("confirmRepoId", undefined);
					}}
				/>
				<RepoPicker
					onPick={(r) => {
						set("repoUrl", `https://github.com/${r.fullName}`);
						if (paused) set("confirmRepoId", r.id);
						if (!f.baseBranch) set("baseBranch", r.defaultBranch);
					}}
				/>
			</div>
		</SettingRow>
	);
}

const SIGNATURES = ["global", "own"] as const;

/** 介绍框靠 `field-sizing` 随内容长高；不认它的 Safari（26.2 之前）按内容量高。 */
const CSS_GROWS =
	globalThis.CSS?.supports?.("field-sizing", "content") ?? false;

/** 图标在左，名称与介绍在右。 */
function IdentityFields({
	f,
	set,
}: {
	f: ProjectForm;
	set: SetField;
}): ReactNode {
	const { t } = useTranslation();
	const about = useRef<HTMLTextAreaElement>(null);
	useGrowingInput(about, f.description ?? "", CSS_GROWS);
	return (
		<div className="flex items-start gap-2 pb-3">
			<BadgeIconPicker
				hideLabel
				label={t("projects.icon")}
				name={f.name}
				icon={f.icon}
				onChange={(icon) => set("icon", icon)}
			/>
			<div className="flex min-w-0 flex-1 flex-col gap-2">
				<TextInput
					required
					className="h-10! font-semibold text-md!"
					aria-label={t("projects.name")}
					value={f.name}
					onChange={(e) => set("name", e.target.value)}
				/>
				<TextArea
					ref={about}
					mono={false}
					rows={1}
					maxLength={200}
					className="field-sizing-content resize-none"
					aria-label={t("projectSettings.fields.description")}
					placeholder={t("projectSettings.fields.descriptionHint")}
					value={f.description ?? ""}
					// 介绍是一段话：回车和单行输入框一样提交，粘进来的换行变成空格
					onKeyDown={(e) => {
						if (e.key !== "Enter" || isImeKeyEvent(e.nativeEvent)) return;
						e.preventDefault();
						e.currentTarget.form?.requestSubmit();
					}}
					onChange={(e) =>
						set(
							"description",
							e.target.value.replace(/\s*\n\s*/g, " ") || undefined,
						)
					}
				/>
			</div>
		</div>
	);
}

function GeneralCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	const form = useProjectForm(project);
	const { value: f, set } = form;
	// 主人点过「单独设」还没填：没有值也先展开；没点过就看有没有设过，别处改了跟着变
	const [opened, setOpened] = useState(false);
	const own = opened || !!f.gitAuthorName || !!f.gitAuthorEmail;
	const half = own && !(f.gitAuthorName?.trim() && f.gitAuthorEmail?.trim());
	const setGit = (k: "gitAuthorName" | "gitAuthorEmail", v: string) => {
		// 删空了再填也不收起来
		setOpened(true);
		set(k, v || undefined);
	};
	return (
		<Card title={t("projectSettings.general")} icon="settings">
			<ProjectSectionForm
				section="overview"
				project={project}
				form={form}
				blocked={
					!f.name.trim()
						? t("projectSettings.fields.nameRequired")
						: half
							? t("projectSettings.fields.signaturePair")
							: undefined
				}
				onSettled={() => setOpened(false)}
			>
				<IdentityFields f={f} set={set} />
				<div className="flex flex-col border-border border-t">
					{!f.hosted && <RepoRow project={project} f={f} set={set} />}
					<SettingRow title={t("projects.baseBranch")}>
						<TextInput
							className="w-36 font-mono sm:w-52"
							autoCapitalize="off"
							autoCorrect="off"
							spellCheck={false}
							aria-label={t("projects.baseBranch")}
							placeholder="main"
							value={f.baseBranch ?? ""}
							onChange={(e) => set("baseBranch", e.target.value || undefined)}
						/>
					</SettingRow>
					<SettingRow title={t("projectSettings.fields.signature")}>
						<Segmented
							label={t("projectSettings.fields.signature")}
							attr="data-signature"
							value={own ? "own" : "global"}
							options={SIGNATURES}
							onChange={(v) => {
								setOpened(v === "own");
								if (v === "own") return;
								set("gitAuthorName", undefined);
								set("gitAuthorEmail", undefined);
							}}
							text={(v) =>
								t(
									v === "own"
										? "projectSettings.fields.signatureOwn"
										: "projectSettings.fields.followGlobal",
								)
							}
						/>
					</SettingRow>
				</div>
				{own && (
					<div className="grid gap-2 pb-2 sm:grid-cols-2">
						<TextInput
							autoComplete="off"
							aria-label={t("projectSettings.fields.gitName")}
							placeholder={t("projectSettings.fields.gitName")}
							value={f.gitAuthorName ?? ""}
							onChange={(e) => setGit("gitAuthorName", e.target.value)}
						/>
						<TextInput
							type="email"
							autoComplete="off"
							aria-label={t("projectSettings.fields.gitEmail")}
							placeholder={t("projectSettings.fields.gitEmail")}
							value={f.gitAuthorEmail ?? ""}
							onChange={(e) => setGit("gitAuthorEmail", e.target.value)}
						/>
					</div>
				)}
			</ProjectSectionForm>
		</Card>
	);
}

export function OverviewTab({ project }: { project: Project }): ReactNode {
	return (
		<>
			<GeneralCard project={project} />
			{project.repoUrl ? (
				!project.github?.repoId || project.github.bound ? (
					<RepoMirrorCard project={project} />
				) : null
			) : (
				<HostedRepoCard project={project} />
			)}
			<DangerCard key={project.id} project={project} />
		</>
	);
}
