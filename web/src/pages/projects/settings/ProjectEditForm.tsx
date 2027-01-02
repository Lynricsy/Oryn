/**
 * 项目设置里要手动保存的表单：改过才出现保存条（写明改了哪几项），只记改过的字段；
 * 没动过的跟着服务端值走，同一字段别处也改了就先让主人选（`lib/field-edits.ts`）。
 */
import { useQueryClient } from "@tanstack/react-query";
import { type ReactNode, useEffect, useRef } from "react";
import type { Project, Schemas } from "../../../api/client";
import { qk } from "../../../api/queries";
import { FieldConflicts } from "../../../components/settings/FieldConflicts";
import { SAVE_BAR_ROOM, SaveBar } from "../../../components/settings/SaveBar";
import { useAsync } from "../../../components/settings/useAsync";
import { changedFields, type FieldEdits } from "../../../lib/field-edits";
import { useUnsaved } from "../../../lib/leave-page";
import { useKeyboardReveal } from "../../../lib/use-keyboard-reveal";
import { saveProject } from "../save-project";

export function ProjectEditForm<T extends object>({
	project,
	form,
	formOf,
	body,
	rowLabel,
	fieldLabel = rowLabel,
	show,
	blocked,
	onSettled,
	children,
}: {
	project: Project;
	form: FieldEdits<T>;
	formOf: (p: Project) => T;
	/** 按合并后的值给出要发的字段 */
	body: (merged: T) => Schemas["ProjectPatch"];
	/** 保存条里怎么称呼这个字段所在的行 */
	rowLabel: (k: keyof T) => string;
	/** 两边都改了时怎么称呼这个字段；省略时同 `rowLabel` */
	fieldLabel?: (k: keyof T) => string;
	/** 两边都改了时怎么显示它的值；省略或返回 undefined 时直接写出来 */
	show?: (k: keyof T, v: unknown) => ReactNode;
	/** 填得不对、不能保存的原因 */
	blocked?: string | undefined;
	/** 还原了，或存成了：表单外的界面状态也回到跟着服务端值走 */
	onSettled?: (() => void) | undefined;
	children: ReactNode;
}): ReactNode {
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
	const rows = new Set(changedFields(form.server, form.edits).map(rowLabel));
	return (
		<form
			ref={ref}
			data-draft-kept=""
			className={SAVE_BAR_ROOM}
			onSubmit={(e) => {
				e.preventDefault();
				if (!dirty || blocked || save.busy || form.conflicts.length > 0) return;
				void save.run(async () => {
					if (await saveProject(project, form, formOf, body)) onSettled?.();
					await qc.invalidateQueries({ queryKey: qk.projects });
				});
			}}
		>
			{children}
			{form.conflicts.length > 0 && (
				<div className="pt-2">
					<FieldConflicts form={form} label={fieldLabel} show={show} />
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
