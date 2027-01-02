/** 项目表单的字段：服务端项目与表单值的换算、各页保存时发哪些字段、字段的名字。界面见 `ProjectCreateForm` 与 `settings/`。 */
import type { ParseKeys } from "i18next";
import type { Project, Schemas } from "../../api/client";
import type { Edits } from "../../lib/field-edits";

export type ProjectForm = Schemas["ProjectCreate"] &
	Pick<Schemas["ProjectPatch"], "keepUnpushed" | "confirmRepoId">;

/** 设置里用这份表单的两页。 */
export type ProjectSection = "overview" | "environment";

export type SetField = <K extends keyof ProjectForm>(
	k: K,
	v: ProjectForm[K],
) => void;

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

/** 这一页全部字段的 PATCH 值，未填一律是空串（清除）。 */
function sectionBody(
	section: ProjectSection,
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

/** 只发改过的字段。没动过的不能带上，表单里的旧值会盖掉别处刚改的。 */
export function patchBody(
	section: ProjectSection,
	f: ProjectForm,
	edits: Edits<ProjectForm>,
): Schemas["ProjectPatch"] {
	return Object.fromEntries(
		Object.entries(sectionBody(section, f)).filter(([k]) => k in edits),
	);
}

/** 联动的字段：规格属于 provider；提交者名字与邮箱须一起给。 */
export const FIELD_GROUPS = [
	["repoUrl", "confirmRepoId"],
	["defaultProvider", "defaultOrbType"],
	["gitAuthorName", "gitAuthorEmail"],
] as const;

/** 字段所在那一行的名字（保存条里列的）；几个字段同一行的只列一次。 */
export const ROW_LABEL: Partial<Record<keyof ProjectForm, ParseKeys>> = {
	name: "projects.name",
	description: "projectSettings.fields.description",
	icon: "projects.icon",
	repoUrl: "projectSettings.fields.repo",
	confirmRepoId: "projectSettings.fields.repo",
	baseBranch: "projects.baseBranch",
	gitAuthorName: "projectSettings.fields.signature",
	gitAuthorEmail: "projectSettings.fields.signature",
	defaultProvider: "projectSettings.fields.where",
	defaultOrbType: "projectSettings.fields.where",
	defaultBrowserProfileId: "projectSettings.fields.profile",
	snapshots: "projectSettings.fields.fromSnapshot",
	warmOrbs: "projectSettings.fields.warm",
	shallowClone: "projects.shallowClone",
	keepUnpushed: "keptCode.toggle",
	setupScript: "projects.setupScript",
	resumeScript: "projects.resumeScript",
};

/** 单个字段的名字（两边都改了要选时用）；没列的同 {@link ROW_LABEL}。 */
export const FIELD_LABEL: Partial<Record<keyof ProjectForm, ParseKeys>> = {
	...ROW_LABEL,
	gitAuthorName: "projectSettings.fields.gitName",
	gitAuthorEmail: "projectSettings.fields.gitEmail",
	defaultProvider: "projectSettings.fields.provider",
	defaultOrbType: "projectSettings.fields.orbType",
};
