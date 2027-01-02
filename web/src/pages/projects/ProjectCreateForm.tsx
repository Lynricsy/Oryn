/**
 * 新建项目的表单（`/projects/new` 与首页的新建对话框）：名称、仓库来源（已有仓库 / 空白仓库（Oryn 托管）/ 不带仓库）、图标、
 * 描述、仓库地址（可从 GitHub 选择）、基线分支；发 POST，只带填了的字段，其余由服务端补默认值。
 */

import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Project, unwrap } from "../../api/client";
import { qk } from "../../api/queries";
import { BadgeIconPicker } from "../../components/settings/BadgeIconPicker";
import { useAsync } from "../../components/settings/useAsync";
import {
	Button,
	ErrorText,
	Field,
	TextInput,
} from "../../components/ui/primitives";
import { segmentClass } from "../../components/ui/Segmented";
import { useFieldEdits } from "../../lib/field-edits";
import { leaveNow, useUnsaved } from "../../lib/leave-page";
import type { ProjectForm } from "./project-form";
import { RepoPicker } from "./RepoPicker";

const EMPTY_PROJECT: ProjectForm = { name: "", shallowClone: false };

/** 仓库来源（M24 阶段 ③）：已有仓库（填地址）/ 空白仓库（Oryn 托管）/ 不带仓库。 */
type RepoSource = "existing" | "hosted" | "none";
const REPO_SOURCES: readonly RepoSource[] = ["existing", "hosted", "none"];

/** 去掉空白后为空的字段视为未填。 */
const filled = (v: string | undefined): v is string => !!v?.trim();

/** 托管来源加 `hosted: true` 且不带仓库地址；不带仓库时仓库地址与基线分支都不发。图标留空以后自动采用。 */
function createBody(f: ProjectForm, source: RepoSource): ProjectForm {
	const body: ProjectForm = { name: f.name, shallowClone: false };
	if (filled(f.icon)) body.icon = f.icon;
	if (filled(f.description)) body.description = f.description;
	if (source === "hosted") body.hosted = true;
	if (source === "existing" && filled(f.repoUrl)) body.repoUrl = f.repoUrl;
	if (source !== "none" && filled(f.baseBranch)) body.baseBranch = f.baseBranch;
	return body;
}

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
		<div className="flex flex-col gap-1.5">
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
						className={segmentClass(value === s)}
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

export function ProjectCreateForm({
	frame,
	onSaved,
	onCancel,
}: {
	/** 放在对话框里：表单当正文、按钮当底栏，离开由对话框自己拦 */
	frame?: (form: ReactNode, footer: ReactNode) => ReactNode;
	onSaved: (project: Project) => void;
	onCancel: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const form = useFieldEdits(EMPTY_PROJECT);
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
	const [source, setSource] = useState<RepoSource>("existing");
	const formId = useId();
	const submit = (
		<Button
			type="submit"
			form={formId}
			variant="primary"
			busy={save.busy}
			disabled={!f.name.trim()}
		>
			{t("common.create")}
		</Button>
	);
	const cancel = (
		<Button onClick={() => leaveNow(onCancel)}>{t("common.cancel")}</Button>
	);
	const body = (
		<form
			id={formId}
			data-draft-kept={frame ? undefined : ""}
			onSubmit={async (e) => {
				e.preventDefault();
				let saved: Project | undefined;
				const ok = await save.run(async () => {
					saved = await unwrap(
						api.POST("/api/v1/projects", { body: createBody(f, source) }),
					);
					await qc.invalidateQueries({ queryKey: qk.projects });
				});
				const next = saved;
				// 等应答时已经离开这一页：不再把人拉到新项目去，那边可能正写着别的
				if (ok && next && mounted.current) leaveNow(() => onSaved(next));
			}}
		>
			{/* 新建成功后就去新项目：等应答时再写的字无处可存，先不让写 */}
			<fieldset
				disabled={save.busy}
				className="m-0 flex min-w-0 flex-col gap-3 p-0"
			>
				<Field label={t("projects.name")}>
					<TextInput
						required
						value={f.name}
						onChange={(e) => set("name", e.target.value)}
					/>
				</Field>
				<Field label={t("projects.description")}>
					<TextInput
						maxLength={200}
						value={f.description ?? ""}
						onChange={(e) => set("description", e.target.value || undefined)}
					/>
				</Field>
				<BadgeIconPicker
					label={t("projects.icon")}
					name={f.name}
					icon={f.icon}
					onChange={(icon) => set("icon", icon)}
				/>
				<RepoSourcePicker
					value={source}
					onChange={(s) => {
						setSource(s);
						set("repoUrl", undefined);
					}}
				/>
				{source === "existing" && (
					<Field label={t("projects.repoUrl")}>
						<div className="relative flex items-center gap-2">
							<TextInput
								className="min-w-0 flex-1"
								// 同一个 label 里还有「从 GitHub 选择」按钮：名字只取字段名
								aria-label={t("projects.repoUrl")}
								placeholder="https://github.com/…"
								value={f.repoUrl ?? ""}
								onChange={(e) => set("repoUrl", e.target.value || undefined)}
							/>
							<RepoPicker
								onPick={(r) => {
									set("repoUrl", `https://github.com/${r.fullName}`);
									if (!f.baseBranch) set("baseBranch", r.defaultBranch);
								}}
							/>
						</div>
					</Field>
				)}
				{source !== "none" && (
					<div className="sm:w-1/2">
						<Field label={t("projects.baseBranch")}>
							<TextInput
								placeholder="main"
								value={f.baseBranch ?? ""}
								onChange={(e) => set("baseBranch", e.target.value || undefined)}
							/>
						</Field>
					</div>
				)}
			</fieldset>
			{!frame && (
				<div className="flex gap-2 pt-3">
					{submit}
					{cancel}
				</div>
			)}
			<ErrorText error={save.error} />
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
