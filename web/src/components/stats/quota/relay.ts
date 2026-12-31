/**
 * 反代读来的额度：换成和直接登录同一种账号，以及设置里「这份额度给哪些模型用」。
 * 账号名、套餐、窗口名都是对方写的文字，只当纯文本显示。
 */
import type { Schemas } from "../../../api/client";
import type { CatalogModel } from "../../../api/model-catalog-queries";
import type {
	RelayQuota,
	RelayQuotaAccount,
	RelayQuotaReading,
} from "../../../api/relay-quota-queries";
import { type Brand, modelBrand } from "../../../lib/model-brand";
import type { QuotaAccount } from "./quota";

interface Vendor {
	name: string;
	/** ModelLogo 的供应商名 */
	brand: Brand | "stencil";
	/** 直接登录同一家时的供应商键 */
	login?: string;
}

const VENDORS: Record<string, Vendor> = {
	claude: { name: "Claude Code", brand: "anthropic", login: "anthropic" },
	chatgpt: { name: "Codex", brand: "openai", login: "openai-codex" },
	gemini: { name: "Gemini", brand: "gemini" },
	antigravity: { name: "Antigravity", brand: "gemini", login: "antigravity" },
	stencil: { name: "Stencil", brand: "stencil", login: "stencil" },
	grok: { name: "Grok", brand: "xai" },
	kimi: { name: "Kimi", brand: "moonshot" },
	glm: { name: "GLM", brand: "zhipu" },
};

/** 设置里那个供应商的额度弹窗 */
export const relaySettingsUrl = (provider: string): string =>
	`/settings/provider-logins?provider=custom&quota=${encodeURIComponent(provider)}`;

/** 一个供应商读到的账号；没认出厂家的用对方写的名字当标题。 */
export function relayAccounts(
	provider: string,
	reading: RelayQuotaReading,
): QuotaAccount[] {
	return reading.accounts.map((a, i) => {
		const vendor = a.vendor ? VENDORS[a.vendor] : undefined;
		const stale =
			Boolean(reading.error) || (a.error !== undefined && !expired(a));
		return {
			// 同名的账号键相同，靠序号分开
			key: `relay:${provider}:${a.key}:${i}`,
			// 账本里的供应商名
			provider,
			name: vendor?.name ?? a.name,
			logo: vendor?.brand ?? "",
			who: vendor ? a.name : "",
			plan: a.plan,
			at: a.noReading ? undefined : (a.seenAt ?? reading.readAt),
			lost: a.noReading
				? { source: reading.source, error: reading.error }
				: undefined,
			disabled: expired(a),
			stale,
			// 这个供应商的用量全算它的，才拿账本对；反代常常几家混用，只有 codex-lb 说得准
			sole: reading.source === "codex_lb" && reading.accounts.length === 1,
			settings: relaySettingsUrl(provider),
			relay: { provider, models: a.models ?? [] },
			windows: a.windows.map((w, j) => ({
				key: `${j}`,
				ms: w.windowMs,
				label: w.label ?? "",
				named: !vendor,
				scope: w.model ?? "",
				models: w.models,
				used: w.usedFraction,
				resetsAt: w.resetsAt,
				amount:
					w.used === undefined
						? undefined
						: { used: w.used, limit: w.limit, unit: w.unit ?? "" },
			})),
		};
	});
}

const expired = (a: RelayQuotaAccount) => a.error === "login_expired";

/** 直接登录的那份也能读：厂家相同、邮箱相同就是同一个账号，额度页只留直接登录的。登录失效的不算，两份都列。 */
export function alsoSignedIn(
	a: RelayQuotaAccount,
	logins: Schemas["ProviderLoginList"] | undefined,
	antigravityEmail?: string,
): boolean {
	const login = a.vendor && VENDORS[a.vendor]?.login;
	if (!login || !a.name.includes("@")) return false;
	const name = a.name.toLowerCase();
	if (login === "antigravity") return antigravityEmail?.toLowerCase() === name;
	return Boolean(
		logins?.providers
			.find((p) => p.provider === login)
			?.accounts.some((x) => !x.disabled && x.email?.toLowerCase() === name),
	);
}

// ---------------------------------------------------------------- 给哪些模型用

const BRAND_NAMES: Partial<Record<Brand, string>> = {
	anthropic: "Claude",
	openai: "GPT",
	gemini: "Gemini",
	xai: "Grok",
	deepseek: "DeepSeek",
	qwen: "Qwen",
	moonshot: "Kimi",
	zhipu: "GLM",
	mistral: "Mistral",
	meta: "Llama",
	minimax: "MiniMax",
	doubao: "Doubao",
	wenxin: "ERNIE",
	hunyuan: "Hunyuan",
	ibm: "Granite",
	ai21: "Jamba",
};

export interface Family {
	brand: Brand;
	name: string;
	count: number;
}

/** 一个供应商的对话模型，按厂家分；看不出厂家的单列 id。 */
export interface ProviderModels {
	total: number;
	families: Family[];
	odd: string[];
}

export function providerModels(
	models: readonly CatalogModel[],
	provider: string,
): ProviderModels {
	const families = new Map<Brand, number>();
	const odd: string[] = [];
	let total = 0;
	for (const m of models) {
		if (m.provider !== provider || m.kind !== "chat") continue;
		total++;
		const brand = modelBrand(m.id);
		if (brand) families.set(brand, (families.get(brand) ?? 0) + 1);
		else odd.push(m.id);
	}
	return {
		total,
		families: [...families]
			.map(([brand, count]) => ({
				brand,
				count,
				name:
					BRAND_NAMES[brand] ??
					`${brand.slice(0, 1).toUpperCase()}${brand.slice(1)}`,
			}))
			.sort((a, b) => b.count - a.count || a.name.localeCompare(b.name)),
		odd: odd.sort(),
	};
}

/**
 * 这份额度现在给哪些模型用，设置里改着的也算。自动对上的由控制面给（`auto`）；
 * 单独地址可能管着别处的账号，没确认过不算。
 */
export function bindingOf(
	quota: Pick<RelayQuota, "mode" | "bindings">,
	account: RelayQuotaAccount,
): { list: string[]; auto: boolean } {
	const own = quota.bindings[account.key];
	if (own) return { list: own, auto: false };
	return {
		list: (quota.mode !== "auto" ? undefined : account.auto) ?? [],
		auto: true,
	};
}
