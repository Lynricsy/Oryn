/**
 * 项目设置「概览」「环境」共用的表单外壳：改过才出现保存条（写明改了哪几项），只 PATCH 改过的字段；
 * 没动过的跟着服务端值走，同一字段别处也改了就先让主人选（`lib/field-edits.ts`）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../../api/client";
import { qk, useBrowserProfiles } from "../../../api/queries";
import { FieldConflicts } from "../../../components/settings/FieldConflicts";
import { SAVE_BAR_ROOM, SaveBar } from "../../../components/settings/SaveBar";
import { useAsync } from "../../../components/settings/useAsync";
import {
	changedFields,
	type FieldEdits,
	useFieldEdits,
} from "../../../lib/field-edits";
import { useUnsaved } from "../../../lib/leave-page";
import { useKeyboardReveal } from "../../../lib/use-keyboard-reveal";
import {
	FIELD_GROUPS,
	FIELD_LABEL,
	formOf,
	type ProjectForm,
	type ProjectSection,
	patchBody,
	ROW_LABEL,
} from "../project-form";
import { saveProject } from "../save-project";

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
	const qc = useQueryClient();
	const { dirty } = form;
	const save = useAsync();
	const { clear } = save;
	useUnsaved(dirty);
	const ref = useRef<HTMLFormElement>(null);
	useKeyboardReveal(ref);
	// 没有要存的了，上一次没存成的原因也不用留着
	useEffect(() => {
		if (!dirty) clear();
	}, [dirty, clear]);
	const rows = new Set(
		changedFields(form.server, form.edits).map((k) =>
			t(ROW_LABEL[k] ?? "projects.name"),
		),
	);
	return (
		<form
			ref={ref}
			data-draft-kept=""
			className={SAVE_BAR_ROOM}
			onSubmit={(e) => {
				e.preventDefault();
				if (!dirty || blocked || save.busy || form.conflicts.length > 0) return;
				void save.run(async () => {
					const saved = await saveProject(project, form, formOf, (next) =>
						patchBody(section, next, form.edits),
					);
					if (saved) onSettled?.();
					await qc.invalidateQueries({ queryKey: qk.projects });
				});
			}}
		>
			{children}
			{form.conflicts.length > 0 && (
				<div className="pt-2">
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
			<SaveBar
				open={dirty}
				changes={[...rows]}
				blocked={blocked}
				disabled={form.conflicts.length > 0}
				busy={save.busy}
				error={save.error}
				onReset={() => {
					form.reset();
					onSettled?.();
				}}
			/>
		</form>
	);
}
