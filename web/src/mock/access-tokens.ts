/**
 * mock 后端的访问令牌（M38）管理接口，与控制面同形（`internal/api/accesstokens.go`）：列表（含已吊销与已过期，按创建时间倒序）、
 * 新建（校验名称、作用域、有效期与项目；明文 `oat_mock_…` 只在响应里出现一次，列表里只有末 4 位）、吊销（幂等，不存在 → 404）、
 * 审计（倒序分页，`limit+1` 求 `nextBefore`，可按令牌筛选）。
 * mock 下没有真实凭据，同 `passkeys.ts`：会话恒视为 5 分钟内验证过，不回 `reauth_required`。
 * 预置：一个只限第一个 mock 项目的有效令牌、一个不限项目且已用过的有效令牌、一个已吊销的令牌、一个限定项目但项目都已删除的已过期令牌；
 * 审计 60 多条，足够翻到第二页。
 */
import type { Project, Schemas } from "../api/client";

type Token = Schemas["AccessToken"];
type Scope = Schemas["AccessTokenScope"];
type Audit = Schemas["AccessTokenAuditEntry"];

export interface AccessTokenDeps {
	/** 当前项目（新建时校验 `projectIds`，删除的项目从令牌的白名单里消失） */
	projects(): readonly Project[];
}

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;
const NOW = Date.now();
const SCOPES: readonly Scope[] = [
	"threads.contents:read",
	"threads.meta:read",
	"threads:write",
];
const MAX_ACTIVE = 50;

function json(body: unknown, status = 200): Response {
	return Response.json(body, { status });
}

function error(status: number, code: string, message: string): Response {
	return json({ code, message }, status);
}

interface Row {
	token: Omit<Token, "projectIds">;
	/** 限定的项目（含已删除的；对外视图只给还在的） */
	projects: string[];
}

export class MockAccessTokens {
	private readonly deps: AccessTokenDeps;
	private rows: Row[];
	private audit: Audit[] = [];
	private seq = 1;
	private auditSeq = 1;

	constructor(deps: AccessTokenDeps) {
		this.deps = deps;
		const first = deps.projects()[0]?.id ?? "";
		this.rows = [
			{
				token: {
					id: "tok_mock_ci",
					name: "GitHub Actions",
					hint: "Q7xk",
					scopes: [...SCOPES],
					projectScoped: true,
					createdAt: NOW - 12 * DAY,
					expiresAt: NOW + 78 * DAY,
					lastUsedAt: NOW - 25 * MIN,
				},
				projects: [first],
			},
			{
				token: {
					id: "tok_mock_zapier",
					name: "Zapier",
					hint: "m2Rf",
					scopes: ["threads:write", "threads.meta:read"],
					projectScoped: false,
					createdAt: NOW - 30 * DAY,
					expiresAt: NOW + 335 * DAY,
					lastUsedAt: NOW - 3 * DAY,
				},
				projects: [],
			},
			{
				token: {
					id: "tok_mock_old",
					name: "旧脚本",
					hint: "9pLw",
					scopes: ["threads:write"],
					projectScoped: false,
					createdAt: NOW - 60 * DAY,
					expiresAt: NOW + 30 * DAY,
					revokedAt: NOW - 5 * DAY,
				},
				projects: [],
			},
			{
				token: {
					id: "tok_mock_gone",
					name: "demo 项目",
					hint: "a0Zc",
					scopes: ["threads.meta:read"],
					projectScoped: true,
					createdAt: NOW - 120 * DAY,
					expiresAt: NOW - 30 * DAY,
				},
				projects: ["prj_mock_deleted"],
			},
		];
		this.seedAudit(first);
	}

	/** 60 多条审计：签发、吊销、建线程、追加消息与被拒绝，时间由旧到新递增 id。 */
	private seedAudit(project: string): void {
		const add = (e: Omit<Audit, "id">) =>
			this.audit.push({ id: this.auditSeq++, ...e });
		const ci = this.rows[0]?.token;
		const old = this.rows[2]?.token;
		if (!ci || !old) return;
		add({
			at: old.createdAt,
			tokenId: old.id,
			tokenName: old.name,
			action: "token_created",
			ip: "198.51.100.4",
			status: 201,
			detail: "",
			ok: true,
		});
		add({
			at: ci.createdAt,
			tokenId: ci.id,
			tokenName: ci.name,
			action: "token_created",
			ip: "198.51.100.4",
			status: 201,
			detail: "",
			ok: true,
		});
		for (let i = 0; i < 60; i++) {
			const at = ci.createdAt + (i + 1) * 4 * HOUR;
			const thread = `T-${(0x1000 + i).toString(16)}0000-0000-4000-8000-000000000000`;
			if (i % 13 === 7) {
				add({
					at,
					tokenId: ci.id,
					tokenName: ci.name,
					action: "denied",
					ip: "203.0.113.9",
					status: 403,
					code: "token_forbidden",
					detail: "GET /api/v1/threads",
					ok: false,
				});
				continue;
			}
			if (i % 17 === 11) {
				add({
					at,
					tokenId: ci.id,
					tokenName: ci.name,
					action: "create_thread",
					projectId: project,
					ip: "203.0.113.9",
					status: 429,
					code: "thread_quota_exceeded",
					detail: `len=${180 + i} sha256=${(0xabc123def000 + i).toString(16)}`,
					ok: false,
				});
				continue;
			}
			add({
				at,
				tokenId: ci.id,
				tokenName: ci.name,
				action: i % 3 === 0 ? "send_message" : "create_thread",
				threadId: thread,
				projectId: project,
				ip: "203.0.113.9",
				status: i % 3 === 0 ? 202 : 201,
				detail: `len=${240 + 7 * i} sha256=${(0x3f9e0c2a7b10 + i * 97).toString(16)}`,
				ok: true,
			});
		}
		add({
			at: old.revokedAt ?? NOW,
			tokenId: old.id,
			tokenName: old.name,
			action: "token_revoked",
			ip: "198.51.100.4",
			status: 204,
			detail: "by=web",
			ok: true,
		});
		this.audit.sort((a, b) => a.at - b.at);
		this.audit.forEach((e, i) => {
			e.id = i + 1;
		});
	}

	private view(row: Row): Token {
		if (!row.token.projectScoped) return { ...row.token };
		const live = new Set(this.deps.projects().map((p) => p.id));
		return {
			...row.token,
			projectIds: row.projects.filter((id) => live.has(id)),
		};
	}

	private record(row: Row, e: Partial<Audit> & Pick<Audit, "action">): void {
		this.audit.push({
			id: this.audit.length + 1,
			at: Date.now(),
			tokenId: row.token.id,
			tokenName: row.token.name,
			ip: "127.0.0.1",
			status: 200,
			detail: "",
			ok: true,
			...e,
		});
	}

	async handle(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		if (p === "access-tokens" && m === "GET")
			return json({
				tokens: [...this.rows]
					.sort((a, b) => b.token.createdAt - a.token.createdAt)
					.map((r) => this.view(r)),
			} satisfies Schemas["AccessTokenList"]);
		if (p === "access-tokens" && m === "POST") return this.create(req);
		if (p === "access-tokens/audit" && m === "GET") return this.list(url);
		const one = /^access-tokens\/([^/]+)$/.exec(p);
		if (one && m === "DELETE") {
			const row = this.rows.find((r) => r.token.id === one[1]);
			if (!row) return error(404, "not_found", "访问令牌不存在");
			if (row.token.revokedAt === undefined) {
				row.token = { ...row.token, revokedAt: Date.now() };
				this.record(row, {
					action: "token_revoked",
					status: 204,
					detail: "by=web",
				});
			}
			return new Response(null, { status: 204 });
		}
		return null;
	}

	private async create(req: Request): Promise<Response> {
		let b: Partial<Schemas["AccessTokenCreate"]>;
		try {
			b = (await req.json()) as Partial<Schemas["AccessTokenCreate"]>;
		} catch {
			return error(400, "invalid_request", "请求体不是 JSON");
		}
		const name = String(b.name ?? "").trim();
		if (!name || [...name].length > 64 || /\p{Cc}/u.test(name))
			return error(400, "invalid_request", "名称须为 1–64 个字符");
		const scopes = [...new Set(b.scopes ?? [])];
		if (scopes.length === 0 || scopes.some((s) => !SCOPES.includes(s)))
			return error(400, "invalid_request", "至少一个有效的作用域");
		const days = b.expiresInDays ?? 90;
		if (!Number.isInteger(days) || days < 1 || days > 365)
			return error(400, "invalid_request", "expiresInDays 须在 1–365 之间");
		const scoped = b.projectIds !== undefined;
		const projectIds = [...new Set(b.projectIds ?? [])];
		if (scoped && projectIds.length === 0)
			return error(400, "invalid_request", "限定项目时至少给一个项目");
		const live = new Set(
			this.deps
				.projects()
				.filter((x) => !x.archivedAt)
				.map((x) => x.id),
		);
		if (projectIds.some((id) => !live.has(id)))
			return error(400, "invalid_request", "项目不存在或已归档");
		const now = Date.now();
		const active = this.rows.filter(
			(r) => r.token.revokedAt === undefined && r.token.expiresAt > now,
		).length;
		if (active >= MAX_ACTIVE)
			return error(409, "token_limit", "有效的访问令牌已到上限");
		const n = this.seq++;
		const secret = `oat_mock_${n}_ONLY_SHOWN_ONCE_${Math.random().toString(36).slice(2, 10)}`;
		const row: Row = {
			token: {
				id: `tok_mock_new${n}`,
				name,
				hint: secret.slice(-4),
				scopes: SCOPES.filter((s) => scopes.includes(s)),
				projectScoped: scoped,
				createdAt: now,
				expiresAt: now + days * DAY,
			},
			projects: projectIds,
		};
		this.rows.push(row);
		this.record(row, { action: "token_created", status: 201 });
		return json(
			{ token: this.view(row), secret } satisfies Schemas["AccessTokenCreated"],
			201,
		);
	}

	private list(url: URL): Response {
		const q = url.searchParams;
		const limit = Number(q.get("limit") ?? 50);
		if (!Number.isInteger(limit) || limit < 1 || limit > 200)
			return error(400, "invalid_request", "limit 须在 1–200 之间");
		const before = Number(q.get("before") ?? 0) || Number.MAX_SAFE_INTEGER;
		const token = q.get("token");
		const rows = this.audit
			.filter((e) => e.id < before && (!token || e.tokenId === token))
			.sort((a, b) => b.id - a.id)
			.slice(0, limit + 1);
		const entries = rows.slice(0, limit);
		const last = entries[entries.length - 1];
		return json({
			entries,
			...(rows.length > limit && last ? { nextBefore: last.id } : {}),
		} satisfies Schemas["AccessTokenAuditList"]);
	}
}
