/**
 * 项目待办的查询与写入。键挂在 `["projects", id]` 下，项目查询失效时一并失效。
 * 勾选 / 改文字 / 解除关联、排序、删除都先乐观改缓存，失败回滚并弹错误提示。
 * 别处（全局助手、orb 里的 agent、线程交付自动勾选）的变化经 WS `project_todos.changed`（带项目 id）推送，
 * `useRealtimeProjectTodosSync` 据此让该项目的待办查询失效；WS 每次重新连上时让全部项目的待办查询失效。
 */
import {
	type QueryClient,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { describeError } from "../components/ui/primitives";
import { type RealtimeClient, realtime } from "../realtime/socket";
import { showToast } from "../state/toasts";
import { api, type Schemas, unwrap } from "./client";
import { invalidateRealtime } from "./realtime-sync";

export type ProjectTodo = Schemas["ProjectTodo"];
export type ProjectTodoPatch = Schemas["ProjectTodoPatch"];
export type ProjectTodoSpaceEdit = Schemas["ProjectTodoSpaceEdit"];
type TodoList = Schemas["ProjectTodoList"];

export const projectTodoKeys = {
	list: (projectId: string) => ["projects", projectId, "todos"] as const,
	/** 在列表键之下：待办变了一并失效 */
	spaceEdits: (projectId: string, todoId: string) =>
		["projects", projectId, "todos", todoId, "space-edits"] as const,
};

/** 是否已完成。 */
export const isTodoDone = (t: ProjectTodo): boolean => t.doneAt !== undefined;

/** 按服务端的语义改一条：勾选移到已完成段首，重新打开移到未完成段尾，其余原地替换。 */
export function patchTodos(
	todos: readonly ProjectTodo[],
	id: string,
	patch: ProjectTodoPatch,
	now: number,
): ProjectTodo[] {
	const cur = todos.find((t) => t.id === id);
	if (!cur) return [...todos];
	const next: ProjectTodo = { ...cur, updatedAt: now };
	if (patch.text !== undefined) next.text = patch.text;
	if (patch.threadId !== undefined) {
		if (patch.threadId) next.threadId = patch.threadId;
		else delete next.threadId;
	}
	const flip =
		(patch.done === true && !isTodoDone(cur)) ||
		(patch.done === false && isTodoDone(cur));
	if (flip || (patch.text !== undefined && patch.text !== cur.text))
		next.lastEdit = { by: "owner", at: now };
	if (!flip) return todos.map((t) => (t.id === id ? next : t));
	if (patch.done) next.doneAt = now;
	else {
		// 重新打开：服务端一并清掉 agent 勾选时留下的线程与提交
		delete next.doneAt;
		delete next.doneThreadId;
		delete next.doneCommit;
		delete next.doneSpace;
	}
	const rest = todos.filter((t) => t.id !== id);
	return [
		...rest.filter((t) => !isTodoDone(t)),
		next,
		...rest.filter(isTodoDone),
	];
}

/** 按服务端的语义重排未完成段：`ids` 里存在且未完成的（去重）在前，其余未完成项按原顺序跟在后面。 */
export function reorderTodos(
	todos: readonly ProjectTodo[],
	ids: readonly string[],
): ProjectTodo[] {
	const open = todos.filter((t) => !isTodoDone(t));
	const byId = new Map(open.map((t) => [t.id, t]));
	const head: ProjectTodo[] = [];
	for (const id of ids) {
		const t = byId.get(id);
		if (!t) continue;
		head.push(t);
		byId.delete(id);
	}
	return [
		...head,
		...open.filter((t) => byId.has(t.id)),
		...todos.filter(isTodoDone),
	];
}

/** Space 协调者对一条待办的改动记录（旧的在前）。 */
export function useProjectTodoSpaceEdits(projectId: string, todoId: string) {
	return useQuery({
		queryKey: projectTodoKeys.spaceEdits(projectId, todoId),
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/todos/{todoId}/space-edits", {
					params: { path: { id: projectId, todoId } },
				}),
			),
	});
}

export function useProjectTodos(projectId: string) {
	return useQuery({
		queryKey: projectTodoKeys.list(projectId),
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/projects/{id}/todos", {
					params: { path: { id: projectId } },
				}),
			),
	});
}

/**
 * 待办查询与服务端对账：收到 `project_todos.changed` 时让该项目的待办查询失效；WS（重新）连上时（null）
 * 只让各项目的待办查询失效，不重拉项目列表。在调 `realtime.connect()` 的应用壳里调用一次。
 */
export function useRealtimeProjectTodosSync(
	client: Pick<RealtimeClient, "onProjectTodosChanged"> = realtime,
): void {
	const qc = useQueryClient();
	useEffect(
		() =>
			client.onProjectTodosChanged((projectId) => {
				invalidateRealtime(
					qc,
					client,
					projectId
						? { queryKey: projectTodoKeys.list(projectId) }
						: {
								predicate: (q) =>
									q.queryKey[0] === "projects" && q.queryKey[2] === "todos",
							},
				);
			}),
		[client, qc],
	);
}

/** 写入失败的提示。 */
function useErrToast(): (e: unknown) => void {
	const { t } = useTranslation();
	return (e) => showToast({ text: describeError(e, t), tone: "err" });
}

/**
 * 乐观改缓存：取消在途读取、留快照、按 `apply` 改；返回的上下文给 `onError` 回滚用。
 * 缓存里还没有清单时不改（等结果回来再失效重取）。
 */
async function optimistic(
	qc: QueryClient,
	projectId: string,
	apply: (todos: readonly ProjectTodo[]) => ProjectTodo[],
): Promise<{ prev: TodoList | undefined }> {
	const key = projectTodoKeys.list(projectId);
	await qc.cancelQueries({ queryKey: key });
	const prev = qc.getQueryData<TodoList>(key);
	if (prev) qc.setQueryData<TodoList>(key, { todos: apply(prev.todos) });
	return { prev };
}

function rollback(
	qc: QueryClient,
	projectId: string,
	ctx: { prev: TodoList | undefined } | undefined,
): void {
	if (ctx?.prev) qc.setQueryData(projectTodoKeys.list(projectId), ctx.prev);
}

export function useCreateProjectTodo(projectId: string) {
	const qc = useQueryClient();
	const onError = useErrToast();
	return useMutation({
		mutationFn: (text: string) =>
			unwrap(
				api.POST("/api/v1/projects/{id}/todos", {
					params: { path: { id: projectId } },
					body: { text },
				}),
			),
		onSuccess: (todo) => {
			// 先放到未完成段尾，再失效重取（服务端顺序为准）
			qc.setQueryData<TodoList>(projectTodoKeys.list(projectId), (cur) =>
				cur && !cur.todos.some((t) => t.id === todo.id)
					? {
							todos: [
								...cur.todos.filter((t) => !isTodoDone(t)),
								todo,
								...cur.todos.filter(isTodoDone),
							],
						}
					: cur,
			);
			void qc.invalidateQueries({ queryKey: projectTodoKeys.list(projectId) });
		},
		onError,
	});
}

export function useUpdateProjectTodo(projectId: string) {
	const qc = useQueryClient();
	const toastErr = useErrToast();
	return useMutation({
		mutationFn: ({ id, patch }: { id: string; patch: ProjectTodoPatch }) =>
			unwrap(
				api.PATCH("/api/v1/projects/{id}/todos/{todoId}", {
					params: { path: { id: projectId, todoId: id } },
					body: patch,
				}),
			),
		onMutate: ({ id, patch }) =>
			optimistic(qc, projectId, (todos) =>
				patchTodos(todos, id, patch, Date.now()),
			),
		onError: (e, _v, ctx) => {
			rollback(qc, projectId, ctx);
			toastErr(e);
		},
		onSettled: () =>
			qc.invalidateQueries({ queryKey: projectTodoKeys.list(projectId) }),
	});
}

export function useReorderProjectTodos(projectId: string) {
	const qc = useQueryClient();
	const toastErr = useErrToast();
	return useMutation({
		mutationFn: (ids: string[]) =>
			unwrap(
				api.PUT("/api/v1/projects/{id}/todos", {
					params: { path: { id: projectId } },
					body: { ids },
				}),
			),
		onMutate: (ids) =>
			optimistic(qc, projectId, (todos) => reorderTodos(todos, ids)),
		onError: (e, _v, ctx) => {
			rollback(qc, projectId, ctx);
			toastErr(e);
		},
		onSuccess: (list) => {
			qc.setQueryData(projectTodoKeys.list(projectId), list);
		},
	});
}

export function useDeleteProjectTodo(projectId: string) {
	const qc = useQueryClient();
	const toastErr = useErrToast();
	return useMutation({
		mutationFn: async (id: string) => {
			await unwrap(
				api.DELETE("/api/v1/projects/{id}/todos/{todoId}", {
					params: { path: { id: projectId, todoId: id } },
				}),
			);
		},
		onMutate: (id) =>
			optimistic(qc, projectId, (todos) => todos.filter((t) => t.id !== id)),
		onError: (e, _v, ctx) => {
			rollback(qc, projectId, ctx);
			toastErr(e);
		},
		onSettled: () =>
			qc.invalidateQueries({ queryKey: projectTodoKeys.list(projectId) }),
	});
}

export function useClearDoneProjectTodos(projectId: string) {
	const qc = useQueryClient();
	const onError = useErrToast();
	return useMutation({
		mutationFn: () =>
			unwrap(
				api.DELETE("/api/v1/projects/{id}/todos", {
					params: { path: { id: projectId } },
				}),
			),
		onSuccess: (list) => {
			qc.setQueryData(projectTodoKeys.list(projectId), list);
		},
		onError,
	});
}
