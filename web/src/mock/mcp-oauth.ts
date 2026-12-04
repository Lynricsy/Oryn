/**
 * mock 的 MCP 授权（M43，与控制面同形）：
 * - `GET /mcp/oauth`：按 serverUrl 排序的 OAuth 服务器（三台演示：未授权 / 已授权 / 需要重新授权）。
 * - `POST /mcp/oauth/{key}/authorize`：回一个假的授权地址；mock 没有授权服务器，就当主人随即在那边同意了，凭据直接置 `ok`。
 * - `DELETE /mcp/oauth/{key}`：删令牌，状态回到 `unauthorized`（204）。
 * - `PUT /mcp/oauth/{key}/client`：登记客户端；`clientId` 空串清除登记，`clientSecret` 省略且 `clientId` 未变保留原值，
 *   `clientId` 变化时清空令牌（同服务端）。响应只有 `hasSecret`。
 * - `PUT /mcp/servers/{name}`：在全局或项目层新增一个 HTTP / SSE 条目；同层同名 → 409 `already_exists`；`oauth: true` 时并进列表并回 key。
 * 全局助手的 MCP 列表经 `status(key)` 读授权状态。
 */
import type { Schemas } from "../api/client";

type Server = Schemas["McpOAuthServer"];
type Status = Schemas["McpOAuthStatus"];

export interface McpOAuthDeps {
	/** 项目是否存在（`putMcpServer` 的 404） */
	projectExists(id: string): boolean;
}

/** 演示用的路由键（真实值是规范 URL 的 sha256 前 16 位，见 `keyOf`）。 */
export const MOCK_MCP_OAUTH_KEYS = {
	notion: "o3f1c2a9b8e7d6054",
	sentry: "o9a8b7c6d5e4f3021",
	atlassian: "o1d2e3f4a5b6c7089",
} as const;

const HOUR = 3600_000;

function json(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

const fail = (status: number, code: string, message: string) =>
	json({ code, message }, status);

/** 规范 URL（同 `agentcfg.MCPCanonical`）：scheme 与 host 小写、去默认端口、fragment 与末尾 `/`。 */
function canonical(raw: string): string | null {
	let u: URL;
	try {
		u = new URL(raw);
	} catch {
		return null;
	}
	if ((u.protocol !== "http:" && u.protocol !== "https:") || !u.hostname)
		return null;
	u.hash = "";
	const path = u.pathname.replace(/\/+$/, "");
	return `${u.protocol}//${u.host}${path}${u.search}`;
}

/** 路由键：`o` + hex(sha256(规范 URL))[:16]。 */
async function keyOf(url: string): Promise<string> {
	const digest = await crypto.subtle.digest(
		"SHA-256",
		new TextEncoder().encode(url),
	);
	const hex = [...new Uint8Array(digest)]
		.map((b) => b.toString(16).padStart(2, "0"))
		.join("");
	return `o${hex.slice(0, 16)}`;
}

function fixtures(now = Date.now()): Server[] {
	return [
		{
			key: MOCK_MCP_OAUTH_KEYS.atlassian,
			serverUrl: "https://mcp.atlassian.com/v1/sse",
			refs: [{ layer: "global", name: "jira" }],
			status: "reauth",
			scope: "read:jira-work write:jira-work",
			issuer: "https://auth.atlassian.com",
			connectedAt: now - 9 * 24 * HOUR,
			lastError: "invalid_grant: refresh token expired",
			client: { source: "owner", clientId: "oryn-jira", hasSecret: true },
			clientSecretIgnored: true,
		},
		{
			key: MOCK_MCP_OAUTH_KEYS.notion,
			serverUrl: "https://mcp.notion.com/mcp",
			refs: [
				{ layer: "global", name: "notion" },
				{
					layer: "project",
					projectId: "prj_01JCZ0000000000000000ORYN",
					name: "notion",
				},
			],
			status: "unauthorized",
			clientSecretIgnored: false,
		},
		{
			key: MOCK_MCP_OAUTH_KEYS.sentry,
			serverUrl: "https://mcp.sentry.dev/mcp",
			refs: [
				{
					layer: "project",
					projectId: "prj_01JCZ00000000000000AGENT",
					name: "sentry",
				},
			],
			status: "ok",
			scope: "org:read project:read event:read",
			expiresAt: now + 48 * 60_000,
			issuer: "https://mcp.sentry.dev",
			connectedAt: now - 2 * 24 * HOUR,
			client: { source: "dcr", clientId: "dcr_7Hq2mock", hasSecret: false },
			clientSecretIgnored: false,
		},
	];
}

/** 清掉令牌相关字段（断开、换客户端）。 */
function withoutTokens(s: Server): Server {
	const {
		scope: _s,
		expiresAt: _e,
		connectedAt: _c,
		lastError: _l,
		...rest
	} = s;
	return { ...rest, status: "unauthorized" };
}

export class MockMcpOAuth {
	servers: Server[] = fixtures();
	/** 主人登记的 client secret（只为「保留原值」的判定，不回传）。 */
	private secrets = new Map<string, string>();
	/** `putMcpServer` 写进来的条目：`<layer>:<projectId>` → 名字集合（演示数据里的条目也在内）。 */
	private names = new Map<string, Set<string>>();
	private readonly deps: McpOAuthDeps;

	constructor(deps: McpOAuthDeps) {
		this.deps = deps;
		for (const s of this.servers)
			for (const r of s.refs) this.nameSet(r.layer, r.projectId).add(r.name);
	}

	private nameSet(layer: string, projectId?: string): Set<string> {
		const k = `${layer}:${projectId ?? ""}`;
		let set = this.names.get(k);
		if (!set) {
			set = new Set();
			this.names.set(k, set);
		}
		return set;
	}

	status(key: string): Status | undefined {
		return this.servers.find((s) => s.key === key)?.status;
	}

	private replace(next: Server): Server {
		this.servers = this.servers.map((s) => (s.key === next.key ? next : s));
		return next;
	}

	private sorted(): Server[] {
		return [...this.servers].sort((a, b) =>
			a.serverUrl.localeCompare(b.serverUrl),
		);
	}

	async handle(req: Request, p: string, m: string): Promise<Response | null> {
		if (p === "mcp/oauth" && m === "GET")
			return json({ servers: this.sorted() });
		const write = /^mcp\/servers\/([^/]+)$/.exec(p);
		if (write && m === "PUT")
			return this.putServer(
				decodeURIComponent(write[1] ?? ""),
				(await req.json()) as Schemas["McpServerInput"],
			);
		const match = /^mcp\/oauth\/([^/]+)(\/authorize|\/client)?$/.exec(p);
		if (!match) return null;
		const key = decodeURIComponent(match[1] ?? "");
		const server = this.servers.find((s) => s.key === key);
		const sub = match[2];
		if (!server) {
			if ((sub === undefined && m === "DELETE") || m === "POST" || m === "PUT")
				return fail(404, "not_found", `no MCP OAuth server "${key}"`);
			return null;
		}
		if (sub === undefined && m === "DELETE") {
			this.replace(withoutTokens(server));
			return new Response(null, { status: 204 });
		}
		if (sub === "/authorize" && m === "POST") return this.authorize(server);
		if (sub === "/client" && m === "PUT")
			return this.putClient(
				server,
				(await req.json()) as Schemas["McpOAuthClientInput"],
			);
		return null;
	}

	private authorize(server: Server): Response {
		const state = `mock-${server.key}`;
		const authorizeUrl = `https://auth.example.com/oauth/authorize?${new URLSearchParams(
			{
				response_type: "code",
				client_id: server.client?.clientId ?? "dcr_mock",
				state,
				code_challenge_method: "S256",
				resource: server.serverUrl,
			},
		).toString()}`;
		// mock 没有授权服务器：当作主人随即同意了
		const now = Date.now();
		const { lastError: _l, ...rest } = server;
		this.replace({
			...rest,
			status: "ok",
			scope: server.scope ?? "read",
			expiresAt: now + HOUR,
			connectedAt: now,
			client: server.client ?? {
				source: "dcr",
				clientId: "dcr_mock",
				hasSecret: false,
			},
		});
		return json({ authorizeUrl });
	}

	private putClient(
		server: Server,
		b: Schemas["McpOAuthClientInput"],
	): Response {
		if (typeof b?.clientId !== "string")
			return fail(400, "invalid_request", "clientId is required");
		const clientId = b.clientId.trim();
		const prev = server.client?.source === "owner" ? server.client : undefined;
		if (clientId === "") {
			this.secrets.delete(server.key);
			if (!prev) return json(server);
			const { client: _c, ...rest } = server;
			return json(this.replace(withoutTokens(rest)));
		}
		const changed = prev?.clientId !== clientId;
		if (typeof b.clientSecret === "string" && b.clientSecret !== "")
			this.secrets.set(server.key, b.clientSecret);
		else if (changed) this.secrets.delete(server.key);
		const base = changed ? withoutTokens(server) : server;
		return json(
			this.replace({
				...base,
				client: {
					source: "owner",
					clientId,
					hasSecret: this.secrets.has(server.key),
				},
			}),
		);
	}

	private async putServer(
		name: string,
		b: Schemas["McpServerInput"],
	): Promise<Response> {
		if (!/^[A-Za-z0-9_-]{1,64}$/.test(name))
			return fail(400, "invalid_request", "invalid server name");
		if (b?.layer !== "global" && b?.layer !== "project")
			return fail(400, "invalid_request", "layer must be global or project");
		if (b.layer === "project") {
			if (!b.projectId)
				return fail(400, "invalid_request", "projectId is required");
			if (!this.deps.projectExists(b.projectId))
				return fail(404, "not_found", "project not found");
		}
		const url = canonical(b.url ?? "");
		if (!url) return fail(400, "invalid_request", "invalid url");
		if (!b.oauth && (b.clientId !== undefined || b.scope !== undefined))
			return fail(
				400,
				"invalid_request",
				"clientId and scope are only allowed with oauth",
			);
		const projectId = b.layer === "project" ? b.projectId : undefined;
		const names = this.nameSet(b.layer, projectId);
		if (names.has(name))
			return fail(409, "already_exists", `MCP server "${name}" already exists`);
		names.add(name);
		const result: Schemas["McpServerWriteResult"] = {
			layer: b.layer,
			...(projectId ? { projectId } : {}),
			name,
		};
		if (!b.oauth) return json(result);
		const key = await keyOf(url);
		const ref: Schemas["McpServerRef"] = {
			layer: b.layer,
			...(projectId ? { projectId } : {}),
			name,
		};
		const existing = this.servers.find((s) => s.key === key);
		if (existing) this.replace({ ...existing, refs: [...existing.refs, ref] });
		else
			this.servers.push({
				key,
				serverUrl: url,
				refs: [ref],
				status: "unauthorized",
				...(b.clientId
					? {
							client: {
								source: "config" as const,
								clientId: b.clientId,
								hasSecret: false,
							},
						}
					: {}),
				clientSecretIgnored: false,
			});
		return json({ ...result, key });
	}
}
