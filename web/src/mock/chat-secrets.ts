/**
 * mock 后端的对话密钥（`@s:`，见 `local://paste-design.md` 4.2），与控制面同形：
 * - `GET chat-secrets?projectId=`：命名密钥（全局，给了项目时加上该项目的），不含值，按更新时间倒序；
 * - `POST chat-secrets`：`scope` 缺省 `thread`（id `e-` + 6 位 base36，可以暂不绑定线程）；`global` / `project` 要 `name`
 *   （按 omp `normalizeSecretId` 规范化，不得形如 `e-xxxxxx`），`project` 还要 `projectId`。
 *   复用：同值的命名密钥（先项目、再全局）或同线程、同值的线程级密钥已存在时直接返回它（`reused: true`）；
 *   同名不同值且没给 `overwrite` → 409 `chat_secret_exists`；`overwrite` 覆盖值、保留 id。
 * - `DELETE chat-secrets/{id}?scope=&projectId=`：`scope` 缺省 `global`，不存在 → 404。
 * 值只存在这里的内存里，从不出现在响应中。预置一个全局密钥与第一个项目的一个项目密钥。
 */
import type { Project, Schemas } from "../api/client";

type ChatSecret = Schemas["ChatSecret"];
type Scope = Schemas["ChatSecretScope"];

export interface ChatSecretDeps {
	projects(): readonly Project[];
	/** 线程所属项目（复用查找时由 `threadId` 推出项目）；线程不存在 → null */
	threadProject(threadId: string): string | null | undefined;
}

interface Row {
	secret: ChatSecret;
	value: string;
}

const SECRET_ID_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const EPHEMERAL_ID_RE = /^e-[0-9a-z]{6}$/;
const MAX_VALUE = 65536;
const HOUR = 3_600_000;

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

/** 同 omp `normalizeSecretId`。 */
function normalizeId(raw: string): string | undefined {
	const normalized = raw
		.trim()
		.toLowerCase()
		.replace(/[^a-z0-9._-]+/g, "-")
		.replace(/-{2,}/g, "-")
		.replace(/^[-._]+|[-._]+$/g, "");
	const id =
		normalized.length <= 64
			? normalized
			: normalized.slice(0, 64).replace(/[-._]+$/, "");
	return SECRET_ID_RE.test(id) && !EPHEMERAL_ID_RE.test(id) ? id : undefined;
}

export class MockChatSecrets {
	private readonly deps: ChatSecretDeps;
	private rows: Row[];

	constructor(deps: ChatSecretDeps) {
		this.deps = deps;
		const now = Date.now();
		const project = deps.projects()[0]?.id;
		this.rows = [
			{
				secret: {
					id: "github-token",
					scope: "global",
					label: "GitHub token",
					length: 40,
					createdAt: now - 72 * HOUR,
					updatedAt: now - 30 * HOUR,
				},
				value: `ghp_${"m".repeat(36)}`,
			},
		];
		if (project)
			this.rows.push({
				secret: {
					id: "staging-db",
					scope: "project",
					projectId: project,
					label: "Database URL password",
					length: 24,
					createdAt: now - 5 * HOUR,
					updatedAt: now - 2 * HOUR,
				},
				value: "s".repeat(24),
			});
	}

	async handle(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		if (p === "chat-secrets" && m === "GET") {
			const projectId = url.searchParams.get("projectId");
			return json({
				secrets: this.rows
					.map((r) => r.secret)
					.filter(
						(s) =>
							s.scope === "global" ||
							(s.scope === "project" &&
								!!projectId &&
								s.projectId === projectId),
					)
					.sort((a, b) => b.updatedAt - a.updatedAt),
			} satisfies Schemas["ChatSecretList"]);
		}
		if (p === "chat-secrets" && m === "POST") return this.create(req);
		const del = /^chat-secrets\/([^/]+)$/.exec(p);
		if (del && m === "DELETE") {
			const id = decodeURIComponent(del[1] ?? "");
			const scope = (url.searchParams.get("scope") ?? "global") as Scope;
			const projectId = url.searchParams.get("projectId") ?? undefined;
			if (scope === "project" && !projectId)
				return error(400, "invalid_request", "projectId is required");
			const at = this.rows.findIndex(
				(r) =>
					r.secret.id === id &&
					r.secret.scope === scope &&
					(scope !== "project" || r.secret.projectId === projectId),
			);
			if (at < 0) return error(404, "not_found", "chat secret not found");
			this.rows.splice(at, 1);
			return new Response(null, { status: 204 });
		}
		return null;
	}

	private async create(req: Request): Promise<Response> {
		let body: Schemas["ChatSecretCreate"];
		try {
			body = (await req.json()) as Schemas["ChatSecretCreate"];
		} catch {
			return error(400, "invalid_request", "invalid JSON");
		}
		const value = typeof body.value === "string" ? body.value : "";
		if (!value || [...value].length > MAX_VALUE)
			return error(400, "invalid_request", "value must be 1..65536 characters");
		const scope: Scope = body.scope ?? "thread";
		if (body.label !== undefined && body.label.length > 64)
			return error(400, "invalid_request", "label is too long");
		if (
			body.projectId &&
			!this.deps.projects().some((pr) => pr.id === body.projectId)
		)
			return error(404, "not_found", "project not found");
		let threadProject: string | null | undefined;
		if (body.threadId) {
			threadProject = this.deps.threadProject(body.threadId);
			if (threadProject === undefined)
				return error(404, "not_found", "thread not found");
		}
		// 复用：同值的命名密钥（先项目、再全局），或同线程、同值的线程级密钥
		const reuseProject = body.projectId ?? threadProject ?? undefined;
		const reuse =
			(reuseProject &&
				this.rows.find(
					(r) =>
						r.value === value &&
						r.secret.scope === "project" &&
						r.secret.projectId === reuseProject,
				)) ||
			this.rows.find((r) => r.value === value && r.secret.scope === "global") ||
			(scope === "thread" &&
				body.threadId &&
				this.rows.find(
					(r) =>
						r.value === value &&
						r.secret.scope === "thread" &&
						r.secret.threadId === body.threadId,
				));
		if (reuse)
			return json(
				{
					secret: reuse.secret,
					reused: true,
				} satisfies Schemas["ChatSecretCreated"],
				201,
			);
		const now = Date.now();
		const length = [...value].length;
		if (scope === "thread") {
			let id: string;
			do id = `e-${Math.random().toString(36).slice(2, 8).padEnd(6, "0")}`;
			while (this.rows.some((r) => r.secret.id === id));
			const secret: ChatSecret = {
				id,
				scope,
				...(body.threadId ? { threadId: body.threadId } : {}),
				...(body.label ? { label: body.label } : {}),
				length,
				createdAt: now,
				updatedAt: now,
			};
			this.rows.push({ secret, value });
			return json({ secret, reused: false }, 201);
		}
		const id = body.name ? normalizeId(body.name) : undefined;
		if (!id) return error(400, "invalid_request", "invalid secret name");
		if (scope === "project" && !body.projectId)
			return error(400, "invalid_request", "projectId is required");
		const projectId = scope === "project" ? body.projectId : undefined;
		const same = this.rows.find(
			(r) =>
				r.secret.id === id &&
				r.secret.scope === scope &&
				r.secret.projectId === projectId,
		);
		if (same) {
			if (!body.overwrite)
				return error(
					409,
					"chat_secret_exists",
					`a chat secret named ${id} already exists`,
				);
			same.value = value;
			same.secret = {
				...same.secret,
				length,
				updatedAt: now,
				...(body.label ? { label: body.label } : {}),
			};
			return json({ secret: same.secret, reused: false }, 201);
		}
		const secret: ChatSecret = {
			id,
			scope,
			...(projectId ? { projectId } : {}),
			...(body.label ? { label: body.label } : {}),
			length,
			createdAt: now,
			updatedAt: now,
		};
		this.rows.push({ secret, value });
		return json({ secret, reused: false }, 201);
	}
}
