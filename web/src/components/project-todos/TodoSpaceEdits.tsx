/**
 * Space 协调者对一条待办的改动记录：每次改文字（修改前后全文）、标为完成、改回未完成，以及它写的依据；新的在前。
 * 由待办行的「Space 协调者改过」打开：待办可能被派成线程，派之前能分清哪些字是协调者写的。文字在服务端写入前已脱敏。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import {
	type ProjectTodoSpaceEdit,
	useProjectTodoSpaceEdits,
} from "../../api/project-todos-queries";
import { formatDateTime } from "../../lib/format";
import { Dialog } from "../ui/primitives";
import { QueryState, Skeleton } from "../ui/QueryState";

export function TodoSpaceEditsDialog({
	projectId,
	todoId,
	onClose,
}: {
	projectId: string;
	todoId: string;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const q = useProjectTodoSpaceEdits(projectId, todoId);
	const edits = q.data ? [...q.data.edits].reverse() : [];
	return (
		<Dialog open onClose={onClose} title={t("projectTodos.spaceEdits.title")}>
			<div data-testid="todo-space-edits" className="flex flex-col gap-3">
				<p className="m-0 text-muted text-xs leading-normal">
					{t("projectTodos.spaceEdits.hint")}
				</p>
				<QueryState
					query={q}
					skeleton={<Skeleton variant="block" height={160} />}
				>
					{() => (
						<ul className="m-0 flex list-none flex-col gap-4 p-0">
							{edits.map((e) => (
								<li
									key={`${e.at}-${e.action}`}
									className="flex flex-col gap-1.5"
								>
									<EditRow edit={e} />
								</li>
							))}
						</ul>
					)}
				</QueryState>
			</div>
		</Dialog>
	);
}

function EditRow({ edit }: { edit: ProjectTodoSpaceEdit }): ReactNode {
	const { t } = useTranslation();
	return (
		<>
			<span className="flex flex-wrap items-baseline gap-x-2 text-sm">
				<span>{t(`projectTodos.spaceEdits.action.${edit.action}`)}</span>
				<span className="text-2xs text-muted tabular-nums">
					{formatDateTime(edit.at)}
				</span>
			</span>
			{edit.basis && (
				<p className="m-0 break-words text-muted text-xs">
					{t("projectTodos.spaceEdits.basis", { basis: edit.basis })}
				</p>
			)}
			{edit.action === "text" && (
				<>
					<TextBlock
						label={t("projectTodos.spaceEdits.before")}
						text={edit.beforeText ?? ""}
					/>
					<TextBlock
						label={t("projectTodos.spaceEdits.after")}
						text={edit.afterText ?? ""}
					/>
				</>
			)}
		</>
	);
}

function TextBlock({
	label,
	text,
}: {
	label: string;
	text: string;
}): ReactNode {
	return (
		<div className="flex flex-col gap-0.5">
			<span className="text-2xs text-faint">{label}</span>
			<p className="m-0 max-h-60 overflow-y-auto whitespace-pre-wrap break-words rounded-md bg-inset px-3 py-2 text-sm">
				{text}
			</p>
		</div>
	);
}
