/**
 * mock 后端的反代额度（`relay-quotas`）：各种来源各一个。截图脚本经 `window.__orynMock.relayQuotas`
 * 改 `reading`就能演出快用完、用完、读不到。
 */
import type { Schemas } from "../api/client";
import { modelBrand } from "../lib/model-brand";

type Quota = Schemas["RelayQuota"];
type Reading = Schemas["RelayQuotaReading"];
type Account = Schemas["RelayQuotaAccount"];
type Window = Schemas["RelayQuotaWindow"];

const HOUR = 3_600_000;

const win = (
	hours: number,
	used: number,
	leftHours: number,
	extra: Partial<Window> = {},
): Window => ({
	windowMs: hours * HOUR,
	usedFraction: used,
	resetsAt: Date.now() + leftHours * HOUR,
	...extra,
});

const account = (
	vendor: string | undefined,
	name: string,
	plan: string | undefined,
	windows: Window[],
	extra: Partial<Account> = {},
): Account => ({
	key: `${vendor ?? ""}:${name}`,
	name,
	vendor,
	plan,
	seenAt: Date.now() - 2 * 60_000,
	windows,
	...extra,
});

const NONE: Reading = { source: "none", accounts: [], issues: [] };

const read = (
	source: Reading["source"],
	accounts: Account[],
	extra: Partial<Reading> = {},
): Reading => ({
	source,
	accounts,
	issues: [],
	readAt: Date.now() - 2 * 60_000,
	...extra,
});

/** 控制面标在读数上的「给哪些模型用」。真的规则在 internal/quota，这里只够演 mock 里的几个账号。 */
const BRANDS: Record<string, string> = {
	claude: "anthropic",
	chatgpt: "openai",
	gemini: "gemini",
};
function mark(q: Quota, reading: Reading, models: string[]): Reading {
	return {
		...reading,
		accounts: reading.accounts.map((a) => {
			const brand = BRANDS[a.vendor ?? ""];
			const auto =
				brand && models.some((id) => modelBrand(id) === brand)
					? [`brand:${brand}`]
					: undefined;
			const list = q.bindings[a.key] ?? (q.mode !== "auto" ? [] : (auto ?? []));
			return {
				...a,
				auto,
				models: models.filter((id) =>
					list.some((v) =>
						["*", `model:${id}`, `brand:${modelBrand(id)}`].includes(v),
					),
				),
				windows: a.windows.map((w) =>
					w.model
						? {
								...w,
								models: models.filter((id) =>
									id.includes(w.model?.toLowerCase() ?? ""),
								),
							}
						: w,
				),
			};
		}),
	};
}

function quota(provider: string, host: string, reading: Reading): Quota {
	return {
		provider,
		host,
		origin: `${/^\d/.test(host) ? "http" : "https"}://${host}`,
		mode: "auto",
		url: "",
		hasToken: false,
		checking: false,
		bindings: {},
		reading,
	};
}

/** 各供应商在模型目录里多出来的模型 */
const MODELS: Record<string, string[]> = {
	"codex-pool": ["gpt-6.3-astra", "gpt-6.1-sol"],
	"gemini-home": ["gemini-3.5-pro", "gemini-3.5-flash"],
	// 厂家多、还有看不出厂家的：选模型要进第二页
	hub: [
		"claude-opus-5-5",
		"claude-sonnet-5",
		"claude-haiku-5",
		"gpt-6.3-astra",
		"gpt-6.1-sol",
		"gemini-3.5-pro",
		"gemini-3.5-flash",
		"qwen4-max",
		"qwen4-coder",
		"glm-5",
		"deepseek-flash",
		"kimi-k3-thinking",
		"mistral-large-4",
		"grok-5",
		"auto",
		"auto-cheap",
		"code-large",
		"fast-zh",
		"house-long",
		"smart",
		"vision-hd",
	],
	relay: [
		"claude-opus-5-5",
		"claude-sonnet-5",
		"gpt-6.3-astra",
		"deepseek-flash",
		"house-long",
	],
};

const typed = (mode: Quota["mode"]) => mode === "url" || mode === "sub2api";

function sub2api(key = "adm_sc_saved"): Reading {
	const code = !key.startsWith("adm_sc_")
		? "not_scoped"
		: (
				{
					adm_sc_401: "unauthorized",
					adm_sc_full: "full_access",
					adm_sc_few: "missing_permission",
					adm_sc_none: "no_accounts",
				} as const
			)[key];
	if (code) return { ...NONE, source: "sub2api", error: { code } };
	return read(
		"sub2api",
		[
			account("claude", "max-main", undefined, [
				win(5, 0.46, 2.2),
				win(168, 0.61, 88),
			]),
			account("claude", "max-backup", undefined, [], {
				error: "login_expired",
			}),
			account("chatgpt", "pro-1", undefined, [
				win(5, 0.14, 3.6),
				win(168, 0.33, 60),
			]),
		],
		{ readAt: Date.now() },
	);
}

export class MockRelayQuotas {
	readonly providers: Quota[] = [
		quota(
			"anthropic",
			"cc.example.net",
			read("headers", [
				account("claude", "my-claude", "Max 20x", [
					win(5, 0.42, 2.4),
					win(168, 0.48, 70),
				]),
			]),
		),
		quota(
			"codex-pool",
			"10.0.0.8:2455",
			read("codex_lb", [
				account("chatgpt", "codex-lb", undefined, [
					win(5, 0.3, 3.1, { used: 68, limit: 225, unit: "credits" }),
					win(168, 0.53, 80, { used: 4200, limit: 7875, unit: "credits" }),
				]),
			]),
		),
		{
			...quota(
				"gemini-home",
				"10.0.0.8:8317",
				read("contract", [
					account("gemini", "home@example.com", "Ultra", [win(24, 0.21, 9)]),
				]),
			),
			mode: "url",
			url: "https://quota.home.lan/v1/quotas",
			hasToken: true,
		},
		quota(
			"hub",
			"hub.example.net",
			read("contract", [
				account(undefined, "Team pool", undefined, [
					{
						label: "Credits",
						windowMs: 720 * HOUR,
						usedFraction: 0.31,
						used: 6200,
						limit: 20_000,
						unit: "credits",
						resetsAt: Date.now() + 260 * HOUR,
					},
				]),
			]),
		),
		quota("openrouter", "openrouter.ai", NONE),
		quota(
			"relay",
			"relay.example.com",
			read("contract", [
				account("claude", "work@example.com", "Max 5x", [
					win(5, 0.12, 4.1),
					win(168, 0.83, 70),
					win(168, 0.37, 70, { model: "Opus" }),
				]),
				account("chatgpt", "team@example.com", "Pro", [
					win(5, 0.12, 4.85),
					win(168, 0.38, 100),
				]),
				account(undefined, "Budget", undefined, [
					{
						label: "Tokens",
						windowMs: 720 * HOUR,
						usedFraction: 0.2,
						used: 40,
						limit: 200,
						unit: "M tokens",
						resetsAt: Date.now() + 500 * HOUR,
					},
				]),
			]),
		),
	];

	/** 目录里补上这些供应商的模型，绑定要按厂家数 */
	catalog(models: Schemas["CatalogModel"][]): Schemas["CatalogModel"][] {
		const like = models[0];
		if (!like) return models;
		return [
			...models,
			...Object.entries(MODELS).flatMap(([provider, ids]) =>
				ids.map((id) => ({
					...(models.find((m) => m.id === id) ?? like),
					id,
					// models.yml 里只写 id 的模型，名字就是 id
					name: id,
					provider,
					selector: `${provider}/${id}`,
				})),
			),
		];
	}

	async handle(
		req: Request,
		p: string,
		method: string,
		catalog: readonly Schemas["CatalogModel"][],
	): Promise<Response | undefined> {
		const marked = (q: Quota, reading = q.reading) =>
			mark(
				q,
				reading,
				catalog
					.filter((m) => m.provider === q.provider && m.kind === "chat")
					.map((m) => m.id),
			);
		const all = () =>
			Response.json({
				providers: this.providers.map((q) => ({ ...q, reading: marked(q) })),
			});
		if (p === "relay-quotas" && method === "GET") return all();
		if (p === "relay-quotas/refresh" && method === "POST") {
			for (const q of this.providers)
				if (q.mode !== "off" && q.reading.source !== "none" && !q.reading.error)
					q.reading.readAt = Date.now();
			return all();
		}
		const m = /^relay-quotas\/([^/]+)(\/try)?$/.exec(p);
		if (!m) return undefined;
		const q = this.providers.find(
			(x) => x.provider === decodeURIComponent(m[1] ?? ""),
		);
		if (!q)
			return Response.json(
				{ code: "not_found", message: "没有这个供应商" },
				{ status: 404 },
			);
		if (m[2] && method === "POST") {
			const body: Schemas["RelayQuotaTry"] = await req.json();
			return Response.json(
				marked(q, this.ask(q, body.mode, body.url ?? "", body.token)),
			);
		}
		if (!m[2] && method === "PUT") {
			const body: Schemas["RelayQuotaUpdate"] = await req.json();
			// 控制面只确认密钥是不是受限的；权限不够、没有账号的照样能存
			const no =
				body.mode === "sub2api" && body.token
					? sub2api(body.token).error?.code
					: undefined;
			if (no && no !== "missing_permission" && no !== "no_accounts")
				return Response.json(
					{ code: `relay_${no}`, message: "没有保存" },
					{ status: 400 },
				);
			q.reading =
				body.mode === "off"
					? NONE
					: this.ask(q, body.mode, body.url ?? "", body.token);
			q.mode = body.mode;
			q.url = typed(body.mode) ? (body.url ?? "") : "";
			q.hasToken = body.token ? true : typed(body.mode) && q.hasToken;
			q.bindings = body.bindings;
			return Response.json({ ...q, reading: marked(q) });
		}
		return undefined;
	}

	/**
	 * 单独地址的路径决定演哪种结果：`/401`、`/bad`、`/fraction`、`/jump`、`/down`、`/tls`、`/short`，其余成功。
	 * sub2api 看密钥：不是 `adm_sc_` 开头就是没限定，`adm_sc_401`、`adm_sc_full`、`adm_sc_few`、`adm_sc_none` 各演一种。
	 */
	private ask(
		q: Quota,
		mode: Quota["mode"],
		url: string,
		key?: string,
	): Reading {
		if (mode === "sub2api") return sub2api(key);
		if (mode !== "url")
			return q.reading.source === "none" || q.mode !== "auto"
				? { ...NONE, error: { code: "not_found", status: 404 } }
				: { ...q.reading, readAt: Date.now() };
		const ok = read(
			"contract",
			[
				account("claude", "work@example.com", "Max 5x", [
					win(5, 0.22, 4.1),
					win(168, 0.38, 70),
				]),
			],
			{ readAt: Date.now() },
		);
		if (url.endsWith("/401"))
			return {
				...NONE,
				error: { code: "unauthorized", status: 401 },
			};
		if (url.endsWith("/down"))
			return { ...NONE, error: { code: "unreachable" } };
		if (url.endsWith("/tls")) return { ...NONE, error: { code: "tls" } };
		if (url.endsWith("/short"))
			return { ...NONE, error: { code: "incomplete" } };
		if (url.endsWith("/jump"))
			return {
				...NONE,
				error: { code: "redirect", status: 302, host: "other.example.net" },
			};
		if (url.endsWith("/bad"))
			return {
				...ok,
				issues: [
					{
						code: "not_number",
						path: "accounts[0].windows[1].used",
						got: '"40%"',
					},
				],
			};
		if (url.endsWith("/fraction"))
			return {
				...ok,
				issues: [
					{
						code: "looks_fraction",
						path: "accounts[0].windows[0].used",
						got: "0.42",
					},
				],
			};
		return ok;
	}
}
