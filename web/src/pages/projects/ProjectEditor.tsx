/**
 * 项目表单（M24 起按 `section` 拆开）：
 * - `create`（新建页）：名称、仓库来源（已有仓库 / 空白仓库（Oryn 托管）/ 不带仓库）、图标、描述、仓库地址（可从 GitHub
 *   选择）、基线分支；发 POST，只带填了的字段，其余由服务端补默认值；
 * - `overview`（设置「概览」）：同上（没有来源选择；托管项目不显示仓库地址），另有 git 提交身份覆盖；
 * - `environment`（设置「环境」）：默认 provider / orb 类型 / 浏览器 Profile、浅克隆、快照与预热、setup / resume 脚本与「仓库内脚本：有 / 无」。
 * 编辑发 PATCH，只带本分组里改过的字段（空串 = 清除）；没动过的跟着服务端值走，同一字段别处也改了就先让主人选（`lib/field-edits.ts`）。
 */
import { useQueryClient } from "@tanstack/react-query";
import type { ParseKeys } from "i18next";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Project, type Schemas, unwrap } from "../../api/client";
import { qk, useBrowserProfiles, useProviders } from "../../api/queries";
import { BadgeIconPicker } from "../../components/settings/BadgeIconPicker";
import { FieldConflicts } from "../../components/settings/FieldConflicts";
import { useAsync } from "../../components/settings/useAsync";
import { typeHasDocker } from "../../components/ui/OrbBadges";
import {
	Button,
	ErrorText,
	Field,
	Select,
	TextArea,
	TextInput,
	Toggle,
	tabClass,
} from "../../components/ui/primitives";
import { LoadError } from "../../components/ui/QueryState";
import type { SetupRun } from "../../lib/env-banner";
import { type Edits, useFieldEdits } from "../../lib/field-edits";
import { leaveNow, useUnsaved } from "../../lib/leave-page";
import { SnapshotsToggle, WarmOrbsStepper } from "./ProjectAccel";
import { KeepUnpushedToggle } from "./ProjectKeptCode";
import { RepoPicker } from "./RepoPicker";
import { saveProject } from "./save-project";

export type ProjectForm = Schemas["ProjectCreate"] &
	Pick<Schemas["ProjectPatch"], "keepUnpushed" | "confirmRepoId">;

/** 表单分组：新建页、设置「概览」、设置「环境」。 */
export type ProjectSection = "create" | "overview" | "environment";

export const EMPTY_PROJECT: ProjectForm = { name: "", shallowClone: false };

/** 新建页的仓库来源（M24 阶段 ③）：已有仓库（填地址）/ 空白仓库（Oryn 托管）/ 不带仓库。 */
export type RepoSource = "existing" | "hosted" | "none";
const REPO_SOURCES: readonly RepoSource[] = ["existing", "hosted", "none"];

export function formOf(p: Project): ProjectForm {
	return {
		name: p.name,
		description: p.description,
		repoUrl: p.repoUrl,
		baseBranch: p.baseBranch,
		defaultProvider: p.defaultProvider,
		defaultOrbType: p.defaultOrbType,
		setupScript: p.setupScript,
		resumeScript: p.resumeScript,
		shallowClone: p.shallowClone,
		icon: p.icon,
		gitAuthorName: p.gitAuthorName,
		gitAuthorEmail: p.gitAuthorEmail,
		defaultBrowserProfileId: p.defaultBrowserProfileId,
		snapshots: p.snapshots,
		keepUnpushed: p.keepUnpushed,
		warmOrbs: p.warmOrbs,
		hosted: p.hosted,
	};
}

/** 去掉空白后为空的字段视为未填。 */
const filled = (v: string | undefined): v is string => !!v?.trim();

/**
 * 新建：名称与浅克隆必填，其余只带填了的（服务端补默认值，图标留空以后自动采用）。
 * 托管来源加 `hosted: true` 且不带仓库地址；不带仓库时仓库地址与基线分支都不发。
 */
function createBody(f: ProjectForm, source: RepoSource): ProjectForm {
	const body: ProjectForm = { name: f.name, shallowClone: false };
	if (filled(f.icon)) body.icon = f.icon;
	if (filled(f.description)) body.description = f.description;
	if (source === "hosted") body.hosted = true;
	if (source === "existing" && filled(f.repoUrl)) body.repoUrl = f.repoUrl;
	if (source !== "none" && filled(f.baseBranch)) body.baseBranch = f.baseBranch;
	return body;
}

/** 本分组全部字段的 PATCH 值，未填一律是空串（清除）。 */
function sectionBody(
	section: Exclude<ProjectSection, "create">,
	f: ProjectForm,
): Schemas["ProjectPatch"] {
	if (section === "overview")
		return {
			name: f.name,
			description: f.description ?? "",
			// 托管项目不能改用外部仓库地址：不发 repoUrl
			...(f.hosted
				? {}
				: { repoUrl: f.repoUrl ?? "", confirmRepoId: f.confirmRepoId }),
			baseBranch: f.baseBranch ?? "",
			// 空串 = 清除，回到自动采用
			icon: f.icon ?? "",
			gitAuthorName: f.gitAuthorName ?? "",
			gitAuthorEmail: f.gitAuthorEmail ?? "",
		};
	return {
		defaultProvider: f.defaultProvider ?? "",
		defaultOrbType: f.defaultOrbType ?? "",
		// 空串 = 清除默认 Profile
		defaultBrowserProfileId: f.defaultBrowserProfileId ?? "",
		setupScript: f.setupScript ?? "",
		resumeScript: f.resumeScript ?? "",
		shallowClone: f.shallowClone,
		snapshots: f.snapshots ?? true,
		keepUnpushed: f.keepUnpushed ?? true,
		warmOrbs: f.warmOrbs ?? 0,
	};
}

/** 编辑：只发改过的字段。没动过的不能带上，表单里的旧值会盖掉别处刚改的。 */
function patchBody(
	section: Exclude<ProjectSection, "create">,
	f: ProjectForm,
	edits: Edits<ProjectForm>,
): Schemas["ProjectPatch"] {
	return Object.fromEntries(
		Object.entries(sectionBody(section, f)).filter(([k]) => k in edits),
	);
}

/** 联动的字段：规格属于 provider；提交者名字与邮箱须一起给。 */
const FIELD_GROUPS = [
	["repoUrl", "confirmRepoId"],
	["defaultProvider", "defaultOrbType"],
	["gitAuthorName", "gitAuthorEmail"],
] as const;

const FIELD_LABEL: Partial<Record<keyof ProjectForm, ParseKeys>> = {
	name: "projects.name",
	description: "projects.description",
	repoUrl: "projects.repoUrl",
	baseBranch: "projects.baseBranch",
	icon: "projects.icon",
	gitAuthorName: "projects.gitAuthorName",
	gitAuthorEmail: "projects.gitAuthorEmail",
	defaultProvider: "projects.defaultProvider",
	defaultOrbType: "projects.defaultOrbType",
	defaultBrowserProfileId: "projects.defaultBrowserProfile",
	setupScript: "projects.setupScript",
	resumeScript: "projects.resumeScript",
	shallowClone: "projects.shallowClone",
	snapshots: "accel.snapshotsToggle",
	keepUnpushed: "keptCode.toggle",
	warmOrbs: "accel.warmOrbs",
};

/** 「仓库内脚本：有 / 无」：取自该项目最近一次 setup 运行；无记录时为「未知」。 */
export function RepoScriptText({
	run,
}: {
	run: SetupRun | undefined;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{t("env.repoScript", {
				value: run
					? t(run.hasRepoScript ? "env.repoScriptYes" : "env.repoScriptNo")
					: t("env.repoScriptUnknown"),
			})}
		</>
	);
}

type SetField = <K extends keyof ProjectForm>(k: K, v: ProjectForm[K]) => void;

/** 新建页的仓库来源分段按钮（M24 阶段 ③）；切换时由调用方清掉已填的仓库地址。 */
function RepoSourcePicker({
	value,
	onChange,
}: {
	value: RepoSource;
	onChange: (s: RepoSource) => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<div className="flex flex-col gap-1.5 sm:col-span-2">
			<span className="font-[550] text-[13px] text-fg">
				{t("hostedRepo.source.label")}
			</span>
			{/* biome-ignore lint/a11y/useSemanticElements: 分段按钮（aria-pressed），不是表单字段集 */}
			<div
				role="group"
				aria-label={t("hostedRepo.source.label")}
				data-testid="repo-source"
				className="flex w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-full bg-inset p-0.5"
			>
				{REPO_SOURCES.map((s) => (
					<button
						key={s}
						type="button"
						data-source={s}
						aria-pressed={value === s}
						onClick={() => onChange(s)}
						className={`${tabClass(value === s)} h-6 ${value === s ? "bg-panel shadow-xs" : ""}`}
					>
						{t(`hostedRepo.source.${s}`)}
					</button>
				))}
			</div>
			{value === "hosted" && (
				<p className="text-faint text-xs">
					{t("hostedRepo.source.hostedHint")}
				</p>
			)}
		</div>
	);
}

/**
 * 新建与「概览」共用的字段：名称、描述、图标，然后是仓库一组：（新建页）仓库来源、仓库地址（独占一行，行尾「从 GitHub 选择」）、
 * 紧随其后的基线分支。托管来源 / 托管项目不显示仓库地址；「不带仓库」连基线分支也不显示。
 */
function GeneralFields({
	f,
	set,
	source,
	onSource,
	paused,
}: {
	f: ProjectForm;
	set: SetField;
	paused?: Schemas["ProjectGitHub"]["bindStatus"];
	/** 只有新建页给：仓库来源；缺省按项目是否托管判断 */
	source?: RepoSource;
	onSource?: (s: RepoSource) => void;
}): ReactNode {
	const { t } = useTranslation();
	const src: RepoSource = source ?? (f.hosted ? "hosted" : "existing");
	return (
		<>
			<div className="sm:col-span-2">
				<Field label={t("projects.name")}>
					<TextInput
						required
						value={f.name}
						onChange={(e) => set("name", e.target.value)}
					/>
				</Field>
			</div>
			<div className="sm:col-span-2">
				<Field label={t("projects.description")}>
					<TextInput
						maxLength={200}
						value={f.description ?? ""}
						onChange={(e) => set("description", e.target.value || undefined)}
					/>
				</Field>
			</div>
			<div className="sm:col-span-2">
				<BadgeIconPicker
					label={t("projects.icon")}
					name={f.name}
					icon={f.icon}
					onChange={(icon) => set("icon", icon)}
				/>
			</div>
			{source && onSource && (
				<RepoSourcePicker value={source} onChange={onSource} />
			)}
			{src === "existing" && (
				<div className="sm:col-span-2">
					<Field
						label={t("projects.repoUrl")}
						hint={
							paused && (
								<span className="text-warn">
									{paused === "not_found"
										? t("github.project.moved")
										: t(`errors.github_${paused}`)}
								</span>
							)
						}
					>
						<div className="relative flex items-center gap-2">
							<TextInput
								className="min-w-0 flex-1"
								// 同一个 label 里还有「从 GitHub 选择」按钮：名字只取字段名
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
					</Field>
				</div>
			)}
			{src !== "none" && (
				<Field label={t("projects.baseBranch")}>
					<TextInput
						placeholder="main"
						value={f.baseBranch ?? ""}
						onChange={(e) => set("baseBranch", e.target.value || undefined)}
					/>
				</Field>
			)}
		</>
	);
}

/** 「概览」另有的 git 提交身份覆盖（须两项同时填写或同时留空）。 */
function GitIdentityFields({
	f,
	set,
	pairOk,
}: {
	f: ProjectForm;
	set: SetField;
	pairOk: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			{/* 名字与邮箱另起一行并排（基线分支只占左半行） */}
			<div className="sm:col-start-1">
				<Field label={t("projects.gitAuthorName")}>
					<TextInput
						autoComplete="off"
						value={f.gitAuthorName ?? ""}
						onChange={(e) => set("gitAuthorName", e.target.value || undefined)}
					/>
				</Field>
			</div>
			<Field label={t("projects.gitAuthorEmail")}>
				<TextInput
					type="email"
					autoComplete="off"
					value={f.gitAuthorEmail ?? ""}
					onChange={(e) => set("gitAuthorEmail", e.target.value || undefined)}
				/>
			</Field>
			<p
				className={`text-xs sm:col-span-2 ${pairOk ? "text-muted" : "text-err"}`}
			>
				{pairOk ? t("projects.gitHint") : t("projects.gitPairError")}
			</p>
		</>
	);
}

/** 「环境」：默认 provider / orb 类型 / 浏览器 Profile、浅克隆、快照与预热、脚本。 */
function EnvironmentFields({
	projectId,
	f,
	set,
	lastSetup,
}: {
	projectId?: string;
	f: ProjectForm;
	set: SetField;
	lastSetup?: SetupRun;
}): ReactNode {
	const { t } = useTranslation();
	const providers = useProviders();
	const profiles = useBrowserProfiles();
	const provider = providers.data?.providers.find(
		(p) => p.name === f.defaultProvider,
	);
	return (
		<>
			<Field label={t("projects.defaultProvider")}>
				<Select
					value={f.defaultProvider ?? ""}
					onChange={(v) => {
						set("defaultProvider", v || undefined);
						// 新 provider 没有当前规格时回到继承，免得存下「B + 只有 A 才有的规格」
						const next = providers.data?.providers.find((p) => p.name === v);
						if (
							f.defaultOrbType &&
							!next?.orbTypes.some((ot) => ot.name === f.defaultOrbType)
						)
							set("defaultOrbType", undefined);
					}}
					options={[
						{ value: "", label: t("projects.inherit") },
						...(providers.data?.providers ?? []).map((p) => ({
							value: p.name,
							label: p.name,
						})),
					]}
				/>
			</Field>
			<Field label={t("projects.defaultOrbType")}>
				<Select
					value={f.defaultOrbType ?? ""}
					onChange={(v) => set("defaultOrbType", v || undefined)}
					options={[
						{ value: "", label: t("projects.inherit") },
						...(provider?.orbTypes ?? []).map((ot) => ({
							value: ot.name,
							label: ot.name,
							hint: typeHasDocker(ot) ? t("accel.docker") : undefined,
						})),
					]}
				/>
			</Field>
			<Field
				label={t("projects.defaultBrowserProfile")}
				hint={t("projects.defaultBrowserProfileHint")}
			>
				<Select
					value={f.defaultBrowserProfileId ?? ""}
					onChange={(v) => set("defaultBrowserProfileId", v || undefined)}
					options={[
						{ value: "", label: t("common.none") },
						...(profiles.data?.profiles ?? []).map((p) => ({
							value: p.id,
							label: p.name,
						})),
					]}
				/>
			</Field>
			{(providers.error || profiles.error) && (
				<div className="flex flex-col gap-2 sm:col-span-2">
					<LoadError query={providers} />
					<LoadError query={profiles} />
				</div>
			)}
			<div className="flex items-end">
				<Toggle
					checked={f.shallowClone}
					onChange={(v) => set("shallowClone", v)}
					label={t("projects.shallowClone")}
				/>
			</div>
			{projectId && (
				<div className="sm:col-span-2">
					<KeepUnpushedToggle
						projectId={projectId}
						checked={f.keepUnpushed ?? true}
						onChange={(v) => set("keepUnpushed", v)}
					/>
				</div>
			)}
			<div className="sm:col-span-2">
				<SnapshotsToggle
					checked={f.snapshots ?? true}
					onChange={(v) => set("snapshots", v)}
				/>
			</div>
			<div className="sm:col-span-2">
				<WarmOrbsStepper
					value={f.warmOrbs ?? 0}
					onChange={(v) => set("warmOrbs", v)}
				/>
			</div>
			<div className="sm:col-span-2">
				<Field label={t("projects.setupScript")} hint={t("projects.setupHint")}>
					<TextArea
						rows={4}
						value={f.setupScript ?? ""}
						onChange={(e) => set("setupScript", e.target.value || undefined)}
					/>
				</Field>
			</div>
			<p className="text-muted text-xs sm:col-span-2">
				<RepoScriptText run={lastSetup} />
			</p>
			<div className="sm:col-span-2">
				<Field label={t("projects.resumeScript")}>
					<TextArea
						rows={3}
						value={f.resumeScript ?? ""}
						onChange={(e) => set("resumeScript", e.target.value || undefined)}
					/>
				</Field>
			</div>
		</>
	);
}

function ProfileName({ id }: { id: string }): ReactNode {
	return (
		useBrowserProfiles().data?.profiles.find((p) => p.id === id)?.name ?? id
	);
}

export function ProjectEditor({
	section,
	project,
	lastSetup,
	frame,
	onSaved,
	onCancel,
}: {
	section: ProjectSection;
	/** 编辑的项目（`create` 以外必填） */
	project?: Project;
	/** 「环境」分组的「仓库内脚本：有 / 无」 */
	lastSetup?: SetupRun;
	/** 放在对话框里：表单当正文、按钮当底栏，离开由对话框自己拦 */
	frame?: (form: ReactNode, footer: ReactNode) => ReactNode;
	onSaved: (project: Project) => void;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const form = useFieldEdits(
		project ? formOf(project) : EMPTY_PROJECT,
		FIELD_GROUPS,
	);
	const { value: f, set } = form;
	useUnsaved(!frame && form.dirty);
	const save = useAsync();
	const mounted = useRef(false);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	// 新建页的仓库来源；切换时清掉已填的仓库地址
	const [source, setSource] = useState<RepoSource>("existing");
	const pickSource = (s: RepoSource) => {
		setSource(s);
		set("repoUrl", undefined);
	};
	// 身份覆盖须两项同时填写或同时留空（服务端同样校验）。
	const gitPairOk =
		section !== "overview" ||
		!f.gitAuthorName?.trim() === !f.gitAuthorEmail?.trim();
	const nameOk = section === "environment" || !!f.name.trim();
	const formId = useId();
	const submit = (
		<Button
			type="submit"
			form={formId}
			variant="primary"
			busy={save.busy}
			disabled={!nameOk || !gitPairOk || form.conflicts.length > 0}
		>
			{section === "create" ? t("common.create") : t("common.save")}
		</Button>
	);
	const cancel = (
		<Button onClick={() => leaveNow(onCancel)}>{t("common.cancel")}</Button>
	);
	const body = (
		<form
			id={formId}
			className="grid gap-3 sm:grid-cols-2"
			data-draft-kept={frame ? undefined : ""}
			onSubmit={async (e) => {
				e.preventDefault();
				let saved: Project | undefined;
				const ok = await save.run(async () => {
					if (section === "create")
						saved = await unwrap(
							api.POST("/api/v1/projects", { body: createBody(f, source) }),
						);
					else {
						if (!project) throw new Error("ProjectEditor: 编辑需要项目");
						saved = await saveProject(project, form, formOf, (next) =>
							patchBody(section, next, form.edits),
						);
					}
					await qc.invalidateQueries({ queryKey: qk.projects });
				});
				const next = saved;
				// 等应答时已经离开这一页：不再把人拉到新项目去，那边可能正写着别的
				if (ok && next && mounted.current) leaveNow(() => onSaved(next));
			}}
		>
			{/* 新建成功后就去新项目：等应答时再写的字无处可存，先不让写 */}
			<fieldset
				disabled={section === "create" && save.busy}
				className="contents"
			>
				{section === "environment" ? (
					<EnvironmentFields
						projectId={project?.id}
						f={f}
						set={set}
						lastSetup={lastSetup}
					/>
				) : (
					<GeneralFields
						f={f}
						set={set}
						paused={
							project?.github?.repoId && !project.github.bound
								? project.github.bindStatus
								: undefined
						}
						{...(section === "create" ? { source, onSource: pickSource } : {})}
					/>
				)}
				{section === "overview" && (
					<GitIdentityFields f={f} set={set} pairOk={gitPairOk} />
				)}
				{form.conflicts.length > 0 && (
					<div className="sm:col-span-2">
						<FieldConflicts
							form={form}
							label={(k) => t(FIELD_LABEL[k] ?? "projects.name")}
							show={(k, v) =>
								k === "defaultBrowserProfileId" && typeof v === "string" ? (
									<ProfileName id={v} />
								) : undefined
							}
						/>
					</div>
				)}
			</fieldset>
			{!frame && (
				<div className="flex gap-2 sm:col-span-2">
					{submit}
					{cancel}
				</div>
			)}
			{!!save.error && (
				<div className="sm:col-span-2">
					<ErrorText error={save.error} />
				</div>
			)}
		</form>
	);
	return frame
		? frame(
				body,
				<>
					{cancel}
					{submit}
				</>,
			)
		: body;
}
