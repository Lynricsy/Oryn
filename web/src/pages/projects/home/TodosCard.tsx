/** 项目主页的「项目待办」卡片：标题行给出未完成数，正文是可编辑的待办清单（已归档项目只读）。 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Project } from "../../../api/client";
import {
	isTodoDone,
	useProjectTodos,
} from "../../../api/project-todos-queries";
import { ProjectTodoList } from "../../../components/project-todos/ProjectTodoList";
import { Card } from "../../../components/ui/data";

export function TodosCard({ project }: { project: Project }): ReactNode {
	const { t } = useTranslation();
	// 与清单同一个查询键，不多发请求
	const open =
		useProjectTodos(project.id).data?.todos.filter((x) => !isTodoDone(x))
			.length ?? 0;
	return (
		<div data-testid="project-todos" className="min-w-0">
			<Card
				title={t("projectTodos.title")}
				icon="list"
				action={
					open > 0 ? (
						<span className="font-normal text-faint text-xs tabular-nums">
							{open}
						</span>
					) : undefined
				}
			>
				<ProjectTodoList
					projectId={project.id}
					readOnly={project.archivedAt !== undefined}
					variant="card"
				/>
			</Card>
		</div>
	);
}
