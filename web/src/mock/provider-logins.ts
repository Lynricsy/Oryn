import type { Schemas } from "../api/client";

type Account = Schemas["ProviderLoginAccount"];
type Status = Schemas["ProviderLoginStatus"];
type Model = Schemas["ProviderLoginModel"];
type Flow = Schemas["ProviderLoginFlow"];

const stencil: Model[] = [
	{
		id: "claude-sonnet-5",
		name: "Claude Sonnet 5",
		kind: "chat",
		input: ["text", "image"],
		contextWindow: 1_000_000,
	},
	{
		id: "gpt-6-astra",
		name: "GPT-6 Astra",
		kind: "chat",
		input: ["text", "image"],
		contextWindow: 400_000,
	},
	{ id: "spotlight", name: "Spotlight", kind: "rerank", input: ["text"] },
];

function account(id: number, provider: string): Account {
	const now = Date.now();
	return {
		id,
		type: "oauth",
		email: "owner@example.com",
		expiresAt: now + 3600_000,
		quota: {
			plan: provider === "stencil" ? "omp pass" : "Pro",
			fetchedAt: now,
			availableResets: 0,
			redeemableResets: 2,
			limits: [
				{
					label: "Session",
					window: "5h",
					windowMs: 5 * 3600_000,
					usedFraction: 0.32,
					resetsAt: now + 8400_000,
				},
				{
					label: "Weekly",
					windowMs: 7 * 86_400_000,
					usedFraction: 0.57,
					used: 57,
					limit: 100,
					remaining: 43,
					unit: "credits",
					resetsAt: now + 256_000_000,
				},
			],
		},
	};
}

const fail = (status: number, code: string) =>
	Response.json({ code, message: code }, { status });
const done = () => new Response(null, { status: 204 });

/** 订阅账号的几种情形：会提前用完、够用、刚重置说不准；标签与 Core 各家报告里的写法相同。 */
function subscription(
	id: number,
	plan: string,
	limits: [label: string, hours: number, used: number, leftHours: number][],
): Account {
	const now = Date.now();
	return {
		id,
		type: "oauth",
		email: "owner@example.com",
		expiresAt: now + 3600_000,
		quota: {
			plan,
			fetchedAt: now - 2 * 60_000,
			limits: limits.map(([label, hours, usedFraction, left]) => ({
				label,
				...(label.includes("(Opus)") && {
					scope: "Opus",
					models: ["claude-opus-5-5", "claude-opus-5", "claude-opus-4-6"],
				}),
				windowMs: hours * 3600_000,
				usedFraction,
				resetsAt: now + left * 3600_000,
			})),
		},
	};
}

/** 模拟模式只记凭据类型。普通授权提交任意非空回调即可，设备码在轮询时自动完成。 */
export class MockProviderLogins {
	readonly providers: Status[] = [
		{
			provider: "stencil",
			shadowed: false,
			accounts: [account(1, "stencil")],
			models: stencil,
		},
		{ provider: "openai-codex", shadowed: false, accounts: [], models: [] },
		{ provider: "anthropic", shadowed: true, accounts: [], models: [] },
	];
	private seq = 1;

	/** 整站模拟时带上 Claude Code 与 Codex 的订阅账号；单测从没登录的状态开始 */
	seedSubscriptions(): void {
		const [, codex, claude] = this.providers;
		if (codex)
			codex.accounts.push(
				subscription(90, "Pro", [
					["7 days", 168, 0.38, 33],
					["5 hours", 5, 0.12, 4.85],
				]),
			);
		if (claude) {
			claude.shadowed = false;
			claude.accounts.push(
				subscription(91, "Max", [
					["Claude 7 Day", 168, 0.71, 77],
					["Claude 5 Hour", 5, 0.34, 2.1],
					["Claude 7 Day (Opus)", 168, 0.58, 77],
				]),
			);
		}
	}
	private flow?: Flow;

	catalog(models: Schemas["CatalogModel"][]): Schemas["CatalogModel"][] {
		const extra = this.providers.flatMap(({ provider, models, shadowed }) =>
			shadowed
				? []
				: models
						.filter((m) => provider === "stencil" && m.kind === "chat")
						.map((m) => ({ ...m, provider, selector: `${provider}/${m.id}` })),
		);
		return extra.length ? [...models, ...extra] : models;
	}

	private finish(flow: Flow) {
		const target = this.providers.find((p) => p.provider === flow.provider);
		if (!target) return fail(400, "invalid_provider");
		target.accounts.push(account(++this.seq, target.provider));
		target.models =
			target.provider === "stencil"
				? stencil
				: stencil.filter((m) =>
						m.id.startsWith(target.provider === "anthropic" ? "claude" : "gpt"),
					);
		flow.state = "complete";
		return Response.json(flow);
	}

	async handle(req: Request, path: string, method: string): Promise<Response> {
		if (path === "provider-logins/refresh" && method === "POST") {
			for (const p of this.providers)
				for (const a of p.accounts) if (a.quota) a.quota.fetchedAt = Date.now();
			return Response.json({ providers: this.providers });
		}
		if (path === "provider-logins" && method === "GET")
			return Response.json({ providers: this.providers });
		if (path === "provider-logins/stencil/key" && method === "POST") {
			if (!(await req.json()).apiKey?.trim()) return fail(400, "invalid_key");
			const target = this.providers.find((p) => p.provider === "stencil");
			if (!target) return fail(404, "not_found");
			target.accounts.push({ id: ++this.seq, type: "api_key" });
			target.models = stencil;
			return done();
		}
		if (this.flow && this.flow.expiresAt <= Date.now()) this.flow = undefined;
		if (path === "provider-logins/login" && method === "POST") {
			if (this.flow?.state === "pending") return fail(409, "login_busy");
			const { provider } = await req.json();
			const device = provider === "openai-codex-device";
			this.flow = {
				id: `demo_${++this.seq}`,
				provider: device
					? "openai-codex"
					: provider === "anthropic-long-lived"
						? "anthropic"
						: provider,
				state: "pending",
				url: "https://example.com/authorize",
				deviceCode: device ? "ABCD-EFGH" : undefined,
				expiresAt: Date.now() + 600_000,
			};
			return Response.json(this.flow);
		}
		const [, provider, action, id] = path.split("/");
		if (provider === "login" && this.flow && this.flow.id === action) {
			if (method === "DELETE") {
				this.flow = undefined;
				return done();
			}
			if (this.flow.state === "complete") return Response.json(this.flow);
			if (method === "GET")
				return this.flow.deviceCode
					? this.finish(this.flow)
					: Response.json(this.flow);
			if (method === "POST" && id === "code" && (await req.json()).code?.trim())
				return this.finish(this.flow);
		}
		if (action === "accounts" && method === "DELETE") {
			const target = this.providers.find((p) => p.provider === provider);
			if (target?.accounts.some((a) => a.id === Number(id))) {
				target.accounts = target.accounts.filter((a) => a.id !== Number(id));
				if (!target.accounts.length) target.models = [];
				return done();
			}
		}
		return fail(404, "not_found");
	}
}
