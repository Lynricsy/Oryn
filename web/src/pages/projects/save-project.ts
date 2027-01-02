/**
 * 保存项目表单：PATCH 带上合并时那份项目的 `updatedAt`（`ifUpdatedAt`），别处在这之后改过时服务端回 409 `project_changed`
 * 而不写入。这时重取项目再合并：没有同一字段的冲突就接着保存，有就停下，由表单请主人选（`FieldConflicts`）。
 */
import {
	ApiError,
	api,
	type Project,
	type Schemas,
	unwrap,
} from "../../api/client";
import {
	conflictingFields,
	type FieldEdits,
	mergeEdits,
} from "../../lib/field-edits";

const isChanged = (e: unknown) =>
	e instanceof ApiError && e.code === "project_changed";

/** 点了就生效的开关：`body` 按最新的项目给出要发的字段；别处在这之后改过时重取一次再发。 */
export async function patchProject(
	project: Project,
	body: (p: Project) => Schemas["ProjectPatch"],
): Promise<Project> {
	const params = { path: { id: project.id } };
	const patch = (p: Project) =>
		unwrap(
			api.PATCH("/api/v1/projects/{id}", {
				params,
				body: { ...body(p), ifUpdatedAt: p.updatedAt },
			}),
		);
	try {
		return await patch(project);
	} catch (e) {
		if (!isChanged(e)) throw e;
	}
	return patch(await unwrap(api.GET("/api/v1/projects/{id}", { params })));
}

/** 返回保存后的项目；遇到冲突没有保存时是 undefined。`body` 按合并后的值给出要发的字段。 */
export async function saveProject<T extends object>(
	project: Project,
	form: FieldEdits<T>,
	formOf: (p: Project) => T,
	body: (merged: T) => Schemas["ProjectPatch"],
): Promise<Project | undefined> {
	const params = { path: { id: project.id } };
	const patch = (server: T, updatedAt: number) =>
		unwrap(
			api.PATCH("/api/v1/projects/{id}", {
				params,
				body: {
					...body(mergeEdits(server, form.edits)),
					ifUpdatedAt: updatedAt,
				},
			}),
		);
	const settle = (saved: Project) => {
		form.settle(form.edits, formOf(saved));
		return saved;
	};
	try {
		return settle(await patch(form.server, project.updatedAt));
	} catch (e) {
		if (!isChanged(e)) throw e;
	}
	const latest = await unwrap(api.GET("/api/v1/projects/{id}", { params }));
	const server = formOf(latest);
	form.adopt(server);
	if (conflictingFields(server, form.edits).length > 0) return undefined;
	return settle(await patch(server, latest.updatedAt));
}
