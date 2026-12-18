/**
 * 新建项目对话框：首页项目胶囊弹层里的「新建项目」打开它，表单与 `/projects/new` 同一份（`ProjectEditor` 的 `create` 分组），
 * 创建成功后把新项目交给调用方（首页直接选中它），不离开当前页面。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../api/client";
import { Dialog } from "../../components/ui/primitives";
import { EMPTY_PROJECT, ProjectEditor } from "./ProjectEditor";

export function ProjectCreateDialog({
	onCreated,
	onClose,
}: {
	onCreated: (project: Project) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Dialog open onClose={onClose} title={t("projects.new")}>
			<ProjectEditor
				section="create"
				initial={EMPTY_PROJECT}
				onSaved={onCreated}
				onCancel={onClose}
			/>
		</Dialog>
	);
}
