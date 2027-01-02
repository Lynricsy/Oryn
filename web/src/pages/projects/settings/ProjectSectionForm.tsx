/** 项目设置「概览」「环境」共用的表单：字段与换算在 `project-form.ts`，只 PATCH 改过的字段。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../../api/client";
import { useBrowserProfiles } from "../../../api/queries";
import { type FieldEdits, useFieldEdits } from "../../../lib/field-edits";
import {
	FIELD_GROUPS,
	FIELD_LABEL,
	formOf,
	type ProjectForm,
	type ProjectSection,
	patchBody,
	ROW_LABEL,
} from "../project-form";
import { ProjectEditForm } from "./ProjectEditForm";

export const useProjectForm = (project: Project): FieldEdits<ProjectForm> =>
	useFieldEdits(formOf(project), FIELD_GROUPS);

function ProfileName({ id }: { id: string }): ReactNode {
	return (
		useBrowserProfiles().data?.profiles.find((p) => p.id === id)?.name ?? id
	);
}

export function ProjectSectionForm({
	section,
	project,
	form,
	blocked,
	onSettled,
	children,
}: {
	section: ProjectSection;
	project: Project;
	form: FieldEdits<ProjectForm>;
	/** 填得不对、不能保存的原因 */
	blocked?: string | undefined;
	/** 还原了，或存成了：表单外的界面状态也回到跟着服务端值走 */
	onSettled?: () => void;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<ProjectEditForm
			project={project}
			form={form}
			formOf={formOf}
			body={(next) => patchBody(section, next, form.edits)}
			rowLabel={(k) => t(ROW_LABEL[k] ?? "projects.name")}
			fieldLabel={(k) => t(FIELD_LABEL[k] ?? "projects.name")}
			show={(k, v) =>
				k === "defaultBrowserProfileId" && typeof v === "string" ? (
					<ProfileName id={v} />
				) : undefined
			}
			blocked={blocked}
			onSettled={onSettled}
		>
			{children}
		</ProjectEditForm>
	);
}
