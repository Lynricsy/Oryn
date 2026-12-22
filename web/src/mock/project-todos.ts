/**
 * mock 后端的项目待办：七个操作（列表、新增、重排、清除已完成、改一条、删一条、协调者的改动记录），语义、校验与错误码同 orynd
 * （`internal/todos`）：未完成按排序在前、已完成按完成时间倒序在后；新增与重新打开排到未完成末尾；重排忽略未知与
 * 已完成的 id；已归档项目只读（409 `project_archived`）。写操作后 `deps.changed(projectId)` 推送 WS
 * `project_todos.changed`。`POST threads` 带 `todoId` 时由 `checkLinkable` 预检、建好后 `link` 挂到新线程。
 * `MockServer.handleFetch` 调 `handle`，不归这里的请求返回 null。预置数据见 `fixtures.projectTodos`。
 */
import type { Project, Schemas, Thread } from "../api/client";
import {
	projectTodos as fixtureTodos,
	projectTodoSpaceEdits,
} from "./fixtures";

type Todo = Schemas["ProjectTodo"];
type Json = Record<string, unknown>;

const MAX_TEXT = 2000;
const MAX_PER_PROJECT = 500;

export interface ProjectTodosDeps {
	/** 某个项目的待办变了：推送 WS `project_todos.changed` */
	changed(projectId: string): void;
	/** 项目表（含已归档） */
	projects(): readonly Project[];
	/** 线程表（只读；校验 `threadId` 用） */
	threads: ReadonlyMap<string, Thread>;
}

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

const isDone = (t: Todo): boolean => t.doneAt !== undefined;

export class MockProjectTodos {
	/**
	 * 按项目 id 存的待办。数组里未完成项的相对顺序就是排序；已完成项的位置无意义（列表按完成时间排）。
	 */
	private readonly byProject = new Map<string, Todo[]>(
		Object.entries(fixtureTodos).map(([k, v]) => [k, v.map((t) => ({ ...t }))]),
	);
	private seq = 0;

	private readonly deps: ProjectTodosDeps;

	constructor(deps: ProjectTodosDeps) {
		this.deps = deps;
	}

	/** 服务端列表顺序：未完成按排序在前，已完成按完成时间倒序在后。 */
	list(projectId: string): Todo[] {
		const all = this.byProject.get(projectId) ?? [];
		return [
			...all.filter((t) => !isDone(t)),
			...all
				.filter(isDone)
				.sort(
					(a, b) => (b.doneAt ?? 0) - (a.doneAt ?? 0) || (a.id < b.id ? -1 : 1),
				),
		];
	}

	private newId(): string {
		this.seq += 1;
		return `ptd_${Date.now().toString(36).toUpperCase()}${this.seq.toString(36).toUpperCase()}`
			.padEnd(30, "0")
			.slice(0, 30);
	}

	/** 待办存在、属于该项目且未完成；否则 404 `not_found`（建线程前的预检）。 */
	checkLinkable(projectId: unknown, todoId: string): Response | null {
		if (typeof projectId !== "string" || !projectId)
			return error(400, "invalid_request", "todoId requires projectId");
		const t = this.byProject.get(projectId)?.find((x) => x.id === todoId);
		if (!t || isDone(t)) return error(404, "not_found", "todo not found");
		return null;
	}

	/** 把待办挂到新建的线程（`POST threads` 成功之后）。 */
	link(projectId: string, todoId: string, threadId: string): void {
		const t = this.byProject.get(projectId)?.find((x) => x.id === todoId);
		if (!t || isDone(t)) return;
		t.threadId = threadId;
		t.updatedAt = Date.now();
		this.deps.changed(projectId);
	}

	async handle(
		p: string,
		m: string,
		body: () => Promise<Json>,
	): Promise<Response | null> {
		const history = /^projects\/([^/]+)\/todos\/([^/]+)\/space-edits$/.exec(p);
		if (history) {
			if (m !== "GET") return null;
			const id = decodeURIComponent(history[2] ?? "");
			return this.byProject.get(history[1] ?? "")?.some((t) => t.id === id)
				? json({ edits: projectTodoSpaceEdits[id] ?? [] })
				: error(404, "not_found", "todo not found");
		}
		const match = /^projects\/([^/]+)\/todos(?:\/([^/]+))?$/.exec(p);
		if (!match) return null;
		const pid = match[1] ?? "";
		const todoId =
			match[2] === undefined ? undefined : decodeURIComponent(match[2]);
		const project = this.deps.projects().find((x) => x.id === pid);
		if (!project) return error(404, "not_found", "project not found");
		if (m === "GET" && todoId === undefined)
			return json({ todos: this.list(pid) });
		if (project.archivedAt)
			return error(
				409,
				"project_archived",
				"todos of an archived project are read-only",
			);
		const all = this.byProject.get(pid) ?? [];
		this.byProject.set(pid, all);
		const now = Date.now();
		const done = (res: Response): Response => {
			this.deps.changed(pid);
			return res;
		};
		if (todoId === undefined) {
			if (m === "POST") {
				const b = await body();
				const text = typeof b.text === "string" ? b.text.trim() : "";
				const bad = checkText(text);
				if (bad) return bad;
				if (all.length >= MAX_PER_PROJECT)
					return error(
						409,
						"todo_limit",
						"a project can have at most 500 todos; clear completed ones first",
					);
				const t: Todo = {
					id: this.newId(),
					text,
					origin: "owner",
					revision: 0,
					createdAt: now,
					updatedAt: now,
				};
				all.push(t);
				return done(json(t, 201));
			}
			if (m === "PUT") {
				const b = await body();
				const ids = Array.isArray(b.ids) ? b.ids.map(String) : [];
				const open = all.filter((t) => !isDone(t));
				const left = new Map(open.map((t) => [t.id, t]));
				const head: Todo[] = [];
				for (const id of ids) {
					const t = left.get(id);
					if (!t) continue;
					head.push(t);
					left.delete(id);
				}
				const next = [
					...head,
					...open.filter((t) => left.has(t.id)),
					...all.filter(isDone),
				];
				this.byProject.set(pid, next);
				return done(json({ todos: this.list(pid) }));
			}
			if (m === "DELETE") {
				this.byProject.set(
					pid,
					all.filter((t) => !isDone(t)),
				);
				return done(json({ todos: this.list(pid) }));
			}
			return null;
		}
		const at = all.findIndex((t) => t.id === todoId);
		const cur = all[at];
		if (m === "DELETE") {
			if (!cur) return error(404, "not_found", "todo not found");
			all.splice(at, 1);
			return done(new Response(null, { status: 204 }));
		}
		if (m !== "PATCH") return null;
		const b = (await body()) as Schemas["ProjectTodoPatch"];
		if (
			b.text === undefined &&
			b.done === undefined &&
			b.threadId === undefined
		)
			return error(400, "invalid_request", "nothing to change");
		if (!cur) return error(404, "not_found", "todo not found");
		const next: Todo = { ...cur, revision: cur.revision + 1, updatedAt: now };
		if (b.text !== undefined || b.done !== undefined)
			next.lastEdit = { by: "owner", at: now };
		if (b.text !== undefined) {
			const text = b.text.trim();
			const bad = checkText(text);
			if (bad) return bad;
			next.text = text;
		}
		if (b.threadId !== undefined) {
			if (b.threadId === "") delete next.threadId;
			else {
				const t = this.deps.threads.get(b.threadId);
				if (!t || (t.kind ?? "work") !== "work" || t.projectId !== pid)
					return error(
						400,
						"invalid_request",
						"threadId must be a work thread of this project",
					);
				next.threadId = b.threadId;
			}
		}
		all.splice(at, 1);
		if (b.done === true && !isDone(cur)) {
			next.doneAt = now;
			all.push(next);
		} else if (b.done === false && isDone(cur)) {
			// 重新打开：排到未完成末尾
			delete next.doneAt;
			delete next.doneThreadId;
			delete next.doneCommit;
			delete next.doneSpace;
			all.push(next);
		} else all.splice(at, 0, next);
		return done(json(next));
	}
}

/** 同 `todos.Service.Add` 的文字校验（已去空白）。 */
function checkText(text: string): Response | null {
	if (!text) return error(400, "invalid_request", "text is required");
	if ([...text].length > MAX_TEXT)
		return error(
			400,
			"invalid_request",
			"text must be at most 2000 characters",
		);
	return null;
}
