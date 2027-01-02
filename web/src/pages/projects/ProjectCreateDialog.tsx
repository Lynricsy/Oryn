/**
 * 新建项目对话框：首页项目胶囊弹层里的「新建项目」打开它，表单与 `/projects/new` 同一份（`ProjectEditor` 的 `create` 分组），
 * 创建成功后把新项目交给调用方（首页直接选中它），不离开当前页面。
 * 保存途中仍可取消（Esc、取消钮）：关掉后这一实例的回调作废，迟到的成功不会改掉用户之后的选择、也不会关掉重新打开的对话框。
 */
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../api/client";
import { Dialog } from "../../components/ui/primitives";
import { ProjectEditor } from "./ProjectEditor";

export function ProjectCreateDialog({
	onCreated,
	onClose,
}: {
	onCreated: (project: Project) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const live = useRef(true);
	useEffect(() => {
		live.current = true;
		return () => {
			live.current = false;
		};
	}, []);
	const close = () => {
		live.current = false;
		onClose();
	};
	return (
		<ProjectEditor
			section="create"
			frame={(form, footer) => (
				<Dialog open onClose={close} title={t("projects.new")} footer={footer}>
					{form}
				</Dialog>
			)}
			onSaved={(p) => {
				if (live.current) onCreated(p);
			}}
			onCancel={close}
		/>
	);
}
